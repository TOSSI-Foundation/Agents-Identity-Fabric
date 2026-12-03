// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/open-policy-agent/opa/v1/rego"
)

// opaCheck implements opaChecker using the embedded OPA SDK.
// The policy bundle is loaded from disk at startup and compiled into a
// PreparedEvalQuery that is reused across all requests (not recompiled per-request).
//
// FAIL-CLOSED: any evaluation error, empty result set, or allow != true
// returns a non-nil error (403). There is no code path from OPA failure to allow.
type opaCheck struct {
	pq *rego.PreparedEvalQuery
}

// newOPAChecker loads the Rego policy bundle from bundlePath and prepares
// a query for data.gateway.allow. Hard-fails if the bundle cannot be loaded
// or the query cannot be prepared.
//
// FAIL-CLOSED at startup: if OPA cannot initialise, the gateway refuses to start.
func newOPAChecker(bundlePath string) (*opaCheck, error) {
	// OPA_BUNDLE_PATH may be one .rego file or a directory. For a directory, every
	// top-level .rego file is loaded as a module (not an OPA bundle; subdirectories
	// are ignored). Policy is read once here: edits need a gateway restart.
	var regoOpts []func(*rego.Rego)
	regoOpts = append(regoOpts, rego.Query("data.gateway.allow"))

	// Directory first, otherwise treat the path as a single file.
	if info, err := os.Stat(bundlePath); err == nil && info.IsDir() {
		// Load all .rego files in the directory.
		entries, err := os.ReadDir(bundlePath)
		if err != nil {
			return nil, fmt.Errorf("read OPA bundle dir %s: %w", bundlePath, err)
		}
		found := false
		for _, e := range entries {
			if !e.IsDir() && filepath.Ext(e.Name()) == ".rego" {
				path := filepath.Join(bundlePath, e.Name())
				bs, err := readFileRetry(path, 60, 5*time.Second)
				if err != nil {
					return nil, fmt.Errorf("read Rego file %s: %w", path, err)
				}
				regoOpts = append(regoOpts, rego.Module(e.Name(), string(bs)))
				found = true
			}
		}
		if !found {
			return nil, fmt.Errorf("no .rego files found in %s", bundlePath)
		}
	} else {
		// bundlePath is a single .rego file.
		bs, err := os.ReadFile(bundlePath)
		if err != nil {
			return nil, fmt.Errorf("read OPA policy file %s: %w", bundlePath, err)
		}
		regoOpts = append(regoOpts, rego.Module(filepath.Base(bundlePath), string(bs)))
	}

	r := rego.New(regoOpts...)
	pq, err := r.PrepareForEval(context.Background())
	if err != nil {
		return nil, fmt.Errorf("prepare OPA query: %w", err)
	}

	return &opaCheck{pq: &pq}, nil
}

// Check evaluates data.gateway.allow with the given OPAInput.
//
// FAIL-CLOSED:
//   - eval error → return error (deny, 403)
//   - empty result set → return error (deny, 403)
//   - allow not present or not true → return error (deny, 403)
//
// There is no code path from any OPA error or undefined result to an allow.
func (o *opaCheck) Check(ctx context.Context, input OPAInput) error {
	// Build the input document for OPA.
	// NOTE: this map is built by hand, so a new OPAInput field is NOT automatically
	// visible to the policy — it has to be added here too. A rule referencing a field
	// that never arrives is simply undefined, which under `default allow := false`
	// silently denies (safe) but is invisible; the reverse mistake, a rule that skips
	// on an absent field, would silently ALLOW. Keep this map in sync with OPAInput.
	inputDoc := map[string]interface{}{
		"agent_did":        input.AgentDID,
		"agent_name":       input.AgentName,
		"scope":            input.Scope,
		"requested_action": input.RequestedAction,
		"delegation_depth": input.DelegationDepth,
		"human_sub":        input.HumanSub,
	}
	// ledger_scope is set UNCONDITIONALLY, unlike the two optional fields below.
	// A nil slice arrives as an empty array, and the policy's ledger_scope_match
	// requires count(...) > 0 — so "the ledger granted nothing" denies rather than
	// being mistaken for "the field wasn't sent, skip the check".
	ledgerScope := input.LedgerScope
	if ledgerScope == nil {
		ledgerScope = []string{}
	}
	inputDoc["ledger_scope"] = ledgerScope

	// params is likewise always set. An absent params object and an empty one must
	// look the same to the policy, so a rule constraining a parameter is undefined
	// (→ deny) either way rather than accidentally matching on a missing document.
	params := input.Params
	if params == nil {
		params = map[string]any{}
	}
	inputDoc["params"] = params
	// Only set max_delegation_depth when a real ceiling is provided (>0). The
	// policy's depth_ok fallback branch keys on `not input.max_delegation_depth`,
	// so sending an explicit 0 would defeat the fallback and wrongly deny.
	if input.MaxDelegationDepth > 0 {
		inputDoc["max_delegation_depth"] = input.MaxDelegationDepth
	}
	// Only set chain_expires_at when present. The policy's chain_valid rule has an
	// explicit "absent → skip" branch (`not input.chain_expires_at`); sending an
	// empty string would instead make time.parse_rfc3339_ns error and deny.
	if input.ChainExpiresAt != "" {
		inputDoc["chain_expires_at"] = input.ChainExpiresAt
	}
	// Only set delegated_by when present, same reasoning: the policy's
	// delegation_ok rule keys on `not input.delegated_by` to recognize "this
	// call isn't attributed to a delegation" — an empty string is a DEFINED
	// value in Rego, not an absent one, so sending "" unconditionally would
	// defeat that branch and make every non-delegated call check an
	// allow-list it was never meant to be subject to.
	if input.DelegatedBy != "" {
		inputDoc["delegated_by"] = input.DelegatedBy
	}

	// ── FAIL-CLOSED: eval error → deny ───────────────────────────────────────
	rs, err := o.pq.Eval(ctx, rego.EvalInput(inputDoc))
	if err != nil {
		return fmt.Errorf("OPA eval error: %w", err)
	}

	// ── FAIL-CLOSED: empty result set → deny ─────────────────────────────────
	if len(rs) == 0 {
		return fmt.Errorf("OPA returned empty result set (policy undefined)")
	}

	// ── FAIL-CLOSED: allow not true → deny ───────────────────────────────────
	// rs[0].Expressions[0].Value is the value of data.gateway.allow.
	if len(rs[0].Expressions) == 0 {
		return fmt.Errorf("OPA result has no expressions")
	}
	allowed, ok := rs[0].Expressions[0].Value.(bool)
	if !ok || !allowed {
		return fmt.Errorf("OPA policy denied the request")
	}

	return nil
}
