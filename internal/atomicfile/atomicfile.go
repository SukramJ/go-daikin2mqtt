// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

// Package atomicfile replaces small state files so that a crash, a power cut or
// a full disk leaves the old content or the new one, never a part of it.
package atomicfile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// leftoverAge is how old a temporary file is before it counts as left behind by
// a process that was killed.
const leftoverAge = time.Hour

// syncDir brings a rename in dir to the disk. Some file systems cannot do that;
// the rename is made all the same. A variable for the test.
var syncDir = func(dir string) {
	if d, err := os.Open(dir); err == nil { //nolint:gosec // G304: the directory of a configured file
		_ = d.Sync()
		_ = d.Close()
	}
}

// Write replaces path with b, mode 0600, and creates its directory.
func Write(path string, b []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, pattern(path))
	if err != nil {
		return fmt.Errorf("create temporary file: %w", err)
	}
	// Without effect once the rename has taken the file away.
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := fill(tmp, b); err != nil {
		return fmt.Errorf("write temporary file: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("replace: %w", err)
	}
	syncDir(dir)
	return nil
}

// RemoveLeftovers removes the temporary files that killed processes left beside
// path.
func RemoveLeftovers(path string) {
	files, _ := filepath.Glob(filepath.Join(filepath.Dir(path), pattern(path)))
	for _, f := range files {
		if st, err := os.Stat(f); err == nil && st.Mode().IsRegular() && time.Since(st.ModTime()) > leftoverAge {
			_ = os.Remove(f)
		}
	}
}

// pattern is the name of path's temporary files: .token-*.tmp for token.json.
func pattern(path string) string {
	base := filepath.Base(path)
	return "." + strings.TrimSuffix(base, filepath.Ext(base)) + "-*.tmp"
}

// fill writes b to f, brings it to the disk and closes f.
func fill(f *os.File, b []byte) error {
	err := f.Chmod(0o600)
	if err == nil {
		_, err = f.Write(b)
	}
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}
