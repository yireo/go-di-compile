package codegen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readFileString(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func mustWriteIfChanged(t *testing.T, path, content string) bool {
	t.Helper()
	r, err := WriteIfChanged(path, content)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestWriterNewFileIsWrittenAndReturnsTrue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new.php")
	if !mustWriteIfChanged(t, path, "<?php echo 1;") {
		t.Error("should return true for new file")
	}
	if got := readFileString(t, path); got != "<?php echo 1;" {
		t.Errorf("got %q", got)
	}
}

func TestWriterUnchangedFileIsNotRewrittenAndReturnsFalse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "same.php")
	if err := os.WriteFile(path, []byte("<?php echo 1;"), 0o644); err != nil {
		t.Fatal(err)
	}
	st1, _ := os.Stat(path)
	if mustWriteIfChanged(t, path, "<?php echo 1;") {
		t.Error("should return false for identical content")
	}
	st2, _ := os.Stat(path)
	if !st1.ModTime().Equal(st2.ModTime()) {
		t.Error("file should not be touched")
	}
}

func TestWriterChangedFileIsRewrittenAndReturnsTrue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "changed.php")
	if err := os.WriteFile(path, []byte("<?php echo 1;"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !mustWriteIfChanged(t, path, "<?php echo 2;") {
		t.Error("should return true for changed content")
	}
	if got := readFileString(t, path); got != "<?php echo 2;" {
		t.Errorf("got %q", got)
	}
}

func TestWriterCreatesParentDirectories(t *testing.T) {
	path := filepath.Join(t.TempDir(), "deep/nested/dir/file.php")
	if !mustWriteIfChanged(t, path, "<?php") {
		t.Error("expected write")
	}
	if _, err := os.Stat(path); err != nil {
		t.Error("file should exist")
	}
}

func TestWriterEmptyStringContentWorks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.php")
	if !mustWriteIfChanged(t, path, "") {
		t.Error("first write should return true")
	}
	if mustWriteIfChanged(t, path, "") {
		t.Error("second write should return false")
	}
}

func TestWriterHashFirstDoesNotSkipWriteForDifferentContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "collision_guard.php")
	if err := os.WriteFile(path, []byte("<?php $a = 1;"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !mustWriteIfChanged(t, path, "<?php $b = 2;") {
		t.Error("different content must always be written")
	}
	if got := readFileString(t, path); got != "<?php $b = 2;" {
		t.Errorf("got %q", got)
	}
}

func TestWriterLargeFileUnchangedReturnsFalse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "large.php")
	content := "<?php\n" + strings.Repeat("// line\n", 10_000)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if mustWriteIfChanged(t, path, content) {
		t.Error("large unchanged file should not be rewritten")
	}
}
