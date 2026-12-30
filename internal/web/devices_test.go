// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SukramJ/go-daikin2mqtt/internal/daikin/client"
)

// TestDevicesComeFromTheLastPoll: once a poll has answered, the device tree
// costs no cloud request, however often it is asked for.
func TestDevicesComeFromTheLastPoll(t *testing.T) {
	fc := &fakeClient{devices: json.RawMessage(`[{"id":"dev"}]`)}
	d := baseDeps()
	d.Client = fc
	srv := New(d)
	get := func() *httptest.ResponseRecorder {
		r := newRequest(http.MethodGet, "/api/devices", http.NoBody)
		r.Header.Set("Sec-Fetch-Site", "cross-site")
		return ask(srv, r, "192.0.2.1")
	}
	for range 200 {
		if w := get(); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"dev"`) {
			t.Fatalf("GET /api/devices = %d %s", w.Code, w.Body)
		}
	}
	if fc.gets != 1 {
		t.Errorf("cloud requests = %d, want 1, the first", fc.gets)
	}
}

// TestDevicesWithoutAPoll: while no poll has succeeded, the page asks the
// cloud itself, but not on every request.
func TestDevicesWithoutAPoll(t *testing.T) {
	fc := &fakeClient{devicesErr: client.ErrRateLimited}
	d := baseDeps()
	d.Client = fc
	srv := New(d)
	now := time.Unix(1_700_000_000, 0)
	srv.states.now = func() time.Time { return now }
	get := func() int {
		return ask(srv, newRequest(http.MethodGet, "/api/devices", http.NoBody), "192.0.2.1").Code
	}
	for range 5 {
		if got := get(); got < 500 {
			t.Fatalf("GET /api/devices = %d, want an error", got)
		}
	}
	if fc.gets != 1 {
		t.Errorf("cloud requests = %d, want 1", fc.gets)
	}
	now = now.Add(time.Minute)
	fc.devices, fc.devicesErr = json.RawMessage(`[]`), nil
	if got := get(); got != http.StatusOK || fc.gets != 2 {
		t.Errorf("a minute later = %d after %d requests, want 200 after 2", got, fc.gets)
	}
}
