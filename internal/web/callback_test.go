// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/SukramJ/go-daikin2mqtt/internal/daikin/auth"
)

// TestLoginIsStoredWhenTheBrowserLeaves: the browser closes the connection
// while the code is being traded for a token; the token is stored all the same.
func TestLoginIsStoredWhenTheBrowserLeaves(t *testing.T) {
	ctx, leave := context.WithCancel(context.Background())
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		leave()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"at","refresh_token":"rt","expires_in":3600}`)
	}))
	defer idp.Close()
	prev := auth.TokenURL
	auth.TokenURL = idp.URL
	defer func() { auth.TokenURL = prev }()

	tokens := &fakeTokens{}
	d := baseDeps()
	d.Tokens = tokens
	srv := New(d)
	srv.states.put("state", "verifier", "http://localhost/callback")
	r := newRequest(http.MethodGet, "/callback?code=c&state=state", http.NoBody).WithContext(ctx)
	ask(srv, r, "127.0.0.1")
	if tokens.saved == nil {
		t.Error("the login's token was not stored")
	}
}
