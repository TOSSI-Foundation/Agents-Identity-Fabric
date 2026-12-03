// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestKcReqRefreshesExpiredAdminToken(t *testing.T) {
	tokenFetches := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/realms/master/protocol/openid-connect/token" {
			tokenFetches++
			io.WriteString(w, `{"access_token":"fresh"}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer fresh" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if string(body) != `{"replicas":3}` {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	kcToken = "expired"
	t.Cleanup(func() { kcToken = "" })

	cfg := appConfig{KeycloakURL: srv.URL, Realm: "agent-identity"}
	payload := map[string]int{"replicas": 3}
	code, _, err := kcJSONReq(cfg, "POST", srv.URL+"/admin/realms/agent-identity/clients", payload)
	if err != nil {
		t.Fatalf("kcJSONReq: %v", err)
	}
	if code != http.StatusCreated {
		t.Errorf("code = %d, want %d", code, http.StatusCreated)
	}
	if tokenFetches != 1 {
		t.Errorf("admin token fetches = %d, want 1", tokenFetches)
	}
}

func TestKcReqDoesNotRefreshOnNon401(t *testing.T) {
	tokenFetches := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/realms/master/protocol/openid-connect/token" {
			tokenFetches++
			io.WriteString(w, `{"access_token":"fresh"}`)
			return
		}
		w.WriteHeader(http.StatusConflict)
	}))
	defer srv.Close()

	kcToken = "valid"
	t.Cleanup(func() { kcToken = "" })

	cfg := appConfig{KeycloakURL: srv.URL, Realm: "agent-identity"}
	code, _, err := kcReq(cfg, "GET", srv.URL+"/admin/realms/agent-identity/clients", nil, "")
	if err != nil {
		t.Fatalf("kcReq: %v", err)
	}
	if code != http.StatusConflict {
		t.Errorf("code = %d, want %d", code, http.StatusConflict)
	}
	if tokenFetches != 0 {
		t.Errorf("admin token fetches = %d, want 0", tokenFetches)
	}
}
