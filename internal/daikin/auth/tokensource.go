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

// refreshTimeout bounds a refresh, which no caller's context ends. It is the
// time the daemon's HTTP client allows a request.
const refreshTimeout = 60 * time.Second

// TokenSource hands out a valid access token, refreshing proactively and
// persisting rotated refresh tokens. It is safe for concurrent use.
type TokenSource struct {
	cfg   Config
	store *Store
	hc    *http.Client

	mu      sync.Mutex
	current *Token
	learn   func(*Token)
	// refreshing is the refresh under way, nil when there is none.
	refreshing *refreshCall
}

// refreshCall is one refresh; token and err are set before done is closed.
type refreshCall struct {
	done  chan struct{}
	token string
	err   error
}

// NewTokenSource builds a TokenSource. hc may be nil (a client with a 60s
// timeout).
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
//
// The answer to a refresh may carry a new refresh token, so a refresh that was
// sent is finished and stored whether or not its caller is still there: ctx
// ends the wait only. Callers that arrive meanwhile wait for the same refresh.
func (ts *TokenSource) Token(ctx context.Context) (string, error) {
	call, token, err := ts.cachedOrRefresh(ctx)
	if call == nil {
		return token, err
	}
	select {
	case <-call.done:
		return call.token, call.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// cachedOrRefresh returns the cached token, or the refresh to wait for, which
// it starts when none is under way.
func (ts *TokenSource) cachedOrRefresh(ctx context.Context) (call *refreshCall, token string, err error) {
	ts.mu.Lock()
	defer ts.mu.Unlock()

	if ts.current == nil {
		t, err := ts.store.Load()
		if err != nil {
			if errors.Is(err, ErrNoToken) {
				return nil, "", errors.Join(ErrReauthRequired, err)
			}
			return nil, "", err
		}
		ts.take(t)
	}
	if ts.current.Valid(time.Now().Add(refreshSkew)) {
		return nil, ts.current.AccessToken, nil
	}
	if ts.current.RefreshToken == "" {
		return nil, "", fmt.Errorf("%w: no refresh token", ErrReauthRequired)
	}
	if ts.refreshing == nil {
		if err := ctx.Err(); err != nil {
			return nil, "", err // nothing sent yet, and nobody to send it for
		}
		ts.refreshing = &refreshCall{done: make(chan struct{})}
		go ts.refresh(context.WithoutCancel(ctx), ts.current, ts.refreshing)
	}
	return ts.refreshing, "", nil
}

// refresh trades from's refresh token for a new token set and stores it,
// unless a login has replaced from in the meantime: then the login's stays.
func (ts *TokenSource) refresh(ctx context.Context, from *Token, call *refreshCall) {
	ctx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()
	refreshed, err := ts.cfg.Refresh(ctx, ts.hc, from.RefreshToken)

	ts.mu.Lock()
	defer ts.mu.Unlock()
	defer close(call.done)
	ts.refreshing = nil
	switch {
	case ts.current != from:
		call.token = ts.current.AccessToken
	case err != nil:
		call.err = err // already wraps ErrReauthRequired on invalid_grant
	default:
		ts.take(refreshed)
		call.token = refreshed.AccessToken
		if err := ts.store.Save(refreshed); err != nil {
			// A persistence failure is non-fatal for this request — the token
			// works in memory — but the caller should know.
			call.err = fmt.Errorf("auth: token refreshed but not persisted: %w", err)
		}
	}
}

// Settle waits until no refresh is under way or ctx ends. Call it before the
// process exits, so that a refresh that was sent is stored.
func (ts *TokenSource) Settle(ctx context.Context) error {
	ts.mu.Lock()
	call := ts.refreshing
	ts.mu.Unlock()
	if call == nil {
		return nil
	}
	select {
	case <-call.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
