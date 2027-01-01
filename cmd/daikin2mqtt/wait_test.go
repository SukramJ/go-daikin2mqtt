// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package main

import (
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/SukramJ/go-bridgeui/diagreport"
)

// After a power cut the broker may be ready later than the bridge: the start
// waits for it instead of ending the process, which a Home Assistant add-on
// would not survive without a person. Stopping it while it waits is a normal
// stop. Bite: call lifecycle.Start directly.
func TestStartWaitsForTheBroker(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close() // nobody listens: the broker is still booting

	dir := t.TempDir()
	t.Setenv("DAIKIN_DATA_DIR", dir)
	t.Setenv("HOME", dir)
	write := func(name, text string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	_, port, _ := strings.Cut(addr, ":")
	path := write("config.yaml", ""+fmt.Sprintf("MQTT_SERVER: 127.0.0.1\nMQTT_PORT: %s\n", port))
	capture := diagreport.NewCapture(slog.DiscardHandler, diagreport.CaptureOptions{Redactor: diagreport.NewRedactor()})
	done := make(chan error, 1)
	go func() {
		done <- run(path, "../../characteristics.yaml", slog.New(capture), new(slog.LevelVar), capture)
	}()

	select {
	case err := <-done:
		t.Fatalf("the daemon ended while the broker was away: %v", err)
	case <-time.After(500 * time.Millisecond):
	}

	if ln, err = net.Listen("tcp", addr); err != nil {
		t.Skipf("the port was taken meanwhile: %v", err)
	}
	defer func() { _ = ln.Close() }()
	_ = ln.(*net.TCPListener).SetDeadline(time.Now().Add(20 * time.Second))
	conn, err := ln.Accept()
	if err != nil {
		t.Fatalf("no second attempt once the broker was there: %v", err)
	}
	defer func() { _ = conn.Close() }()

	self, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if err := self.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if fatalErr(err) {
			t.Fatalf("a stop while waiting ended with %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the daemon did not stop")
	}
}
