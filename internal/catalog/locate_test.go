// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package catalog

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestLocateFindsTheCatalogOfTheInstallation: the installed program is called
// through a link and from any directory, and a service starts in the root
// directory.
func TestLocateFindsTheCatalogOfTheInstallation(t *testing.T) {
	prefix, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(prefix, "daikin2mqtt")
	beside := filepath.Join(prefix, FileName)
	touch(t, exe)
	work := t.TempDir()
	t.Chdir(work)

	if got := locate(exe); got != FileName {
		t.Errorf("no catalog anywhere: %q, want %q", got, FileName)
	}
	touch(t, beside)
	if got := locate(exe); got != beside {
		t.Errorf("beside the program: %q, want %q", got, beside)
	}
	if runtime.GOOS != "windows" { // creating a link needs a privilege there
		link := filepath.Join(t.TempDir(), "daikin2mqtt")
		if err := os.Symlink(exe, link); err != nil {
			t.Fatal(err)
		}
		if got := locate(link); got != beside {
			t.Errorf("called through a link: %q, want %q", got, beside)
		}
	}
	touch(t, filepath.Join(work, FileName))
	if got := locate(exe); got != FileName {
		t.Errorf("a catalog in the working directory: %q, want %q", got, FileName)
	}
}

func touch(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}
