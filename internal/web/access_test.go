// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package web

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/SukramJ/go-daikin2mqtt/internal/config"
	"github.com/SukramJ/go-daikin2mqtt/internal/daikin/auth"
)

// ingress is where Home Assistant's Ingress connects from.
const ingress = "172.30.32.2"

// ask sends r to srv as if it came from peer and returns the answer.
func ask(srv *Server, r *http.Request, peer string) *httptest.ResponseRecorder {
	r.RemoteAddr = peer + ":40000"
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, r)
	return w
}

// changes are the tools page's routes that change something, each with a
// request the page could send.
var changes = []struct{ method, target, body string }{
	{http.MethodPost, "/api/patch", `{"deviceId":"d","embeddedId":"e","characteristic":"onOffMode","value":"on"}`},
	{http.MethodPost, "/api/schedules", `{"schedule":{"name":"New"}}`},
	{http.MethodPut, "/api/schedules/plan", `{"schedule":{"name":"Plan"}}`},
	{http.MethodDelete, "/api/schedules/plan", ""},
	{http.MethodPost, "/api/schedules/plan/enable", `{"enabled":false}`},
}

// TestChangesWantTheSameOrigin sends every change from the page's own origin,
// from another one and without the content type. Bite: register one of the
// routes with mux.HandleFunc.
func TestChangesWantTheSameOrigin(t *testing.T) {
	for _, c := range changes {
		send := func(contentType, origin string) int {
			srv, _ := scheduleServer(t, nil)
			srv.client = &fakeClient{}
			r := newRequest(c.method, c.target, strings.NewReader(c.body))
			if contentType != "" {
				r.Header.Set("Content-Type", contentType)
			}
			if origin != "" {
				r.Header.Set("Origin", origin)
			}
			return ask(srv, r, "192.0.2.1").Code
		}
		for _, origin := range []string{"", "http://localhost"} {
			if got := send("application/json", origin); got == http.StatusForbidden || got == http.StatusUnsupportedMediaType {
				t.Errorf("%s %s with Origin %q = %d, want it to reach the route", c.method, c.target, origin, got)
			}
		}
		for _, origin := range []string{"http://other.example", "null"} {
			if got := send("application/json", origin); got != http.StatusForbidden {
				t.Errorf("%s %s with Origin %q = %d, want 403", c.method, c.target, origin, got)
			}
		}
		if got := send("", ""); got != http.StatusUnsupportedMediaType {
			t.Errorf("%s %s without Content-Type = %d, want 415", c.method, c.target, got)
		}
	}
}

