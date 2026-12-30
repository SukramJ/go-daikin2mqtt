// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// refreshSkew is how long before the real expiry a token is treated as
// expired, so a refresh happens before requests start failing.
const refreshSkew = 60 * time.Second

// TokenSource hands out a valid access token, refreshing proactively and
// persisting rotated refresh tokens. It is safe for concurrent use.
type TokenSource struct {
	cfg   Config
	store *Store
	hc    *http.Client

	mu      sync.Mutex
	current *Token
	learn   func(*Token)
}

// NewTokenSource builds a TokenSource. hc may be nil (a client with a 60s
// timeout — the refresh runs under ts.mu, so it must never hang forever).
// The initial token is loaded lazily on the first [TokenSource.Token] call
// if not already present.
func NewTokenSource(cfg Config, store *Store, hc *http.Client) *TokenSource {
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second}
	}
	return &TokenSource{cfg: cfg, store: store, hc: hc}
}

// OnToken sets fn, which is told every token set the source takes on — read
// from the store, from a login or refreshed — before the source uses it. Call
// it before the first use of the source; fn must not call the source.
func (ts *TokenSource) OnToken(fn func(*Token)) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ts.learn = fn
}

// take makes t the current token set. The caller holds ts.mu.
func (ts *TokenSource) take(t *Token) {
	if ts.learn != nil && t != nil {
		ts.learn(t)
	}
	ts.current = t
}

// Invalidate forces the next [TokenSource.Token] call to refresh, even if the
// cached token has not expired yet. Callers use this when the cloud rejects a
// token with HTTP 401.
func (ts *TokenSource) Invalidate() {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if ts.current == nil {
		if t, err := ts.store.Load(); err == nil {
			ts.take(t)
		}
	}
	if ts.current != nil {
		// Mark expired so Token() refreshes via the refresh token.
		ts.current.ExpiresAt = time.Now().Add(-time.Hour)
	}
}

// SetToken seeds the in-memory token (e.g. right after the interactive
// authorization flow) and persists it.
func (ts *TokenSource) SetToken(t *Token) error {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ts.take(t)
	return ts.store.Save(t)
}

// Token returns a currently valid access token, refreshing if necessary.
// It returns [ErrReauthRequired] when the refresh token is no longer
// accepted by the provider.
func (ts *TokenSource) Token(ctx context.Context) (string, error) {
	ts.mu.Lock()
	defer ts.mu.Unlock()

	if ts.current == nil {
		t, err := ts.store.Load()
		if err != nil {
			if errors.Is(err, ErrNoToken) {
				return "", errors.Join(ErrReauthRequired, err)
			}
			return "", err
		}
		ts.take(t)
	}

	now := time.Now().Add(refreshSkew)
	if ts.current.Valid(now) {
		return ts.current.AccessToken, nil
	}

	if ts.current.RefreshToken == "" {
		return "", fmt.Errorf("%w: no refresh token", ErrReauthRequired)
	}

	refreshed, err := ts.cfg.Refresh(ctx, ts.hc, ts.current.RefreshToken)
	if err != nil {
		return "", err // already wraps ErrReauthRequired on invalid_grant
	}
	ts.take(refreshed)
	if err := ts.store.Save(refreshed); err != nil {
		// A persistence failure is non-fatal for this request — the token
		// works in memory — but the caller should know.
		return refreshed.AccessToken, fmt.Errorf("auth: token refreshed but not persisted: %w", err)
	}
	return refreshed.AccessToken, nil
}
