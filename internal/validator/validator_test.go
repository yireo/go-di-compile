package validator

import (
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCleanWhenIdentical(t *testing.T) {
	phpDir, rustDir := t.TempDir(), t.TempDir()
	write(t, filepath.Join(phpDir, "file.php"), "<?php echo 1;")
	write(t, filepath.Join(rustDir, "file.php"), "<?php echo 1;")
	result := Validate(phpDir, rustDir)
	if !result.IsClean() {
		t.Fatalf("not clean: %s", result.Summary())
	}
	if result.Summary() != "✓ Clean: Rust output matches PHP ground truth." {
		t.Fatalf("summary = %q", result.Summary())
	}
}

func TestMissingFromRust(t *testing.T) {
	phpDir, rustDir := t.TempDir(), t.TempDir()
	write(t, filepath.Join(phpDir, "extra.php"), "<?php")
	result := Validate(phpDir, rustDir)
	if len(result.FilesOnlyInPhp) != 1 {
		t.Fatalf("FilesOnlyInPhp = %v", result.FilesOnlyInPhp)
	}
	if result.Summary() != "  Missing from Rust: 1 files" {
		t.Fatalf("summary = %q", result.Summary())
	}
}

func TestContentDiff(t *testing.T) {
	phpDir, rustDir := t.TempDir(), t.TempDir()
	write(t, filepath.Join(phpDir, "f.php"), "<?php return 1;")
	write(t, filepath.Join(rustDir, "f.php"), "<?php return 2;")
	result := Validate(phpDir, rustDir)
	if len(result.FilesWithDiff) != 1 {
		t.Fatalf("FilesWithDiff = %v", result.FilesWithDiff)
	}
	d := result.FilesWithDiff[0]
	if d.UnifiedDiff != "-<?php return 1;\n+<?php return 2;" {
		t.Fatalf("diff = %q", d.UnifiedDiff)
	}
	if d.PhpSha256 == d.RustSha256 || len(d.PhpSha256) != 16 {
		t.Fatalf("hashes = %s %s", d.PhpSha256, d.RustSha256)
	}
}

func TestMetadataSyntaxErrorDetected(t *testing.T) {
	if !isPhpCliAvailable() {
		t.Skip("php CLI not available")
	}
	phpDir, rustDir := t.TempDir(), t.TempDir()
	write(t, filepath.Join(rustDir, "metadata", "bad.php"), "<?php return [")

	result := Validate(phpDir, rustDir)
	if len(result.MetadataSyntaxErrors) != 1 {
		t.Fatalf("MetadataSyntaxErrors = %v", result.MetadataSyntaxErrors)
	}
	if result.MetadataSyntaxErrors[0] != filepath.Join("metadata", "bad.php") {
		t.Fatalf("got %q", result.MetadataSyntaxErrors[0])
	}
}

func TestSha256HexFnv(t *testing.T) {
	// FNV-1a 64 of empty input is the offset basis.
	if got := sha256Hex(nil); got != "cbf29ce484222325" {
		t.Fatalf("got %s", got)
	}
}
