package compiler

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLaminasUsesCompactReturnTypes(t *testing.T) {
	root := t.TempDir()
	if laminasUsesCompactReturnTypes(root) {
		t.Fatal("missing laminas-code must keep the classic style")
	}
	file := filepath.Join(root, "vendor/laminas/laminas-code/src/Generator/MethodGenerator.php")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(src string) {
		if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(`<?php $output .= ' : ' . $this->returnType->generate();`)
	if laminasUsesCompactReturnTypes(root) {
		t.Fatal("old laminas-code detected as compact")
	}
	write(`<?php $output .= ': ' . $this->returnType->generate();`)
	if !laminasUsesCompactReturnTypes(root) {
		t.Fatal("new laminas-code not detected")
	}
}
