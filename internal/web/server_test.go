// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package web

import (
	"context"
	"encoding/json"
	"hash/fnv"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/SukramJ/go-daikin2mqtt/internal/config"
	"github.com/SukramJ/go-daikin2mqtt/internal/daikin/auth"
	"github.com/SukramJ/go-daikin2mqtt/internal/daikin/client"
	"github.com/SukramJ/go-daikin2mqtt/internal/version"
)

// --- fakes -------------------------------------------------------------

// fakeClient is a deterministic cloudClient for handler tests.
type fakeClient struct {
	devices    json.RawMessage
	devicesErr error
	patchErr   error
	rl         client.RateLimit
	gets       int
	last       json.RawMessage // the last successful answer

	lastDevice string
	lastChar   string
	lastValue  any
	lastPath   string
}

func (f *fakeClient) GetDevices(_ context.Context) (json.RawMessage, error) {
	f.gets++
	if f.devicesErr == nil {
		f.last = f.devices
	}
	return f.devices, f.devicesErr
}

func (f *fakeClient) LastDevices() (json.RawMessage, time.Time) {
	return f.last, time.Unix(1_700_000_000, 0)
}

func (f *fakeClient) Patch(_ context.Context, deviceID, _, characteristic string, value any, path string) error {
	f.lastDevice, f.lastChar, f.lastValue, f.lastPath = deviceID, characteristic, value, path
	return f.patchErr
}

func (f *fakeClient) RateLimit() client.RateLimit { return f.rl }

// fakeTokens is a deterministic tokenSource for handler tests.
type fakeTokens struct {
	saveErr error
	tokErr  error
	saved   *auth.Token
}

func (f *fakeTokens) Token(_ context.Context) (string, error) {
	if f.tokErr != nil {
		return "", f.tokErr
	}
	return "access-token", nil
}

func (f *fakeTokens) SaveError() error { return f.saveErr }

func (f *fakeTokens) SetToken(t *auth.Token) error {
	f.saved = t
	return nil
}

// newRequest is a request to the page by a name it answers to without
// credentials; httptest.NewRequest alone asks for example.com.
func newRequest(method, target string, body io.Reader) *http.Request {
	r := httptest.NewRequest(method, target, body)
	r.Host = "localhost"
	return r
}

func newTestServer(d Deps) *httptest.Server {
	return httptest.NewServer(New(d).Handler())
}

func baseDeps() Deps {
	return Deps{
		Cfg:    &config.Config{Language: "de", WebBind: "127.0.0.1:8080"},
		Client: &fakeClient{},
		Tokens: &fakeTokens{},
	}
}

// --- tests -------------------------------------------------------------

func TestConfigReportsLanguage(t *testing.T) {
	ts := newTestServer(baseDeps())
	defer ts.Close()

	res, err := http.Get(ts.URL + "/api/tools/config")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	var cv configView
	if err := json.NewDecoder(res.Body).Decode(&cv); err != nil {
		t.Fatal(err)
	}
	if cv.Language != "de" {
		t.Errorf("language = %q, want de", cv.Language)
	}
	if cv.Web.Language != "de" {
		t.Errorf("web.language = %q, want de", cv.Web.Language)
	}
}

func TestConfigDefaultsLanguageToEnglish(t *testing.T) {
	d := baseDeps()
	d.Cfg = &config.Config{}
	ts := newTestServer(d)
	defer ts.Close()

	res, _ := http.Get(ts.URL + "/api/tools/config")
	defer func() { _ = res.Body.Close() }()
	var cv configView
	_ = json.NewDecoder(res.Body).Decode(&cv)
	if cv.Language != "en" {
		t.Errorf("language = %q, want en", cv.Language)
	}
}

func TestServesSPA(t *testing.T) {
	ts := newTestServer(baseDeps())
	defer ts.Close()

	res, _ := http.Get(ts.URL + "/tools.html")
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("tools status = %d", res.StatusCode)
	}
	b, _ := io.ReadAll(res.Body)
	if !strings.Contains(string(b), "daikin2mqtt") {
		t.Error("tools.html not served")
	}

	// "/" is the dashboard, with the bridge's layout.
	for _, asset := range []string{"/", "/app.js", "/api/ui", "/i18n/de.json", "/static/app.js", "/static/style.css", "/tools-i18n/en.json", "/tools-i18n/de.json"} {
		r, err := http.Get(ts.URL + asset)
		if err != nil {
			t.Fatalf("GET %s: %v", asset, err)
		}
		_ = r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Errorf("asset %s status = %d", asset, r.StatusCode)
		}
	}
}

