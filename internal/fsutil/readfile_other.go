//go:build !(linux || darwin)

// Package fsutil holds small filesystem helpers tuned for reading tens of
// thousands of small files.
package fsutil

import "os"

// ReadFile reads a whole file.
func ReadFile(path string) ([]byte, error) { return os.ReadFile(path) }
