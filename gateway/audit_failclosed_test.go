// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// allowPipeline is the all-pass pipeline from TestPipeline_AllowedScope_200 with a
// downstream that records whether it was reached, so the two tests below differ in
// exactly one thing: whether the decision record can be signed.
func allowPipeline(t *testing.T, downstreamReached *bool) *Pipeline {
	t.Helper()
	downstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*downstreamReached = true
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(downstream.Close)
	p, err := newPipeline(&config{DownstreamURL: downstream.URL, MaxDelegationDepth: 3},
		&mockMTLS{did: "did:fabric:agent:agent-001"},
		&mockDPoP{jkt: "test-jkt"},
		&mockJWT{claims: &TokenClaims{
			Sub:      "did:fabric:agent:agent-001",
			HumanSub: "owner@example.test",
			Scope:    "action_b action_a",
			JKT:      "test-jkt",
			Active:   true,
		}},
		&mockFabric{result: &FabricResult{Depth: 1}},
		&mockOPA{err: nil},
	)
	require.NoError(t, err)
	return p
}

// TestAllowPathDeniesWhenRecordCannotBeSigned: an allow whose decision record
// cannot be signed is refused with 503 and the downstream is never reached. No
// signature, no action. The key is a valid P-256 key with an oversized D, which
// makes ecdsa.SignASN1 return "input overflows the modulus size" cleanly — a nil
// or zero D panics instead, which is not the failure mode under test.
func TestAllowPathDeniesWhenRecordCannotBeSigned(t *testing.T) {
	downstreamReached := false
	p := allowPipeline(t, &downstreamReached)
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	k.D = new(big.Int).Lsh(big.NewInt(1), 400)
	p.signer = &decisionSigner{key: k, keyID: "test"}

	w := httptest.NewRecorder()
	p.Run(w, makeRequest(t))
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.False(t, downstreamReached, "no signature must mean no action")
}

// TestAllowPathProceedsWhenSignable is the control: same pipeline, a good key, 200
// and the downstream reached — so the test above measures the signature and not
// the mocks.
func TestAllowPathProceedsWhenSignable(t *testing.T) {
	downstreamReached := false
	p := allowPipeline(t, &downstreamReached)
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	p.signer = &decisionSigner{key: k, keyID: "test"}

	w := httptest.NewRecorder()
	p.Run(w, makeRequest(t))
	assert.Equal(t, http.StatusOK, w.Code)
	assert.True(t, downstreamReached)
}
