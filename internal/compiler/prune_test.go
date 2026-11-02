package compiler

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPruneGeneratedCodeKeepsOnlyThisRunsFiles(t *testing.T) {
	codeRoot := t.TempDir()
	write := func(rel string) string {
		p := filepath.Join(codeRoot, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("<?php\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	keep := write("Foo/Bar/BazFactory.php")
	write("Stale/Module/Model/ThingFactory.php")
	other := write("Foo/readme.txt")

	generated := &generatedFiles{}
	generated.add(keep, "<?php\n")
	if n := pruneGeneratedCode(codeRoot, generated); n != 1 {
		t.Fatalf("pruned %d files, want 1", n)
	}
	for _, p := range []string{keep, other} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s removed: %v", p, err)
		}
	}
	if _, err := os.Stat(filepath.Join(codeRoot, "Stale")); !os.IsNotExist(err) {
		t.Fatalf("empty stale directories were not removed: %v", err)
	}
}

func TestRunFingerprintRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if _, ok := loadRunFingerprint(dir); ok {
		t.Fatal("unexpected fingerprint")
	}
	saveRunFingerprint(dir, runFingerprint{inputs: "a", outputs: "b"})
	fp, ok := loadRunFingerprint(dir)
	if !ok || fp.inputs != "a" || fp.outputs != "b" {
		t.Fatalf("fp = %+v ok=%v", fp, ok)
	}
	removeRunFingerprint(dir)
	if _, ok := loadRunFingerprint(dir); ok {
		t.Fatal("fingerprint not removed")
	}
}
