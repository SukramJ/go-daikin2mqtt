// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package auth

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// rotatingProvider is a token endpoint that takes each refresh token once and
// holds its answer back until release is closed. started receives one value per
// request. That ONECTA takes a refresh token only once is not verified.
func rotatingProvider(t *testing.T) (started chan struct{}, release chan struct{}) {
	t.Helper()
	started, release = make(chan struct{}, 10), make(chan struct{})
	var mu sync.Mutex
	valid := "rt1"
	tokenServer(t, func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		mu.Lock()
		ok := r.Form.Get("refresh_token") == valid
		if ok {
			valid = "rt2"
		}
		mu.Unlock()
		started <- struct{}{}
		<-release
		w.Header().Set("Content-Type", "application/json")
		if !ok {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		_, _ = w.Write([]byte(`{"access_token":"fresh","refresh_token":"rt2","expires_in":3600}`))
	})
	return started, release
}

func expiredSource(t *testing.T) (*TokenSource, *Store) {
	t.Helper()
	st := NewStore(filepath.Join(t.TempDir(), "token.json"))
	ts := NewTokenSource(testConfig(), st, nil)
	if err := ts.SetToken(&Token{AccessToken: "stale", RefreshToken: "rt1", ExpiresAt: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	return ts, st
}

// TestRefreshOutlivesItsCaller: the caller leaves while the provider's answer
// is under way; the new token set is kept and stored all the same.
func TestRefreshOutlivesItsCaller(t *testing.T) {
	started, release := rotatingProvider(t)
	ts, st := expiredSource(t)

	ctx, cancel := context.WithCancel(context.Background())
	left := make(chan error, 1)
	go func() {
		_, err := ts.Token(ctx)
		left <- err
	}()
	<-started
	cancel()
	if err := <-left; !errors.Is(err, context.Canceled) {
		t.Fatalf("the caller that left got %v, want context.Canceled", err)
	}
	close(release)

	if at, err := ts.Token(context.Background()); err != nil || at != "fresh" {
		t.Fatalf("Token after the caller left = %q, %v; want fresh", at, err)
	}
	if got, err := st.Load(); err != nil || got.RefreshToken != "rt2" {
		t.Errorf("stored = %+v, %v; want the rotated refresh token", got, err)
	}
	if n := len(started); n != 0 {
		t.Errorf("%d further refreshes sent, want none", n)
	}
}

// TestALoginDuringARefreshWins: a login that completes while a refresh of the
// old token is under way is not overwritten by that refresh.
func TestALoginDuringARefreshWins(t *testing.T) {
	started, release := rotatingProvider(t)
	ts, st := expiredSource(t)
	go func() { _, _ = ts.Token(context.Background()) }()
	<-started
	if err := ts.SetToken(&Token{AccessToken: "login", RefreshToken: "rt-login", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := ts.Settle(context.Background()); err != nil {
		t.Fatal(err)
	}
	if at, err := ts.Token(context.Background()); err != nil || at != "login" {
		t.Errorf("Token = %q, %v; want the login's", at, err)
	}
	if got, err := st.Load(); err != nil || got.RefreshToken != "rt-login" {
		t.Errorf("stored = %+v, %v; want the login's", got, err)
	}
}

// TestSettleWaitsForTheRefresh: what the daemon does before it exits.
func TestSettleWaitsForTheRefresh(t *testing.T) {
	started, release := rotatingProvider(t)
	ts, st := expiredSource(t)
	if err := ts.Settle(context.Background()); err != nil {
		t.Fatalf("Settle without a refresh = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _, _ = ts.Token(ctx) }()
	<-started
	cancel()

	short, stop := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer stop()
	if err := ts.Settle(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Settle with a time limit = %v, want its end", err)
	}
	close(release)
	if err := ts.Settle(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, err := st.Load(); err != nil || got.RefreshToken != "rt2" {
		t.Errorf("stored = %+v, %v; want the rotated refresh token", got, err)
	}
}

// TestNoRefreshForACallerThatIsGone: nothing is sent for a context that has
// already ended.
func TestNoRefreshForACallerThatIsGone(t *testing.T) {
	started, _ := rotatingProvider(t)
	ts, _ := expiredSource(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ts.Token(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("Token = %v, want context.Canceled", err)
	}
	if ts.refreshing != nil || len(started) != 0 {
		t.Error("a refresh was sent")
	}
}
