// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// TestACallerThatLeavesIsNoServerFault: requests whose caller went away while
// they were in flight leave the circuit breaker alone.
func TestACallerThatLeavesIsNoServerFault(t *testing.T) {
	for _, tc := range []struct {
		name string
		call func(*Client, context.Context) error
	}{
		{"GET", func(c *Client, ctx context.Context) error { _, err := c.GetDevices(ctx); return err }},
		{"PATCH", func(c *Client, ctx context.Context) error { return c.Patch(ctx, "d", "e", "onOffMode", "on", "") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var leave atomic.Value
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				// The server notices a client that leaves once the body is read.
				_, _ = io.Copy(io.Discard, r.Body)
				if f, _ := leave.Load().(context.CancelFunc); f != nil {
					f()
					<-r.Context().Done()
					return
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			defer srv.Close()
			c := New(Options{BaseURL: srv.URL, Tokens: stubTokens{token: "tok"}, RetryBaseDelay: time.Nanosecond})

			for range cbFailureThreshold {
				ctx, cancel := context.WithCancel(context.Background())
				leave.Store(cancel)
				if err := tc.call(c, ctx); !errors.Is(err, context.Canceled) {
					t.Fatalf("err = %v, want context.Canceled", err)
				}
			}
			leave.Store(context.CancelFunc(nil))
			if err := c.Patch(context.Background(), "d", "e", "onOffMode", "on", ""); err != nil {
				t.Errorf("the next command = %v, want it sent", err)
			}
		})
	}
}
