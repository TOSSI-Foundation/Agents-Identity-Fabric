// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCheckHealthExplainsPlaintextToHTTPS(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv.Config.ErrorLog = nil
	defer srv.Close()

	cfg := appConfig{IdentitySvcURL: "http://" + strings.TrimPrefix(srv.URL, "https://")}
	err := checkHealth(cfg)
	if err == nil {
		t.Fatal("checkHealth succeeded against a TLS listener contacted over plain HTTP")
	}
	msg := err.Error()
	if !strings.Contains(msg, "requires TLS") {
		t.Errorf("message does not diagnose the TLS mismatch: %v", err)
	}
	for _, v := range []string{"AIF_IDENTITY_CLIENT_CERT", "AIF_IDENTITY_CLIENT_KEY", "AIF_IDENTITY_CA"} {
		if !strings.Contains(msg, v) {
			t.Errorf("message does not name %s: %v", v, err)
		}
	}
}
