// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"filippo.io/age"
)

// Wallet stores encrypted agent credentials on disk using age scrypt encryption.
//
// KEY CUSTODY NOTE (dev-grade): private keys are encrypted with a passphrase
// from WALLET_PASSPHRASE env var and stored as .age files in WalletDir.
// Production deployments MUST use a hardware HSM or cloud KMS instead.
// This is an open decision.
type Wallet struct {
	dir        string
	passphrase string // never logged
}

type walletEntry struct {
	Cert []byte `json:"cert"` // PEM
	Key  []byte `json:"key"`  // PEM — encrypted at rest; never written to logs
}

// NewWallet creates or opens an encrypted wallet at dir, keyed by passphrase.
func NewWallet(dir, passphrase string) (*Wallet, error) {
	if passphrase == "" {
		return nil, errors.New("wallet passphrase must not be empty")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("create wallet dir %s: %w", dir, err)
	}
	return &Wallet{dir: dir, passphrase: passphrase}, nil
}

// Store encrypts and persists an agent's cert+key under agentID.
// The private key is encrypted at rest; it is never written to logs inside this function.
func (w *Wallet) Store(agentID string, cert, key []byte) error {
	entry, err := json.Marshal(walletEntry{Cert: cert, Key: key})
	if err != nil {
		return fmt.Errorf("marshal wallet entry: %w", err)
	}

	r, err := age.NewScryptRecipient(w.passphrase)
	if err != nil {
		return fmt.Errorf("age recipient: %w", err)
	}

	var buf bytes.Buffer
	wc, err := age.Encrypt(&buf, r)
	if err != nil {
		return fmt.Errorf("age encrypt init: %w", err)
	}
	if _, err := wc.Write(entry); err != nil {
		return fmt.Errorf("age write: %w", err)
	}
	if err := wc.Close(); err != nil {
		return fmt.Errorf("age close: %w", err)
	}

	if err := os.WriteFile(w.entryPath(agentID), buf.Bytes(), 0600); err != nil {
		return fmt.Errorf("write wallet file: %w", err)
	}
	return nil
}

// Load decrypts and returns an agent's cert+key from the wallet.
func (w *Wallet) Load(agentID string) (cert, key []byte, err error) {
	data, err := os.ReadFile(w.entryPath(agentID))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, fmt.Errorf("agent %q not found in wallet", agentID)
		}
		return nil, nil, fmt.Errorf("read wallet file: %w", err)
	}

	id, err := age.NewScryptIdentity(w.passphrase)
	if err != nil {
		return nil, nil, fmt.Errorf("age identity: %w", err)
	}
	reader, err := age.Decrypt(bytes.NewReader(data), id)
	if err != nil {
		return nil, nil, fmt.Errorf("age decrypt (wrong passphrase?): %w", err)
	}
	plain, err := io.ReadAll(reader)
	if err != nil {
		return nil, nil, fmt.Errorf("read decrypted: %w", err)
	}

	var e walletEntry
	if err := json.Unmarshal(plain, &e); err != nil {
		return nil, nil, fmt.Errorf("unmarshal wallet entry: %w", err)
	}
	return e.Cert, e.Key, nil
}

func (w *Wallet) entryPath(agentID string) string {
	return filepath.Join(w.dir, agentID+".age")
}
