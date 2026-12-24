// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package main

import (
	"bytes"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SukramJ/go-bridgeui/diagreport"

	"github.com/SukramJ/go-daikin2mqtt/internal/daikin/auth"
	"github.com/SukramJ/go-daikin2mqtt/internal/diag"
)

// Every access token the cloud client is handed is masked from then on,
// on the console and in the reports alike.
func TestRedactingTokensTeachesTheRedactor(t *testing.T) {
	const access = "eyJhbGciOiJSUzI1NiJ9.access.sig"
	store := auth.NewStore(filepath.Join(t.TempDir(), "token-store.json"))
	if err := store.Save(&auth.Token{AccessToken: access, RefreshToken: "refresh-1", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	red := diagreport.NewRedactor()
	red.AddSecretKey(diag.SecretKeys...)
	tokens := redactingTokens{TokenSource: auth.NewTokenSource(auth.Config{}, store, nil), red: red}
	got, err := tokens.Token(t.Context())
	if err != nil || got != access {
		t.Fatalf("Token = %q, %v", got, err)
	}
	var out bytes.Buffer
	log := slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{ReplaceAttr: redactAttr(red)}))
	log.Warn("client.request", slog.String("detail", "quoted "+access+" in an error text"), slog.String("refresh_token", "refresh-1"))
	if s := out.String(); strings.Contains(s, access) || strings.Contains(s, "refresh-1") {
		t.Fatalf("the console carries a token: %s", s)
	}
}
