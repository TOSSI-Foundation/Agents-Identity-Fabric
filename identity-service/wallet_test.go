// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWallet_StoreLoad_RoundTrip(t *testing.T) {
	w, err := NewWallet(t.TempDir(), "test-passphrase-32chars!!")
	require.NoError(t, err)

	cert := []byte("-----BEGIN CERTIFICATE-----\nfakecert\n-----END CERTIFICATE-----\n")
	key := []byte("-----BEGIN PRIVATE KEY-----\nfakekey\n-----END PRIVATE KEY-----\n")

	require.NoError(t, w.Store("agent-001", cert, key))

	gotCert, gotKey, err := w.Load("agent-001")
	require.NoError(t, err)
	assert.Equal(t, cert, gotCert)
	assert.Equal(t, key, gotKey)
}

func TestWallet_WrongPassphrase(t *testing.T) {
	dir := t.TempDir()
	w1, _ := NewWallet(dir, "correct-passphrase")
	_ = w1.Store("agent-x", []byte("cert"), []byte("key"))

	w2, _ := NewWallet(dir, "wrong-passphrase")
	_, _, err := w2.Load("agent-x")
	assert.Error(t, err)
}

func TestWallet_MissingAgent(t *testing.T) {
	w, _ := NewWallet(t.TempDir(), "passphrase")
	_, _, err := w.Load("nonexistent")
	assert.Error(t, err)
}

func TestWallet_EmptyPassphrase(t *testing.T) {
	_, err := NewWallet(t.TempDir(), "")
	assert.Error(t, err)
}
