// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package main

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SukramJ/go-bridgeui/diagreport"

	"github.com/SukramJ/go-daikin2mqtt/internal/daikin/auth"
	"github.com/SukramJ/go-daikin2mqtt/internal/diag"
)

// Every token the bridge gets at run time — stored, refreshed or from a login
// in the web UI — is masked from then on, on the console and in the reports
// alike. Bite: take one take() out of auth.TokenSource, or one of the two
// tokens out of redactTokens.
func TestEveryTokenTeachesTheRedactor(t *testing.T) {
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"access-refreshed","refresh_token":"refresh-refreshed","expires_in":3600}`))
	}))
	defer idp.Close()
	prev := auth.TokenURL
	auth.TokenURL = idp.URL
	defer func() { auth.TokenURL = prev }()

	store := auth.NewStore(filepath.Join(t.TempDir(), "token-store.json"))
	if err := store.Save(&auth.Token{AccessToken: "access-stored", RefreshToken: "refresh-stored", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	red := diagreport.NewRedactor()
	var out bytes.Buffer
	log := slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{ReplaceAttr: redactAttr(red)}))
	quiet := func(origin string) {
		t.Helper()
		out.Reset()
		log.Warn("client.request", slog.String("detail", "quoted access-"+origin+" and refresh-"+origin+" in an error text"))
		if s := out.String(); strings.Contains(s, "access-"+origin) || strings.Contains(s, "refresh-"+origin) {
			t.Errorf("the console carries a %s token: %s", origin, s)
		}
	}

	tokens := auth.NewTokenSource(auth.Config{}, store, nil)
	redactTokens(tokens, red)
	if got, err := tokens.Token(t.Context()); err != nil || got != "access-stored" {
		t.Fatalf("Token = %q, %v", got, err)
	}
	quiet("stored")
	tokens.Invalidate()
	if got, err := tokens.Token(t.Context()); err != nil || got != "access-refreshed" {
		t.Fatalf("Token = %q, %v", got, err)
	}
	quiet("refreshed")
	if err := tokens.SetToken(&auth.Token{AccessToken: "access-login", RefreshToken: "refresh-login"}); err != nil {
		t.Fatal(err)
	}
	quiet("login")
}

// The public variant of a failed start holds neither the broker nor a login,
// whether the configuration is refused or the broker cannot be reached.
// Bite: drop IdentifyConfig from run.
func TestFailedStartNamesNobody(t *testing.T) {
	for name, tc := range map[string]struct {
		env  map[string]string
		code diagreport.Code
	}{
		"refused configuration": {
			env: map[string]string{
				"DAIKIN_WEB_ENABLE": "true", "DAIKIN_WEB_ALLOWED_HOSTS": "sentinel-broker:1883",
				"DAIKIN_MQTT_CLIENT_ID": "sentinel-login daikin",
			},
			code: diagreport.CodeConfigInvalid,
		},
		"no broker": {code: diagreport.CodeMQTTUnreachable},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("DAIKIN_DATA_DIR", dir)
			t.Setenv("DAIKIN_MQTT_SERVER", "sentinel-broker")
			t.Setenv("DAIKIN_MQTT_LOGIN", "sentinel-login")
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			capture := diagreport.NewCapture(slog.DiscardHandler, diagreport.CaptureOptions{Redactor: diagreport.NewRedactor()})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				done <- run(ctx, "", "../../characteristics.yaml", slog.New(capture), new(slog.LevelVar), capture)
			}()
			// The store is opened only once the report is there: Open takes a file
			// the daemon is just writing for a remnant of a crash and removes it.
			reports := filepath.Join(dir, "diagreports")
			for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
				if found, _ := filepath.Glob(filepath.Join(reports, string(diagreport.KindStartup)+"-*.json")); len(found) > 0 {
					break
				}
			}
			st, err := diagreport.Open(diagreport.Options{Dir: reports, Bridge: diag.Bridge()})
			if err != nil {
				t.Fatal(err)
			}
			heads := st.List(diagreport.KindStartup)
			if name == "no broker" {
				// The report is there while the daemon goes on trying.
				cancel()
				if err := <-done; fatalErr(err) {
					t.Fatalf("a stop while waiting ended with %v", err)
				}
			} else if err := <-done; err == nil {
				t.Fatal("the start succeeded")
			}
			if len(heads) != 1 || heads[0].Code != tc.code {
				t.Fatalf("reports %+v, want one with code %s", heads, tc.code)
			}
			r, err := st.Get(heads[0].ID)
			if err != nil {
				t.Fatal(err)
			}
			full, _ := r.JSON(diagreport.Full)
			if !strings.Contains(string(full), "sentinel-broker") {
				t.Fatalf("the full report does not name the broker, so this shows nothing: %s", full)
			}
			// The dial error alone gives the broker away by its form, a login not.
			for _, want := range []string{"sentinel-broker", "sentinel-login"} {
				if !slices.ContainsFunc(r.Identifiers, func(id diagreport.Identifier) bool { return id.Value == want }) {
					t.Errorf("the report does not name %s as an identifier", want)
				}
			}
			public, _ := r.JSON(diagreport.Public)
			for _, text := range []string{string(public), r.Issue()} {
				if i := strings.Index(text, "sentinel"); i >= 0 {
					t.Errorf("the public variant holds …%s…", text[max(0, i-80):min(len(text), i+80)])
				}
			}
		})
	}
}