// The tools page takes light and dark from go-bridgeui's theme.js, as the
// dashboard does: loaded in the head without defer, served by this server, and
// with no second choice of its own.
func TestToolsPageSharesTheDashboardTheme(t *testing.T) {
	page, err := staticFS.ReadFile("assets/tools.html")
	if err != nil {
		t.Fatal(err)
	}
	head, _, _ := strings.Cut(string(page), "</head>")
	if !strings.Contains(head, `<script src="theme.js"></script>`) {
		t.Error("tools.html does not load theme.js in its head")
	}
	js, err := staticFS.ReadFile("assets/static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(js), "dataset.theme") {
		t.Error("app.js sets the theme itself; theme.js does")
	}
	srv := New(Deps{Cfg: &config.Config{}, Logger: slog.New(slog.DiscardHandler)})
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, newRequest(http.MethodGet, "/theme.js", http.NoBody))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "dataset.theme") {
		t.Errorf("GET /theme.js = %d, want the theme script", w.Code)
	}
}

func TestI18nBundlesAreValidJSON(t *testing.T) {
	ts := newTestServer(baseDeps())
	defer ts.Close()

	for _, lang := range []string{"en", "de"} {
		res, err := http.Get(ts.URL + "/tools-i18n/" + lang + ".json")
		if err != nil {
			t.Fatalf("GET %s: %v", lang, err)
		}
		var m map[string]string
		err = json.NewDecoder(res.Body).Decode(&m)
		_ = res.Body.Close()
		if err != nil {
			t.Fatalf("%s.json not valid JSON: %v", lang, err)
		}
		if _, ok := m["nav.auth"]; !ok {
			t.Errorf("%s.json missing key nav.auth", lang)
		}
	}
}

func TestBasicAuth(t *testing.T) {
	d := baseDeps()
	d.Cfg = &config.Config{WebUser: "admin", WebPassword: "s3cret"}
	ts := newTestServer(d)
	defer ts.Close()

	// No credentials → 401.
	res, _ := http.Get(ts.URL + "/api/tools/config")
	_ = res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no-auth status = %d, want 401", res.StatusCode)
	}

	// Wrong credentials → 401.
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/tools/config", http.NoBody)
	req.SetBasicAuth("admin", "wrong")
	res2, _ := http.DefaultClient.Do(req)
	_ = res2.Body.Close()
	if res2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong-auth status = %d, want 401", res2.StatusCode)
	}

	// Correct credentials → 200.
	req2, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/tools/config", http.NoBody)
	req2.SetBasicAuth("admin", "s3cret")
	res3, _ := http.DefaultClient.Do(req2)
	_ = res3.Body.Close()
	if res3.StatusCode != http.StatusOK {
		t.Fatalf("good-auth status = %d, want 200", res3.StatusCode)
	}
}

func TestAuthStatusAuthenticated(t *testing.T) {
	ts := newTestServer(baseDeps())
	defer ts.Close()

	res, _ := http.Get(ts.URL + "/api/auth/status")
	defer func() { _ = res.Body.Close() }()
	var st authStatusView
	_ = json.NewDecoder(res.Body).Decode(&st)
	if !st.Authenticated {
		t.Errorf("authenticated = false, want true")
	}
}

func TestAuthStatusReauthRequired(t *testing.T) {
	d := baseDeps()
	d.Tokens = &fakeTokens{tokErr: auth.ErrReauthRequired}
	ts := newTestServer(d)
	defer ts.Close()

	res, _ := http.Get(ts.URL + "/api/auth/status")
	defer func() { _ = res.Body.Close() }()
	var st authStatusView
	_ = json.NewDecoder(res.Body).Decode(&st)
	if st.Authenticated {
		t.Errorf("authenticated = true, want false on ErrReauthRequired")
	}
}

