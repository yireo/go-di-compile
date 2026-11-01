// Content-addressed file writer — TKT-022

package codegen

import (
	"os"
	"path/filepath"
)

// WriteIfChanged writes content to path only if it differs from the existing file.
// Returns true if the file was written (content changed or new).
func WriteIfChanged(path, content string) (bool, error) {
	// The Rust version hashes both sides first as a fast reject and then
	// confirms with string equality; a direct comparison is equivalent.
	if existing, err := os.ReadFile(path); err == nil {
		if string(existing) == content {
			return false, nil
		}
	}

	if parent := filepath.Dir(path); parent != "" {
		if err := os.MkdirAll(parent, 0o777); err != nil {
			return false, err
		}
	}
	if err := os.WriteFile(path, []byte(content), 0o666); err != nil {
		return false, err
	}
	return true, nil
}
