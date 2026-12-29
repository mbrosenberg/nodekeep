// Package faketool replaces programs of the host in tests.
package faketool

import (
	"os"
	"path/filepath"
	"testing"
)

// Install puts a shell script at the front of the PATH. Tests that use it cannot
// run in parallel.
func Install(t *testing.T, name, script string) {
	t.Helper()
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, name), []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", directory+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// Hide makes sure that no program is found.
func Hide(t *testing.T) {
	t.Helper()
	t.Setenv("PATH", t.TempDir())
}
