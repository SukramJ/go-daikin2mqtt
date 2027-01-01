// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

// Package devstore keeps the devices the last polls of the cloud named. After a
// restart it tells which device is gone from the account, and it lets the local
// mode work before the cloud answers.
package devstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/SukramJ/go-daikin2mqtt/internal/atomicfile"
)

// FileName is the store's file in the data directory.
const FileName = "devices.json"

// version is the file's format. A file of another version is not read and is
// written anew by the next poll: the cloud knows everything that is in it.
const version = 1

// Device is what is kept of a device.
type Device struct {
	// Climate is the embedded id of the management point that stands for the
	// device.
	Climate string `json:"climate,omitempty"`
	// Outdoor is the serial number of the outdoor unit.
	Outdoor string `json:"outdoor,omitempty"`
}

type file struct {
	Version int               `json:"version"`
	Devices map[string]Device `json:"devices"`
}

// Store is the file.
type Store struct{ path string }

// New returns a store in path, and removes what killed saves left beside it.
func New(path string) *Store {
	atomicfile.RemoveLeftovers(path)
	return &Store{path: path}
}

// Load reads the devices by their id. None there is no error.
func (s *Store) Load() (map[string]Device, error) {
	b, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]Device{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("devstore: read: %w", err)
	}
	var f file
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("devstore: decode %s: %w", s.path, err)
	}
	if f.Version != version {
		return nil, fmt.Errorf("devstore: %s has version %d, want %d", s.path, f.Version, version)
	}
	return f.Devices, nil
}

// Save replaces the devices.
func (s *Store) Save(devices map[string]Device) error {
	b, err := json.MarshalIndent(file{Version: version, Devices: devices}, "", "  ")
	if err != nil {
		return fmt.Errorf("devstore: encode: %w", err)
	}
	if err := atomicfile.Write(s.path, append(b, '\n')); err != nil {
		return fmt.Errorf("devstore: %w", err)
	}
	return nil
}
