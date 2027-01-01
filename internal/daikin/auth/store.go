// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package auth

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/SukramJ/go-daikin2mqtt/internal/atomicfile"
)

// ErrNoToken is returned by [Store.Load] when no token store exists yet.
var ErrNoToken = errors.New("auth: no token store")

// Store persists a single [Token] as JSON at a fixed path. The file is
// written atomically with 0600 permissions so the refresh token is never
// world-readable.
type Store struct {
	path string
}

// NewStore returns a Store backed by path, and removes what killed saves left
// beside it: a token is in there.
func NewStore(path string) *Store {
	atomicfile.RemoveLeftovers(path)
	atomicfile.RemoveLeftovers(filepath.Join(filepath.Dir(path), "token.json")) // the name up to 0.24
	return &Store{path: path}
}

// Path returns the backing file path.
func (s *Store) Path() string { return s.path }

// Load reads the persisted token. Returns [ErrNoToken] (wrapped) when the
// file does not exist.
func (s *Store) Load() (*Token, error) {
	b, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w at %s", ErrNoToken, s.path)
		}
		return nil, fmt.Errorf("auth: read token store: %w", err)
	}
	var t Token
	if err := json.Unmarshal(b, &t); err != nil {
		return nil, fmt.Errorf("auth: decode token store %s: %w", s.path, err)
	}
	return &t, nil
}

// Save writes the token atomically (temp file + rename) with 0600 perms,
// creating the parent directory if needed.
func (s *Store) Save(t *Token) error {
	if t == nil {
		return errors.New("auth: refusing to save nil token")
	}
	b, err := json.MarshalIndent(t, "", "  ") //nolint:gosec // token store is intentionally persisted (0600)
	if err != nil {
		return fmt.Errorf("auth: encode token: %w", err)
	}
	if err := atomicfile.Write(s.path, b); err != nil {
		return fmt.Errorf("auth: token store: %w", err)
	}
	return nil
}