func TestAuthLoginRedirectsAndStoresState(t *testing.T) {
	d := baseDeps()
	d.Auth = auth.Config{ClientID: "cid", RedirectURI: "https://example/callback"}
	srv := New(d)
	rec := httptest.NewRecorder()
	req := newRequest(http.MethodGet, "/api/auth/login", http.NoBody)
	req.RemoteAddr = "127.0.0.1:40000" // who may link: TestWhoMayLinkTheAccount
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302", rec.Code)
	}
	loc := rec.Header().Get("Location")
	if !strings.Contains(loc, "state=") || !strings.Contains(loc, "code_challenge=") {
		t.Errorf("redirect missing state/challenge: %q", loc)
	}
	if len(srv.states.entries) != 1 {
		t.Errorf("expected one pending state, got %d", len(srv.states.entries))
	}
}

func TestCallbackInvalidStateRejected(t *testing.T) {
	ts := newTestServer(baseDeps())
	defer ts.Close()

	res, _ := http.Get(ts.URL + "/callback?code=abc&state=bogus")
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for unknown state", res.StatusCode)
	}
}

func TestPatchForwardsToClient(t *testing.T) {
	fc := &fakeClient{}
	d := baseDeps()
	d.Client = fc
	ts := newTestServer(d)
	defer ts.Close()

	body := `{"deviceId":"dev1","embeddedId":"climate","characteristic":"onOffMode","value":"on","path":"/p"}`
	res, err := http.Post(ts.URL+"/api/patch", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", res.StatusCode)
	}
	if fc.lastDevice != "dev1" || fc.lastChar != "onOffMode" || fc.lastValue != "on" || fc.lastPath != "/p" {
		t.Errorf("client got device=%q char=%q value=%v path=%q",
			fc.lastDevice, fc.lastChar, fc.lastValue, fc.lastPath)
	}
}

// Non-JSON content types are rejected (CSRF hardening: cross-site forms and
// no-cors fetches can only send simple content types like text/plain).
func TestPatchRejectsNonJSONContentType(t *testing.T) {
	body := `{"deviceId":"dev1","embeddedId":"climate","characteristic":"onOffMode","value":"on"}`
	for _, ct := range []string{"text/plain", "application/x-www-form-urlencoded", ""} {
		t.Run("ct="+ct, func(t *testing.T) {
			fc := &fakeClient{}
			d := baseDeps()
			d.Client = fc
			ts := newTestServer(d)
			defer ts.Close()

			req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/patch", strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			if ct != "" {
				req.Header.Set("Content-Type", ct)
			}
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = res.Body.Close() }()
			if res.StatusCode != http.StatusUnsupportedMediaType {
				t.Fatalf("status = %d, want 415", res.StatusCode)
			}
			if fc.lastDevice != "" {
				t.Errorf("client called with device %q, want no call", fc.lastDevice)
			}
		})
	}
}

func TestPatchMissingFields(t *testing.T) {
	ts := newTestServer(baseDeps())
	defer ts.Close()

	res, _ := http.Post(ts.URL+"/api/patch", "application/json",
		strings.NewReader(`{"value":1}`))
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", res.StatusCode)
	}
}

func TestDevicesEnrichedWithCatalog(t *testing.T) {
	fc := &fakeClient{
		devices: json.RawMessage(`[
			{"id":"dev1","deviceModel":"Altherma",
			 "managementPoints":[
				{"embeddedId":"climateControl","managementPointType":"climateControl",
				 "onOffMode":{"value":"on","settable":true},
				 "roomTemperature":{"value":21.5}}
			 ]}
		]`),
	}
	d := baseDeps()
	d.Client = fc
	ts := newTestServer(d)
	defer ts.Close()

	res, _ := http.Get(ts.URL + "/api/devices")
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	var out []deviceView
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 || out[0].ID != "dev1" {
		t.Fatalf("unexpected devices: %+v", out)
	}
	mp := out[0].ManagementPoints[0]
	if len(mp.Characteristics) != 2 {
		t.Fatalf("characteristics = %d, want 2", len(mp.Characteristics))
	}
	// All characteristics emitted even without a catalog (matched=false).
	for _, c := range mp.Characteristics {
		if c.Matched {
			t.Errorf("characteristic %q matched without a catalog", c.Name)
		}
	}
}

