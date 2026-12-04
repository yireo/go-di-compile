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

// strictMergeStubAutoload stubs the Magento classes strict.php uses for XML
// checks. Its merger models what matters for strict mode: an argument used
// as `untyped` in one di.xml is valid once any file of the same merge
// declares it as `typed`, like an <argument> without xsi:type that extends an
// argument declared with xsi:type="array" in another module.
const strictMergeStubAutoload = `<?php
namespace Magento\Framework\Config {
interface ValidationStateInterface
{
    public function isValidationRequired();
}
class Dom
{
    private array $docs = [];
    public function __construct($xml, ValidationStateInterface $state, array $idAttributes = [], $typeAttributeName = null, $schemaFile = null)
    {
        if (!$state->isValidationRequired() || $idAttributes === [] || $typeAttributeName !== 'xsi:type' || $schemaFile !== null) {
            throw new \LogicException('strict.php must merge like Magento\Framework\ObjectManager\Config\Reader\Dom');
        }
        $this->merge($xml);
    }
    public function merge($xml)
    {
        $dom = new \DOMDocument();
        if (!@$dom->loadXML($xml)) {
            throw new \RuntimeException('malformed');
        }
        $this->docs[] = $dom;
    }
    public function validate($schema, &$errors = [])
    {
        $typed = [];
        foreach ($this->docs as $dom) {
            foreach (array_filter(explode(' ', $dom->documentElement->getAttribute('typed'))) as $name) {
                $typed[$name] = true;
            }
        }
        $errors = [];
        foreach ($this->docs as $dom) {
            foreach (array_filter(explode(' ', $dom->documentElement->getAttribute('untyped'))) as $name) {
                if (!isset($typed[$name])) {
                    $errors[] = "Element 'argument': The type definition is abstract.\nLine: 2\n";
                }
            }
            if ($dom->documentElement->getAttribute('broken') === '1') {
                $errors[] = "Element 'unknown': This element is not expected.\nLine: 4\n";
            }
        }
        return $errors === [];
    }
    public static function validateDomDocument(\DOMDocument $dom, $schema)
    {
        $errors = ["Element 'type': Duplicate key-sequence ['Foo'] in unique identity-constraint 'uniqueType'.\nLine: 3\n"];
        if ($dom->documentElement->getAttribute('untyped') !== '') {
            $errors[] = "Element 'argument': The type definition is abstract.\nLine: 2\n";
        }
        if ($dom->documentElement->getAttribute('broken') === '1') {
            $errors[] = "Element 'unknown': This element is not expected.\nLine: 4\n";
        }
        return $errors;
    }
}
}
namespace Magento\Framework\ObjectManager\Config\Reader {
class Dom
{
    const TYPE_ATTRIBUTE = 'xsi:type';
    protected $_idAttributes = ['/config/(type|virtualType)/arguments/argument' => 'name'];
}
}
`

func strictStubRoot(t *testing.T) (string, string) {
	t.Helper()
	php, err := exec.LookPath("php")
	if err != nil {
		t.Skip("php not available")
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "vendor"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "vendor/autoload.php"), []byte(strictMergeStubAutoload), 0o644); err != nil {
		t.Fatal(err)
	}
	return php, root
}

func writeStrictXml(t *testing.T, root, name, content string) string {
	t.Helper()
	file := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return file
}

func strictIssueMessages(t *testing.T, php, root string, diXmlFiles, extensionAttrFiles []string) map[string]string {
	t.Helper()
	issues := runStrictChecks(strictInputs{
		phpBin:             php,
		magentoRoot:        root,
		globalDiConfig:     dixml.NewDiConfig(),
		fullDiConfig:       dixml.NewDiConfig(),
		diXmlFiles:         diXmlFiles,
		extensionAttrFiles: extensionAttrFiles,
	})
	subjects := map[string]string{}
	for _, issue := range issues {
		subjects[issue.subject] = issue.message
	}
	return subjects
}

