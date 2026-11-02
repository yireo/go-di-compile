package main

import (
	"os"
	"path/filepath"
	"testing"
)

func writeLimitFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "memory.max")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCgroupMemoryLimit(t *testing.T) {
	tests := map[string]struct {
		content string
		want    int64
		ok      bool
	}{
		"v2 limit":     {content: "1073741824\n", want: 1073741824, ok: true},
		"v2 unlimited": {content: "max\n"},
		"v1 unlimited": {content: "9223372036854771712\n"},
		"garbage":      {content: "nope\n"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, ok := cgroupMemoryLimit([]string{writeLimitFile(t, tt.content)})
			if got != tt.want || ok != tt.ok {
				t.Fatalf("got (%d, %v), want (%d, %v)", got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestCgroupMemoryLimitFallsBackToNextFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	got, ok := cgroupMemoryLimit([]string{missing, writeLimitFile(t, "536870912")})
	if !ok || got != 536870912 {
		t.Fatalf("got (%d, %v)", got, ok)
	}
}

func TestCgroupMemoryLimitWithoutFiles(t *testing.T) {
	if _, ok := cgroupMemoryLimit([]string{filepath.Join(t.TempDir(), "missing")}); ok {
		t.Fatal("expected no limit")
	}
}

func TestSoftMemoryLimit(t *testing.T) {
	if got := softMemoryLimit(1000); got != 900 {
		t.Fatalf("got %d", got)
	}
}
