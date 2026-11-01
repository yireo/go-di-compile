package compiler

import (
	"os"
	"path/filepath"
	"testing"
)

func incTestWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestIncrementalCacheHashOfNonexistentFileReturnsNone(t *testing.T) {
	if _, ok := incrementalCacheHashOf("/nonexistent/__no_such_file__.php"); ok {
		t.Fatal("expected no hash for missing file")
	}
}

func TestIncrementalCacheHashOfExistingFileIsStable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.php")
	incTestWrite(t, path, "<?php echo 1;")
	h1, ok1 := incrementalCacheHashOf(path)
	h2, ok2 := incrementalCacheHashOf(path)
	if !ok1 || !ok2 || h1 != h2 {
		t.Fatalf("hash not stable: %q %q", h1, h2)
	}
}

func TestIncrementalCacheHashChangesWhenFileContentChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "b.php")
	incTestWrite(t, path, "<?php $a = 1;")
	h1, _ := incrementalCacheHashOf(path)
	incTestWrite(t, path, "<?php $a = 2;")
	h2, _ := incrementalCacheHashOf(path)
	if h1 == h2 {
		t.Fatal("hash did not change")
	}
}

func TestIncrementalCacheRecordUpdatesOnFileChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.php")
	incTestWrite(t, path, "<?php $a = 1;")
	cache := newIncrementalCache()
	cache.record(path)
	hashBefore := cache.Files[path]

	incTestWrite(t, path, "<?php $a = 2;")
	cache.record(path)
	hashAfter := cache.Files[path]

	if hashBefore == "" || hashBefore == hashAfter {
		t.Fatalf("expected hash change: %q -> %q", hashBefore, hashAfter)
	}
}

func TestIncrementalCacheSaveAndLoadRoundTrip(t *testing.T) {
	tmp := t.TempDir()
	filePath := filepath.Join(tmp, "d.php")
	incTestWrite(t, filePath, "<?php // test")

	cache := newIncrementalCache()
	cache.record(filePath)

	cachePath := filepath.Join(tmp, "cache.json")
	cache.save(cachePath)

	loaded := loadIncrementalCache(cachePath)
	got, ok := loaded.Files[filePath]
	if !ok {
		t.Fatal("loaded cache missing key")
	}
	if got != cache.Files[filePath] {
		t.Fatalf("hash mismatch: %q vs %q", got, cache.Files[filePath])
	}
}

func TestIncrementalCacheLoadReturnsEmptyForMissingFile(t *testing.T) {
	cache := loadIncrementalCache("/no/such/cache.json")
	if len(cache.Files) != 0 {
		t.Fatal("expected empty cache")
	}
}