func TestRateLimitEndpoint(t *testing.T) {
	fc := &fakeClient{rl: client.RateLimit{LimitMinute: 200, RemainingMinute: 199}}
	d := baseDeps()
	d.Client = fc
	ts := newTestServer(d)
	defer ts.Close()

	res, _ := http.Get(ts.URL + "/api/ratelimit")
	defer func() { _ = res.Body.Close() }()
	// Decode into a map, not back into client.RateLimit: a round trip through
	// the same struct passes no matter what the field names are on the wire,
	// which is exactly how the snake_case mismatch survived until the UI
	// showed "undefined / undefined".
	var rl map[string]any
	if err := json.NewDecoder(res.Body).Decode(&rl); err != nil {
		t.Fatal(err)
	}
	if rl["limit_minute"] != float64(200) || rl["remaining_minute"] != float64(199) {
		t.Errorf("ratelimit = %+v", rl)
	}
}

func TestEffectiveRedirectURI(t *testing.T) {
	// Explicit config always wins, regardless of request headers.
	d := baseDeps()
	d.Auth = auth.Config{RedirectURI: "https://configured/callback"}
	cfgSrv := New(d)
	req := httptest.NewRequest(http.MethodGet, "http://ha.local/api/auth/login", http.NoBody)
	req.Header.Set("X-Ingress-Path", "/api/hassio_ingress/abc")
	if got := cfgSrv.effectiveRedirectURI(req); got != "https://configured/callback" {
		t.Errorf("configured redirect = %q, want the explicit value", got)
	}

	// Derived cases use an empty-RedirectURI server (baseDeps sets none).
	srv := New(baseDeps())
	cases := []struct {
		name    string
		host    string
		headers map[string]string
		want    string
	}{
		{
			name:    "ingress implies https and prefix",
			host:    "ha.example.com",
			headers: map[string]string{"X-Ingress-Path": "/api/hassio_ingress/abc"},
			want:    "https://ha.example.com/api/hassio_ingress/abc/callback",
		},
		{
			name:    "forwarded proto and host win",
			host:    "internal:8080",
			headers: map[string]string{"X-Forwarded-Proto": "https, http", "X-Forwarded-Host": "proxy.example.com"},
			want:    "https://proxy.example.com/callback",
		},
		{
			name: "plain http fallback",
			host: "localhost:8080",
			want: "http://localhost:8080/callback",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "http://"+tc.host+"/api/auth/login", http.NoBody)
			for k, v := range tc.headers {
				r.Header.Set(k, v)
			}
			if got := srv.effectiveRedirectURI(r); got != tc.want {
				t.Errorf("effectiveRedirectURI = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRootRedirectIngressAware(t *testing.T) {
	req := newRequest(http.MethodGet, "/callback", http.NoBody)
	if got := rootRedirect(req); got != "tools.html" {
		t.Errorf("rootRedirect without ingress = %q, want tools.html", got)
	}
	req.Header.Set("X-Ingress-Path", "/api/hassio_ingress/abc")
	if got := rootRedirect(req); got != "/api/hassio_ingress/abc/tools.html" {
		t.Errorf("rootRedirect with ingress = %q", got)
	}
}

// TestI18nBundlesCoverEveryKey guards the i18n contract: every key the SPA
// asks for must exist in both bundles, and the two bundles must agree on the
// key set. Without this a new UI string silently renders as its raw key in one
// language — the failure mode the fallback in t() is designed to survive but
// nobody wants to ship.
func TestI18nBundlesCoverEveryKey(t *testing.T) {
	load := func(lang string) map[string]string {
		t.Helper()
		b, err := staticFS.ReadFile("assets/tools-i18n/" + lang + ".json")
		if err != nil {
			t.Fatalf("read %s bundle: %v", lang, err)
		}
		var m map[string]string
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatalf("decode %s bundle: %v", lang, err)
		}
		return m
	}
	en, de := load("en"), load("de")

	for k := range en {
		if _, ok := de[k]; !ok {
			t.Errorf("key %q is missing from de.json", k)
		}
	}
	for k := range de {
		if _, ok := en[k]; !ok {
			t.Errorf("key %q is missing from en.json (English is the canonical set)", k)
		}
	}

	// Keys referenced from the markup.
	html, err := staticFS.ReadFile("assets/tools.html")
	if err != nil {
		t.Fatalf("read index.html: %v", err)
	}
	for _, attr := range []string{"data-i18n=", "data-i18n-title="} {
		for _, key := range attrValues(string(html), attr) {
			if _, ok := en[key]; !ok {
				t.Errorf("index.html references unknown i18n key %q", key)
			}
		}
	}

	// Literal keys referenced from the script, i.e. t("...") / tf("...", …).
	js, err := staticFS.ReadFile("assets/static/app.js")
	if err != nil {
		t.Fatalf("read app.js: %v", err)
	}
	for _, key := range literalI18nKeys(string(js)) {
		if _, ok := en[key]; !ok {
			t.Errorf("app.js references unknown i18n key %q", key)
		}
	}
}

// attrValues extracts the double-quoted values of an HTML attribute.
func attrValues(html, attr string) []string {
	var out []string
	for rest := html; ; {
		i := strings.Index(rest, attr+`"`)
		if i < 0 {
			return out
		}
		rest = rest[i+len(attr)+1:]
		j := strings.IndexByte(rest, '"')
		if j < 0 {
			return out
		}
		out = append(out, rest[:j])
		rest = rest[j+1:]
	}
}

// literalI18nKeys extracts t("key") / tf("key", …) call sites. Computed keys
// (t("sched.err." + code)) are skipped: the closing quote follows immediately
// only for literals, which is exactly the distinction made here.
func literalI18nKeys(js string) []string {
	var out []string
	for _, call := range []string{`t("`, `tf("`} {
		rest := js
		for {
			i := strings.Index(rest, call)
			if i < 0 {
				break
			}
			// Reject a match inside a longer identifier (e.g. "format(").
			if i > 0 {
				c := rest[i-1]
				if c == '.' || c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
					rest = rest[i+len(call):]
					continue
				}
			}
			rest = rest[i+len(call):]
			j := strings.IndexByte(rest, '"')
			if j < 0 {
				break
			}
			key := rest[:j]
			// A literal key is followed by ')' or ','; anything else is a
			// concatenation and cannot be checked statically.
			if k := j + 1; k < len(rest) && (rest[k] == ')' || rest[k] == ',') {
				out = append(out, key)
			}
			rest = rest[j+1:]
		}
	}
	return out
}

// TestStylesheetDefinesUsedClasses guards against the failure that shipped in
// 0.9.0: the ".chip" rules were left behind when the schedule UI was ported,
// so every toggle button (device picker, weekday and mode selectors) rendered
// unstyled and the pressed state was invisible. Nothing else catches this —
// missing CSS is not a syntax error and no test rendered the page.
func TestStylesheetDefinesUsedClasses(t *testing.T) {
	css, err := staticFS.ReadFile("assets/static/style.css")
	if err != nil {
		t.Fatalf("read style.css: %v", err)
	}
	html, err := staticFS.ReadFile("assets/tools.html")
	if err != nil {
		t.Fatalf("read index.html: %v", err)
	}
	js, err := staticFS.ReadFile("assets/static/app.js")
	if err != nil {
		t.Fatalf("read app.js: %v", err)
	}

	used := map[string]bool{}
	for _, v := range attrValues(string(html), "class=") {
		for cls := range strings.FieldsSeq(v) {
			used[cls] = true
		}
	}
	for _, cls := range jsClassNames(string(js)) {
		used[cls] = true
	}

	styled := string(css)
	for cls := range used {
		// A class assembled at runtime ("tone-" + tone) cannot be checked.
		if cls == "" || strings.HasSuffix(cls, "-") {
			continue
		}
		// The name must end at the selector boundary: a plain substring search
		// would accept ".chips" (or ".chipXX") as a rule for "chip".
		re := regexp.MustCompile(`\.` + regexp.QuoteMeta(cls) + `(?:[^A-Za-z0-9_-]|$)`)
		if !re.MatchString(styled) {
			t.Errorf("class %q is used in the UI but has no rule in style.css", cls)
		}
	}
}

// jsClassNames extracts the literal class argument of el(tag, class, …) calls,
// which is how app.js builds every element.
func jsClassNames(js string) []string {
	var out []string
	rest := js
	for {
		i := strings.Index(rest, "el(\"")
		if i < 0 {
			return out
		}
		rest = rest[i+4:]
		// Skip the tag name.
		j := strings.IndexByte(rest, '"')
		if j < 0 {
			return out
		}
		rest = rest[j+1:]
		// The class argument follows as `, "…"` when it is a literal.
		if !strings.HasPrefix(rest, ", \"") {
			continue
		}
		rest = rest[3:]
		k := strings.IndexByte(rest, '"')
		if k < 0 {
			return out
		}
		out = append(out, strings.Fields(rest[:k])...)
		rest = rest[k+1:]
	}
}

// TestAssetsRevalidate guards the fix for a UI that looked unchanged after an
// upgrade: files in an embed.FS carry no modification time, so net/http sends
// neither Last-Modified nor ETag, and a response with no validator and no
// Cache-Control is cached heuristically — the browser kept serving the
// previous style.css and app.js.
func TestAssetsRevalidate(t *testing.T) {
	ts := newTestServer(baseDeps())
	defer ts.Close()

	for _, asset := range []string{"/tools.html", "/static/style.css", "/static/app.js", "/tools-i18n/de.json"} {
		res, err := http.Get(ts.URL + asset)
		if err != nil {
			t.Fatalf("GET %s: %v", asset, err)
		}
		etag := res.Header.Get("ETag")
		cc := res.Header.Get("Cache-Control")
		_ = res.Body.Close()

		if cc != "no-cache" {
			t.Errorf("%s: Cache-Control = %q, want no-cache", asset, cc)
		}
		if etag == "" {
			t.Errorf("%s: no ETag, so the browser has nothing to revalidate against", asset)
			continue
		}

		// A matching validator must produce 304, otherwise revalidation would
		// cost a full body on every request.
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, ts.URL+asset, http.NoBody)
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		req.Header.Set("If-None-Match", etag)
		res2, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("conditional GET %s: %v", asset, err)
		}
		_ = res2.Body.Close()
		if res2.StatusCode != http.StatusNotModified {
			t.Errorf("%s: conditional GET = %d, want 304", asset, res2.StatusCode)
		}
	}
}

