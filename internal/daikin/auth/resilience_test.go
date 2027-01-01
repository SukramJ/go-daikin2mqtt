// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package auth

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

// TestATokenThatCouldNotBeSavedIsSavedLater: the disk is full when a refresh
// brings a new refresh token. The bridge goes on with it, and stores it once
// there is room.
func TestATokenThatCouldNotBeSavedIsSavedLater(t *testing.T) {
	_, release := rotatingProvider(t)
	close(release)
	dir := filepath.Join(t.TempDir(), "data")
	if err := os.WriteFile(dir, nil, 0o600); err != nil { // in the way of the directory
		t.Fatal(err)
	}
	st := NewStore(filepath.Join(dir, "token.json"))
	ts := NewTokenSource(testConfig(), st, nil)
	_ = ts.SetToken(&Token{AccessToken: "stale", RefreshToken: "rt1", ExpiresAt: time.Now().Add(-time.Hour)})

	if at, err := ts.Token(context.Background()); err != nil || at != "fresh" {
		t.Fatalf("Token with a full disk = %q, %v; want the new one", at, err)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := ts.Settle(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, err := st.Load(); err != nil || got.RefreshToken != "rt2" {
		t.Errorf("stored = %+v, %v; want the rotated refresh token", got, err)
	}
}

// TestALoginByTheUtilIsPickedUp: daikin2mqtt-util writes the same file while the
// bridge runs. The bridge takes the new login over without a restart.
func TestALoginByTheUtilIsPickedUp(t *testing.T) {
	_, release := rotatingProvider(t)
	close(release)
	st := NewStore(filepath.Join(t.TempDir(), "token.json"))
	ts := NewTokenSource(testConfig(), st, nil)
	if err := ts.SetToken(&Token{AccessToken: "old", RefreshToken: "dead", ExpiresAt: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.Token(context.Background()); err == nil {
		t.Fatal("the dead login still works")
	}
	if err := NewStore(st.Path()).Save(&Token{AccessToken: "util", RefreshToken: "rt-util", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if at, err := ts.Token(context.Background()); err != nil || at != "util" {
		t.Errorf("Token = %q, %v; want the util's login", at, err)
	}
}

// TestARefreshDoesNotOverwriteANewerLogin: the util logs in while the bridge
// still has a token that works.
func TestARefreshDoesNotOverwriteANewerLogin(t *testing.T) {
	_, release := rotatingProvider(t)
	close(release)
	ts, st := expiredSource(t)
	if err := NewStore(st.Path()).Save(&Token{AccessToken: "util", RefreshToken: "rt-util", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.Token(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, err := st.Load(); err != nil || got.RefreshToken != "rt-util" {
		t.Errorf("stored = %+v, %v; want the util's login", got, err)
	}
}

// TestSavingIsTriedAgainAtMostOnceAMinute keeps a full disk from being written
// to with every request.
func TestSavingIsTriedAgainAtMostOnceAMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "data")
		if err := os.WriteFile(dir, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		st := NewStore(filepath.Join(dir, "token.json"))
		ts := NewTokenSource(testConfig(), st, nil)
		if ts.SetToken(&Token{AccessToken: "a", RefreshToken: "r", ExpiresAt: time.Now().Add(time.Hour)}) == nil {
			t.Fatal("saved into a file")
		}
		if err := os.Remove(dir); err != nil {
			t.Fatal(err)
		}
		if _, err := ts.Token(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, err := st.Load(); err == nil {
			t.Error("saved again at once")
		}
		time.Sleep(time.Minute)
		if _, err := ts.Token(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got, err := st.Load(); err != nil || got.RefreshToken != "r" {
			t.Errorf("stored = %+v, %v after a minute", got, err)
		}
	})
}
