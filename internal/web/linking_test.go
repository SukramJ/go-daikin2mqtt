// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package web

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/SukramJ/go-daikin2mqtt/internal/config"
	"github.com/SukramJ/go-daikin2mqtt/internal/daikin/auth"
)

// TestWhoMayLinkTheAccount: the login and its return need the password, Home
// Assistant's Ingress or this computer as localhost; everybody else learns what
// to do, and the status says so in advance.
func TestWhoMayLinkTheAccount(t *testing.T) {
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"at","refresh_token":"rt","expires_in":3600}`)
	}))
	defer idp.Close()
	prev := auth.TokenURL
	auth.TokenURL = idp.URL
	defer func() { auth.TokenURL = prev }()

	password := config.Config{WebUser: "u", WebPassword: "p"}
	for _, tc := range []struct {
		name, peer, host string
		cfg              config.Config
		header           string
		may              bool
	}{
		{name: "this computer", peer: "127.0.0.1", host: "localhost:8080", may: true},
		{name: "this computer, IPv6", peer: "[::1]", host: "[::1]:8080", may: true},
		{name: "Ingress", peer: ingress, host: "192.0.2.10", header: "X-Forwarded-For", may: true},
		{name: "another device with the password", peer: "192.0.2.1", host: "192.0.2.10:8080", cfg: password, may: true},
		{name: "another device", peer: "192.0.2.1", host: "192.0.2.10:8080"},
		{name: "another device asking for localhost", peer: "192.0.2.1", host: "localhost:8080"},
		{name: "a proxy on this computer", peer: "127.0.0.1", host: "localhost:8080", header: "X-Forwarded-For"},
		{name: "a proxy on this computer, by address", peer: "127.0.0.1", host: "192.0.2.10:8080"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tokens := &fakeTokens{tokErr: auth.ErrReauthRequired}
			srv := New(Deps{Cfg: &tc.cfg, Auth: auth.Config{ClientID: "cid"}, Tokens: tokens, Logger: slog.New(slog.DiscardHandler)})
			srv.states.put("known", "verifier", "http://localhost:8080/callback")
			get := func(target string) *httptest.ResponseRecorder {
				r := newRequest(http.MethodGet, target, http.NoBody)
				r.Host = tc.host
				if tc.header != "" {
					r.Header.Set(tc.header, "192.0.2.7")
				}
				if tc.cfg.WebUser != "" {
					r.SetBasicAuth(tc.cfg.WebUser, tc.cfg.WebPassword)
				}
				return ask(srv, r, tc.peer)
			}

			var st struct {
				Locked bool `json:"locked"`
			}
			if err := json.Unmarshal(get("/api/auth/status").Body.Bytes(), &st); err != nil || st.Locked == tc.may {
				t.Errorf("status: locked = %v (%v), want %v", st.Locked, err, !tc.may)
			}
			for _, target := range []string{"/api/auth/login", "/callback?code=c&state=known"} {
				want := http.StatusFound
				if !tc.may {
					want = http.StatusForbidden
				}
				w := get(target)
				if w.Code != want {
					t.Errorf("%s = %d, want %d", target, w.Code, want)
				}
				if !tc.may && !strings.Contains(w.Body.String(), "WEB_USER") {
					t.Errorf("%s does not say what to set: %s", target, w.Body)
				}
			}
			if (tokens.saved != nil) != tc.may {
				t.Errorf("token stored = %v, want %v", tokens.saved != nil, tc.may)
			}
		})
	}
}