// TestRateLimitViewUsesSnakeCase pins the field names the SPA reads. The
// client struct has no JSON tags, so encoding it directly emitted Go field
// names and the status panel rendered "undefined / undefined".
func TestRateLimitViewUsesSnakeCase(t *testing.T) {
	ts := newTestServer(baseDeps())
	defer ts.Close()

	res, err := http.Get(ts.URL + "/api/ratelimit")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	var got map[string]any
	err = json.NewDecoder(res.Body).Decode(&got)
	_ = res.Body.Close()
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	for _, key := range []string{
		"limit_minute", "remaining_minute", "limit_day", "remaining_day",
		"retry_after", "reset_at", "updated",
	} {
		if _, ok := got[key]; !ok {
			t.Errorf("response has no %q field: %v", key, got)
		}
	}
}

// TestIngressPrefixRejectsOffSiteRedirects covers the header validation that
// guards both the post-callback redirect and the derived OAuth redirect_uri.
// A leading-slash check alone is not enough: browsers read "/\host" as
// protocol-relative just like "//host", so it would redirect off-site.
func TestIngressPrefixRejectsOffSiteRedirects(t *testing.T) {
	cases := []struct {
		header string
		want   string
	}{
		// Accepted: genuine ingress paths.
		{"/api/hassio_ingress/abc123", "/api/hassio_ingress/abc123"},
		{"/api/hassio_ingress/abc123/", "/api/hassio_ingress/abc123"},
		{"/", ""},

		// Rejected: every way of naming another host.
		{"//evil.example", ""},
		{`/\evil.example`, ""},       // read as protocol-relative by browsers
		{`/\/evil.example`, ""},      //
		{"https://evil.example", ""}, // absolute URL
		{"/x:8080", ""},              // colon could introduce a scheme
		{`/api/ingress\..\evil`, ""}, // backslash used for normalisation
		{"evil.example", ""},         // not absolute at all
		{"", ""},                     // header absent
	}
	for _, c := range cases {
		r := newRequest(http.MethodGet, "/callback", http.NoBody)
		if c.header != "" {
			r.Header.Set("X-Ingress-Path", c.header)
		}
		if got := ingressPrefix(r); got != c.want {
			t.Errorf("ingressPrefix(%q) = %q, want %q", c.header, got, c.want)
		}
	}
}

