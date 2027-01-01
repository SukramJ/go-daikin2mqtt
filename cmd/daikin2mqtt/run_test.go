// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SukramJ/go-bridgeui/diagreport"
)

// logBuffer is the daemon's log.
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// freePort is an address nobody listens on.
func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	return ln.Addr().String()
}

// startDaemon runs the daemon without a broker and with the page on webBind.
func startDaemon(t *testing.T, webBind, more string) (dir string, logged *logBuffer) {
	t.Helper()
	dir = t.TempDir()
	t.Setenv("DAIKIN_DATA_DIR", dir)
	_, brokerPort, _ := net.SplitHostPort(freePort(t))
	file := filepath.Join(dir, "c.yaml")
	if err := os.WriteFile(file, fmt.Appendf(nil,
		"TOKEN_STORE_PATH: %s\nSCHEDULE_STORE_PATH: %s\nMQTT_SERVER: 127.0.0.1\nMQTT_PORT: %s\nWEB_ENABLE: true\nWEB_BIND: %s\n%s",
		filepath.Join(dir, "token-store.json"), filepath.Join(dir, "schedules.json"), brokerPort, webBind, more), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "schedules.json"), []byte(brokenSchedules), 0o600); err != nil {
		t.Fatal(err)
	}
	logged = &logBuffer{}
	capture := diagreport.NewCapture(slog.NewTextHandler(logged, nil), diagreport.CaptureOptions{Redactor: diagreport.NewRedactor()})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, file, "../../characteristics.yaml", slog.New(capture), &slog.LevelVar{}, capture)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if fatalErr(err) {
				t.Errorf("run: %v", err)
			}
		case <-time.After(9 * time.Second):
			t.Error("the daemon takes longer to stop than docker waits")
		}
	})
	return dir, logged
}

// brokenSchedules is a file cut short, as by a full disk.
const brokenSchedules = `{"version":1,"schedules":[{"id":"werktag"`

func waitUntil(t *testing.T, what string, logged *logBuffer, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s; log:\n%s", what, logged)
}

// fetch is a GET of the page, or 0 when it does not answer.
func fetch(t *testing.T, url string) (code int, body string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, ""
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// Without its broker the bridge shows its page, which says what is missing. The
// health check stays green, because starting the bridge again would not bring
// the broker back.
func TestThePageRunsWithoutABroker(t *testing.T) {
	bind := freePort(t)
	_, logged := startDaemon(t, bind, "")
	var code int
	var body string
	waitUntil(t, "the page", logged, func() bool { code, body = fetch(t, "http://"+bind+"/api/health"); return code != 0 })
	if code != http.StatusOK {
		t.Errorf("health answers %d: %s", code, body)
	}
	if !strings.Contains(body, "val.disconnected") {
		t.Errorf("the page does not say that the broker is missing: %s", body)
	}
	if n := strings.Count(logged.String(), "level=WARN"); n > 15 {
		t.Errorf("%d warnings within seconds of a missing broker:\n%s", n, logged)
	}
}

// A schedules file nobody can read costs the schedules, and not the bridge. The
// page names it, and it stays as it is.
func TestAnUnusableSchedulesFileDoesNotEndTheBridge(t *testing.T) {
	bind := freePort(t)
	dir, logged := startDaemon(t, bind, "SCHEDULE_ENABLE: true\n")
	var body string
	waitUntil(t, "the page", logged, func() bool { _, body = fetch(t, "http://"+bind+"/api/health"); return body != "" })
	if !strings.Contains(body, "val.scheduleUnusable") || !strings.Contains(body, "schedules.json") {
		t.Errorf("the page does not name the file: %s", body)
	}
	if code, body := fetch(t, "http://"+bind+"/api/schedules"); code != http.StatusServiceUnavailable || !strings.Contains(body, "schedules_unusable") {
		t.Errorf("GET /api/schedules = %d %s", code, body)
	}
	if !strings.Contains(logged.String(), "daikin2mqtt.schedules_unusable") {
		t.Errorf("nothing in the log:\n%s", logged)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "schedules.json")); err != nil || string(b) != brokenSchedules {
		t.Errorf("the file was changed: %s, %v", b, err)
	}
}

// A taken web port costs the page, not the bridge.
func TestATakenWebPortDoesNotEndTheBridge(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	_, logged := startDaemon(t, ln.Addr().String(), "")
	waitUntil(t, "the port in the log", logged, func() bool { return strings.Contains(logged.String(), "web.listen_failed") })
	// startDaemon fails the test when the daemon has ended with an error.
}

// A Faikin broker of its own that is away does not end the bridge, and is found
// once it is there.
func TestAMissingFaikinBrokerDoesNotEndTheBridge(t *testing.T) {
	addr := freePort(t)
	_, port, _ := net.SplitHostPort(addr)
	bind := freePort(t)
	_, logged := startDaemon(t, bind, fmt.Sprintf(""+
		"LOCAL_MODE: true\nLOCAL_FAIKIN_SERVER: 127.0.0.1\nLOCAL_FAIKIN_PORT: %s\nLOCAL_DEVICE_MAP: {dev1: AC}\n", port))
	waitUntil(t, "a second attempt", logged, func() bool { return strings.Count(logged.String(), "broker=faikin") > 1 })
	if code, _ := fetch(t, "http://"+bind+"/api/health"); code != http.StatusOK {
		t.Errorf("health answers %d", code)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Skipf("the port was taken meanwhile: %v", err)
	}
	defer func() { _ = ln.Close() }()
	_ = ln.(*net.TCPListener).SetDeadline(time.Now().Add(10 * time.Second))
	conn, err := ln.Accept()
	if err != nil {
		t.Fatalf("no attempt once the broker was there: %v", err)
	}
	_ = conn.Close()
}