func TestStrictOnlyWarnsAboutDuplicateKeysInDiXml(t *testing.T) {
	php, root := strictStubRoot(t)
	duplicate := writeStrictXml(t, root, "app/code/Foo/Bar/etc/di.xml", `<config/>`)
	broken := writeStrictXml(t, root, "app/code/Foo/Baz/etc/di.xml", `<config broken="1"/>`)
	extensionAttributes := writeStrictXml(t, root, "extension_attributes.xml", `<config/>`)

	subjects := strictIssueMessages(t, php, root, []string{duplicate, broken}, []string{extensionAttributes})
	if _, ok := subjects[duplicate]; ok {
		t.Errorf("duplicate keys in di.xml must only be a warning, got %v", subjects)
	}
	if msg, ok := subjects[broken]; !ok || !strings.Contains(msg, "not expected") || strings.Contains(msg, "Duplicate") {
		t.Errorf("XSD errors that survive the merge must be issues of the file that caused them, got %v", subjects)
	}
	if msg, ok := subjects[extensionAttributes]; !ok || !strings.Contains(msg, "Duplicate key-sequence") {
		t.Errorf("duplicate keys outside di.xml must stay issues, got %v", subjects)
	}
}

func TestStrictValidatesDiXmlAfterMergingLikeMagento(t *testing.T) {
	php, root := strictStubRoot(t)
	declared := writeStrictXml(t, root, "vendor/acme/store-graphql/etc/graphql/di.xml", `<config typed="extendedConfigData"/>`)
	extending := writeStrictXml(t, root, "vendor/acme/payment/etc/graphql/di.xml", `<config untyped="extendedConfigData"/>`)

	subjects := strictIssueMessages(t, php, root, []string{extending, declared}, nil)
	if len(subjects) != 0 {
		t.Errorf("an argument without xsi:type that another di.xml of the area declares must be accepted, got %v", subjects)
	}
}

func TestStrictReportsTheDiXmlThatBreaksTheMergedArea(t *testing.T) {
	php, root := strictStubRoot(t)
	valid := writeStrictXml(t, root, "app/code/Foo/Bar/etc/frontend/di.xml", `<config typed="known"/>`)
	culprit := writeStrictXml(t, root, "app/code/Foo/Baz/etc/frontend/di.xml", `<config untyped="unknown"/>`)

	subjects := strictIssueMessages(t, php, root, []string{valid, culprit}, nil)
	msg, ok := subjects[culprit]
	if !ok || !strings.Contains(msg, "abstract") || !strings.Contains(msg, "frontend") {
		t.Errorf("an invalid merged area must be reported for the file that broke it, got %v", subjects)
	}
	if _, ok := subjects[valid]; ok {
		t.Errorf("valid di.xml files must not be reported, got %v", subjects)
	}
}

func TestStrictDoesNotMergeDiXmlAcrossScopes(t *testing.T) {
	php, root := strictStubRoot(t)
	global := writeStrictXml(t, root, "app/code/Foo/Bar/etc/di.xml", `<config typed="args"/>`)
	area := writeStrictXml(t, root, "app/code/Foo/Baz/etc/graphql/di.xml", `<config untyped="args"/>`)

	subjects := strictIssueMessages(t, php, root, []string{global, area}, nil)
	if msg, ok := subjects[area]; !ok || !strings.Contains(msg, "abstract") {
		t.Errorf("Magento validates each area's di.xml files without the global ones, got %v", subjects)
	}
}

func TestStrictStillRejectsMalformedDiXml(t *testing.T) {
	php, root := strictStubRoot(t)
	valid := writeStrictXml(t, root, "app/code/Foo/Bar/etc/di.xml", `<config/>`)
	malformed := writeStrictXml(t, root, "app/code/Foo/Baz/etc/di.xml", `<config>`)

	subjects := strictIssueMessages(t, php, root, []string{valid, malformed}, nil)
	if msg, ok := subjects[malformed]; !ok || !strings.Contains(msg, "Malformed XML") {
		t.Errorf("malformed di.xml must stay an issue, got %v", subjects)
	}
	if _, ok := subjects[valid]; ok {
		t.Errorf("a malformed file must not break the merged validation of the others, got %v", subjects)
	}
}
