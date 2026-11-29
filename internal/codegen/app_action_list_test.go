package codegen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yireo/go-di-compile/internal/phpextract"
)

func aalClassInfo(fqcn, path string) *phpextract.ClassInfo {
	name, namespace := fqcn, ""
	if idx := strings.LastIndex(fqcn, "\\"); idx >= 0 {
		name, namespace = fqcn[idx+1:], fqcn[:idx]
	}
	return &phpextract.ClassInfo{
		Path:      path,
		Namespace: namespace,
		Name:      name,
		Fqcn:      fqcn,
		Kind:      phpextract.KindClass,
	}
}

func TestCollectsOnlyControllerNamespaces(t *testing.T) {
	classes := map[string]*phpextract.ClassInfo{
		"Magento\\Backend\\Controller\\Adminhtml\\Cache\\Index": aalClassInfo(
			"Magento\\Backend\\Controller\\Adminhtml\\Cache\\Index",
			"/var/www/application/vendor/magento/module-backend/Controller/Adminhtml/Cache/Index.php",
		),
		"Magento\\Backend\\Model\\Config": aalClassInfo(
			"Magento\\Backend\\Model\\Config",
			"/var/www/application/vendor/magento/module-backend/Model/Config.php",
		),
		"Magento\\Framework\\Controller\\Result\\Forward": aalClassInfo(
			"Magento\\Framework\\Controller\\Result\\Forward",
			"/var/www/application/vendor/magento/framework/Controller/Result/Forward.php",
		),
	}

	out := GenerateAppActionListPhp(classes)
	metaAssertContains(t, out, "'magento\\\\backend\\\\controller\\\\adminhtml\\\\cache\\\\index' => 'Magento\\\\Backend\\\\Controller\\\\Adminhtml\\\\Cache\\\\Index'")
	metaAssertNotContains(t, out, "magento\\\\backend\\\\model\\\\config")
	metaAssertNotContains(t, out, "magento\\\\framework\\\\controller\\\\result\\\\forward")
}

func TestAppActionListSerializationFormat(t *testing.T) {
	entries := map[string]string{
		"foo\\controller\\bar\\index": "Foo\\Controller\\Bar\\Index",
	}
	out := SerializeAppActionListPhp(entries)
	if !strings.HasPrefix(out, "<?php return array (\n") {
		t.Fatalf("bad prefix: %q", out)
	}
	if !strings.HasSuffix(out, ");\n") {
		t.Fatalf("bad suffix: %q", out)
	}
}

func writeActionFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("<?php\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestModuleActionsIncludeFixtureModuleBelowTestDirectory(t *testing.T) {
	root := t.TempDir()
	parent := filepath.Join(root, "Yireo_Example")
	fixture := filepath.Join(parent, "Test", "Fixture", "ExampleTestFixture")
	writeActionFile(t, filepath.Join(parent, "Controller", "Index", "Index.php"))
	writeActionFile(t, filepath.Join(fixture, "Controller", "Index", "Index.php"))
	writeActionFile(t, filepath.Join(parent, "Model", "Config.php"))

	out := GenerateModuleAppActionListPhp([]ActionModule{
		{Name: "Yireo_Example", Path: parent},
		{Name: "Yireo_ExampleTestFixture", Path: fixture},
		{Name: "Yireo_WithoutControllers", Path: filepath.Join(root, "missing")},
	})
	metaAssertContains(t, out, "'yireo\\\\example\\\\controller\\\\index\\\\index' => 'Yireo\\\\Example\\\\Controller\\\\Index\\\\Index'")
	metaAssertContains(t, out, "'yireo\\\\exampletestfixture\\\\controller\\\\index\\\\index' => 'Yireo\\\\ExampleTestFixture\\\\Controller\\\\Index\\\\Index'")
	metaAssertNotContains(t, out, "model")
}

func TestModuleActionsAreNamedAfterTheModule(t *testing.T) {
	root := t.TempDir()
	module := filepath.Join(root, "module-foo")
	writeActionFile(t, filepath.Join(module, "Controller", "Adminhtml", "Bar", "Save.php"))

	actions := CollectModuleActions([]ActionModule{{Name: "Vendor_Foo", Path: module}})
	if got := actions["vendor\\foo\\controller\\adminhtml\\bar\\save"]; got != "Vendor\\Foo\\Controller\\Adminhtml\\Bar\\Save" {
		t.Fatalf("unexpected actions: %#v", actions)
	}
}
