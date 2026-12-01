package compiler

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

func TestStrictOnlyWarnsAboutDuplicateKeysInDiXml(t *testing.T) {
	php, err := exec.LookPath("php")
	if err != nil {
		t.Skip("php not available")
	}
	root := t.TempDir()
	autoload := `<?php
namespace Magento\Framework\Config;
class Dom
{
    public static function validateDomDocument(\DOMDocument $dom, $schema)
    {
        $errors = ["Element 'type': Duplicate key-sequence ['Foo'] in unique identity-constraint 'uniqueType'.\nLine: 3\n"];
        if ($dom->documentElement->getAttribute('broken') === '1') {
            $errors[] = "Element 'unknown': This element is not expected.\nLine: 4\n";
        }
        return $errors;
    }
}
`
	if err := os.MkdirAll(filepath.Join(root, "vendor"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "vendor/autoload.php"), []byte(autoload), 0o644); err != nil {
		t.Fatal(err)
	}
	writeXml := func(name, content string) string {
		file := filepath.Join(root, name)
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return file
	}
	duplicate := writeXml("di.xml", `<config/>`)
	broken := writeXml("broken-di.xml", `<config broken="1"/>`)
	extensionAttributes := writeXml("extension_attributes.xml", `<config/>`)

	in := strictInputs{
		phpBin:             php,
		magentoRoot:        root,
		globalDiConfig:     dixml.NewDiConfig(),
		fullDiConfig:       dixml.NewDiConfig(),
		diXmlFiles:         []string{duplicate, broken},
		extensionAttrFiles: []string{extensionAttributes},
	}
	issues := runStrictChecks(in)
	subjects := map[string]string{}
	for _, issue := range issues {
		subjects[issue.subject] = issue.message
	}
	if _, ok := subjects[duplicate]; ok {
		t.Errorf("duplicate keys in di.xml must only be a warning, got %v", issues)
	}
	if msg, ok := subjects[broken]; !ok || !strings.Contains(msg, "not expected") || strings.Contains(msg, "Duplicate") {
		t.Errorf("other XSD errors in di.xml must stay issues without the duplicate key, got %v", issues)
	}
	if msg, ok := subjects[extensionAttributes]; !ok || !strings.Contains(msg, "Duplicate key-sequence") {
		t.Errorf("duplicate keys outside di.xml must stay issues, got %v", issues)
	}
}
