package compiler

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
)

// ---------------------------------------------------------------------------
// Incremental cache (TKT-026)
// ---------------------------------------------------------------------------

// IncrementalCache records content hashes of input files from the last compile.
type IncrementalCache struct {
	// Map of absolute path → sha256 hex hash of that file at last compile
	// (Rust used blake3).
	Files map[string]string `json:"files"`
}

func newIncrementalCache() *IncrementalCache {
	return &IncrementalCache{Files: map[string]string{}}
}

// loadIncrementalCache reads the cache from path; any error yields an empty cache.
func loadIncrementalCache(path string) *IncrementalCache {
	data, err := os.ReadFile(path)
	if err != nil {
		return newIncrementalCache()
	}
	var raw struct {
		Files *map[string]string `json:"files"`
	}
	if err := json.Unmarshal(data, &raw); err != nil || raw.Files == nil || *raw.Files == nil {
		return newIncrementalCache()
	}
	return &IncrementalCache{Files: *raw.Files}
}

func (c *IncrementalCache) save(path string) {
	files := c.Files
	if files == nil {
		files = map[string]string{}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(IncrementalCache{Files: files}); err != nil {
		return
	}
	_ = os.WriteFile(path, bytes.TrimRight(buf.Bytes(), "\n"), 0o644)
}

func incrementalCacheHashOf(path string) (string, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), true
}

func (c *IncrementalCache) record(path string) {
	if hash, ok := incrementalCacheHashOf(path); ok {
		if c.Files == nil {
			c.Files = map[string]string{}
		}
		c.Files[path] = hash
	}
}
