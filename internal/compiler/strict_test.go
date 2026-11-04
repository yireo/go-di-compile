package compiler

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yireo/go-di-compile/internal/dixml"
)

func TestMagentoChecksPreferences(t *testing.T) {
	setup := t.TempDir()
	if magentoChecksPreferences(setup) {
		t.Fatal("missing Reader.php must not enable the preference check")
	}
	file := filepath.Join(setup, "src/Magento/Setup/Module/Di/Compiler/Config/Reader.php")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(src string) {
		if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(`<?php $config['preferences'][$instanceName] = $preference;`)
	if magentoChecksPreferences(setup) {
		t.Fatal("2.4.7-style Reader detected as checking preferences")
	}
	write(`<?php throw new \UnexpectedValueException('Preference declared for "%instanceName" as "%preference", but the latter does not exist.');`)
	if !magentoChecksPreferences(setup) {
		t.Fatal("2.4.8-style Reader not detected")
	}
}

func TestStrictSkipsPreferencesWhenMagentoDoesNot(t *testing.T) {
	global := dixml.NewDiConfig()
	global.Preferences[`Vendor\Module\Model\Foo`] = `Vendor\Module\Model\Missing`
	in := strictInputs{
		phpBin:         filepath.Join(t.TempDir(), "no-php"),
		magentoRoot:    t.TempDir(),
		classMap:       nil,
		globalDiConfig: global,
		fullDiConfig:   dixml.NewDiConfig(),
		definitions:    map[string]struct{}{`Vendor\Module\Model\Foo`: {}},
	}
	if issues := runStrictChecks(in); len(issues) != 0 {
		t.Fatalf("expected no issues without the preference check, got %v", issues)
	}
	in.checkPreferences = true
	if issues := runStrictChecks(in); len(issues) != 1 || issues[0].subject != `Vendor\Module\Model\Foo` {
		t.Fatalf("expected one preference issue, got %v", issues)
	}
}