// TestErrorPageEscapesUserInput pins the escaping of the OAuth error page. The
// message embeds query parameters echoed back by the identity provider, so a
// crafted ?error= must not become markup.
func TestErrorPageEscapesUserInput(t *testing.T) {
	ts := newTestServer(baseDeps())
	defer ts.Close()

	payload := `<script>alert(1)</script>`
	res, err := http.Get(ts.URL + "/callback?error=" + url.QueryEscape(payload) +
		"&error_description=" + url.QueryEscape(`"onload="alert(2)`))
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	body, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()

	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", res.StatusCode)
	}
	got := string(body)
	if strings.Contains(got, "<script>") {
		t.Errorf("the response contains unescaped markup:\n%s", got)
	}
	// The message must still be readable, just inert.
	if !strings.Contains(got, "&lt;script&gt;") {
		t.Errorf("the escaped message is missing from the page:\n%s", got)
	}
	if strings.Contains(got, `onload="alert(2)`) {
		t.Errorf("an attribute-breaking payload survived:\n%s", got)
	}
}

// TestDeviceViewMarksSchedulable pins which devices a schedule may drive. The
// rule lives on the server so the browser cannot apply it differently: a
// block writes hvac_mode and temperature_setpoint, which live on a
// climateControl point, so a gateway (the Home Hub) is not schedulable.
func TestDeviceViewMarksSchedulable(t *testing.T) {
	d := baseDeps()
	d.Client = &fakeClient{devices: json.RawMessage(`[
      {"id":"dev-climate","managementPoints":[
        {"embeddedId":"climateControl","managementPointType":"climateControl",
         "name":{"value":"Wohnzimmer"}},
        {"embeddedId":"outdoorUnit","managementPointType":"outdoorUnit",
         "serialNumber":{"value":"ODU0000000009"}}]},
      {"id":"dev-hub","managementPoints":[
        {"embeddedId":"gateway","managementPointType":"gateway",
         "softwareVersion":{"value":"1.2.3"}}]}
    ]`)}
	ts := newTestServer(d)
	defer ts.Close()

	res, err := http.Get(ts.URL + "/api/devices")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	var got []deviceView
	err = json.NewDecoder(res.Body).Decode(&got)
	_ = res.Body.Close()
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("devices = %d, want 2", len(got))
	}
	for _, dv := range got {
		want := dv.ID == "dev-climate"
		if dv.Schedulable != want {
			t.Errorf("%s: schedulable = %v, want %v", dv.ID, dv.Schedulable, want)
		}
	}
	if got[0].Name != "Wohnzimmer" {
		t.Errorf("name = %q, want Wohnzimmer", got[0].Name)
	}
}

// TestAssetETagTracksContent guards the validator itself: it must fingerprint
// the asset content, not the build version. A version-based ETag is stale for
// anyone running a build between releases — a main build or the :latest image
// carries the same version string with different files, and the browser would
// keep the old copy on the strength of a matching ETag.
func TestAssetETagTracksContent(t *testing.T) {
	if assetsETag == "" {
		t.Fatal("no asset ETag")
	}
	if strings.Contains(assetsETag, version.Version) {
		t.Errorf("ETag %s is derived from the build version, not from the assets", assetsETag)
	}

	// Same tree, same fingerprint — the walk must be order-stable.
	h := fnv.New64a()
	err := fs.WalkDir(staticFS, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := staticFS.ReadFile(path)
		if err != nil {
			return err
		}
		_, _ = h.Write([]byte(path))
		_, _ = h.Write(b)
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	if want := `"` + strconv.FormatUint(h.Sum64(), 36) + `"`; assetsETag != want {
		t.Errorf("ETag = %s, want %s", assetsETag, want)
	}
}