// TestEveryChangeOfTheToolsPageIsListed keeps changes complete, and the page's
// script sending the content type the routes want.
func TestEveryChangeOfTheToolsPageIsListed(t *testing.T) {
	js, err := staticFS.ReadFile("assets/static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	calls := regexp.MustCompile(`(?s)fetch\([^;]*?method: "(\w+)"[^;]*?\}\);`).FindAllStringSubmatch(string(js), -1)
	if n := strings.Count(string(js), "method: \""); len(calls) != n || n != len(changes) {
		t.Fatalf("the script has %d changes, %d of them read; the tests know %d", n, len(calls), len(changes))
	}
	for _, c := range calls {
		if !strings.Contains(c[0], `"Content-Type": "application/json"`) {
			t.Errorf("a %s without Content-Type: %s", c[1], c[0])
		}
	}
}

// TestWhoMayOpenThePage covers the three keys and the credentials.
func TestWhoMayOpenThePage(t *testing.T) {
	addon := config.Config{WebTrustedProxies: config.StringList{ingress + "/32"}, WebAllowedPeers: config.StringList{ingress}}
	login := config.Config{WebTrustedProxies: addon.WebTrustedProxies, WebUser: "u", WebPassword: "p"}
	for _, tc := range []struct {
		name       string
		cfg        config.Config
		host, peer string
		want       int
	}{
		{"by address", config.Config{}, "192.0.2.10:8080", "192.0.2.1", http.StatusOK},
		{"by an unknown name", config.Config{}, "nas.local:8080", "192.0.2.1", http.StatusForbidden},
		{"by an allowed name", config.Config{WebAllowedHosts: config.StringList{"nas.local"}}, "nas.local:8080", "192.0.2.1", http.StatusOK},
		{"add-on, Ingress", addon, "ha.example.com", ingress, http.StatusOK},
		{"add-on, mapped port", addon, "192.0.2.10:8080", "192.0.2.1", http.StatusForbidden},
		{"add-on with credentials, mapped port", login, "ha.example.com:8080", "192.0.2.1", http.StatusUnauthorized},
		{"add-on with credentials, Ingress", login, "ha.example.com", ingress, http.StatusUnauthorized},
	} {
		srv := New(Deps{Cfg: &tc.cfg, Logger: slog.New(slog.DiscardHandler)})
		r := newRequest(http.MethodGet, "/api/tools/config", http.NoBody)
		r.Host = tc.host
		if got := ask(srv, r, tc.peer).Code; got != tc.want {
			t.Errorf("%s = %d, want %d", tc.name, got, tc.want)
		}
	}
}

// TestLoginThroughTheAddOn runs the OAuth login as the browser does: the login
// link, then the return from Daikin's portal, a cross-site GET.
func TestLoginThroughTheAddOn(t *testing.T) {
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"at","refresh_token":"rt","expires_in":3600}`)
	}))
	defer idp.Close()
	prev := auth.TokenURL
	auth.TokenURL = idp.URL
	defer func() { auth.TokenURL = prev }()

	const prefix, proxyURI = "/api/hassio_ingress/abc", "https://daikin.example.com/callback"
	addon := config.Config{WebTrustedProxies: config.StringList{ingress + "/32"}, WebAllowedPeers: config.StringList{ingress + "/32"}}
	login := config.Config{WebTrustedProxies: addon.WebTrustedProxies, WebUser: "u", WebPassword: "p"}
	for _, tc := range []struct {
		name     string
		cfg      config.Config
		redirect string // the redirect_uri option
		want     string // the redirect_uri sent
		peer     string // where the callback comes from
		status   int    // of the callback
	}{
		{"Ingress", addon, "", "https://ha.example.com" + prefix + "/callback", ingress, http.StatusFound},
		{"Ingress with credentials", login, "", "https://ha.example.com" + prefix + "/callback", ingress, http.StatusFound},
		{"proxy to the mapped port with credentials", login, proxyURI, proxyURI, "192.0.2.5", http.StatusFound},
		// Without credentials the add-on serves Ingress only (DOCS.md).
		{"proxy to the mapped port", addon, proxyURI, proxyURI, "192.0.2.5", http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tokens := &fakeTokens{}
			srv := New(Deps{
				Cfg: &tc.cfg, Auth: auth.Config{ClientID: "cid", RedirectURI: tc.redirect},
				Tokens: tokens, Logger: slog.New(slog.DiscardHandler),
			})
			get := func(target, host, peer string) *httptest.ResponseRecorder {
				r := newRequest(http.MethodGet, target, http.NoBody)
				r.Host = host
				r.Header.Set("Sec-Fetch-Site", "cross-site")
				r.Header.Set("Referer", "https://idp.onecta.daikineurope.com/")
				if peer == ingress {
					r.Header.Set("X-Ingress-Path", prefix)
				}
				if tc.cfg.WebUser != "" {
					r.SetBasicAuth(tc.cfg.WebUser, tc.cfg.WebPassword)
				}
				return ask(srv, r, peer)
			}
			start := get("/api/auth/login", "ha.example.com", ingress)
			to, err := url.Parse(start.Header().Get("Location"))
			if err != nil || start.Code != http.StatusFound || to.Query().Get("redirect_uri") != tc.want {
				t.Fatalf("login = %d to %v (%v), want redirect_uri %s", start.Code, to, err, tc.want)
			}
			back, _ := url.Parse(tc.want)
			got := get("/callback?code=c&state="+url.QueryEscape(to.Query().Get("state")), back.Host, tc.peer)
			if got.Code != tc.status || (tokens.saved != nil) != (tc.status == http.StatusFound) {
				t.Errorf("callback = %d, token stored %v; want %d", got.Code, tokens.saved != nil, tc.status)
			}
		})
	}
}
