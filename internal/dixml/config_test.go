package dixml

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGetPreferenceSimple(t *testing.T) {
	config := NewDiConfig()
	config.Preferences["Iface"] = "Impl"
	if got := config.GetPreference("Iface"); got != "Impl" {
		t.Fatalf("got %q", got)
	}
}

func TestGetPreferenceChain(t *testing.T) {
	config := NewDiConfig()
	config.Preferences["A"] = "B"
	config.Preferences["B"] = "C"
	if got := config.GetPreference("A"); got != "C" {
		t.Fatalf("got %q", got)
	}
}

func TestGetPreferenceNoCyclePanic(t *testing.T) {
	config := NewDiConfig()
	config.Preferences["A"] = "B"
	config.Preferences["B"] = "A" // cycle
	// Should not panic or loop forever
	_ = config.GetPreference("A")
}

func TestGetPreferenceNotFound(t *testing.T) {
	config := NewDiConfig()
	if got := config.GetPreference("SomeClass"); got != "SomeClass" {
		t.Fatalf("got %q", got)
	}
}

func TestGetPreferenceCaseInsensitiveAndNormalized(t *testing.T) {
	config := NewDiConfig()
	config.Preferences["Foo\\Iface"] = "\\Foo\\Impl"
	config.RefreshLookupIndexes()
	if got := config.GetPreference(" \\foo\\iface"); got != "Foo\\Impl" {
		t.Fatalf("got %q", got)
	}
}

func TestGetInstanceTypeVirtual(t *testing.T) {
	config := NewDiConfig()
	config.VirtualTypes["MyVirtual"] = VirtualType{Name: "MyVirtual", TypeName: "ConcreteClass"}
	if got := config.GetInstanceType("MyVirtual"); got != "ConcreteClass" {
		t.Fatalf("got %q", got)
	}
}

func TestIsSharedDefault(t *testing.T) {
	config := NewDiConfig()
	if !config.IsShared("AnyClass") { // default true
		t.Fatal("expected shared by default")
	}
}

func TestGetActivePluginsSorted(t *testing.T) {
	config := NewDiConfig()
	config.Plugins["Foo"] = []Plugin{
		{Name: "c", TypeName: "TC", SortOrder: 30},
		{Name: "b", TypeName: "TB", SortOrder: 10},
		{Name: "a", TypeName: "TA", SortOrder: 10, Disabled: true},
	}
	active := config.GetActivePlugins("Foo")
	if len(active) != 2 { // 'a' is disabled
		t.Fatalf("len = %d", len(active))
	}
	if active[0].Name != "b" || active[1].Name != "c" {
		t.Fatalf("order = %s, %s", active[0].Name, active[1].Name)
	}
}

func TestGetArgumentsAndClassExists(t *testing.T) {
	config := NewDiConfig()
	config.TypeConfigs["Foo\\Bar"] = &TypeConfig{Arguments: []Argument{{Kind: ArgString, Name: "x", Value: "y"}}}
	config.RefreshLookupIndexes()
	args := config.GetArguments("\\foo\\bar")
	if len(args) != 1 || args[0].Value != "y" {
		t.Fatalf("args = %+v", args)
	}
	if len(config.GetArguments("Nope")) != 0 {
		t.Fatal("expected no args")
	}
	if !config.ClassExistsInConfig("\\Foo\\Bar") || config.ClassExistsInConfig("Nope") {
		t.Fatal("ClassExistsInConfig mismatch")
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

const emptyDi = `<?xml version="1.0"?><config xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"></config>`

func TestFindDiXmlFilesIncludesNestedRegistrationModules(t *testing.T) {
	root := t.TempDir()
	moduleRoot := filepath.Join(root, "vendor/acme/pkg/src/magento-cms")
	writeFile(t, filepath.Join(moduleRoot, "registration.php"), "<?php")
	writeFile(t, filepath.Join(moduleRoot, "etc/di.xml"), emptyDi)
	writeFile(t, filepath.Join(moduleRoot, "etc/frontend/di.xml"), emptyDi)

	emptyOrder := map[string]int{}
	global := FindDiXmlFiles(root, emptyOrder)
	if !contains(global, filepath.Join(moduleRoot, "etc/di.xml")) {
		t.Fatalf("global = %v", global)
	}

	frontend := FindDiXmlFilesForArea(root, "frontend", emptyOrder)
	if !contains(frontend, filepath.Join(moduleRoot, "etc/frontend/di.xml")) {
		t.Fatalf("frontend = %v", frontend)
	}

	all := FindAllDiXmlFiles(root, emptyOrder)
	if !contains(all, filepath.Join(moduleRoot, "etc/di.xml")) || !contains(all, filepath.Join(moduleRoot, "etc/frontend/di.xml")) {
		t.Fatalf("all = %v", all)
	}
}

func TestFindDiXmlFilesRespectsModuleOrderTiebreak(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "app/etc/di.xml"), emptyDi)

	moduleA := filepath.Join(root, "vendor/magento/module-a")
	moduleB := filepath.Join(root, "vendor/magento/module-b")
	for _, module := range []string{moduleA, moduleB} {
		writeFile(t, filepath.Join(module, "etc/di.xml"), emptyDi)
	}
	writeFile(t, filepath.Join(moduleA, "etc/module.xml"), `<?xml version="1.0"?><config><module name="Magento_A"/></config>`)
	writeFile(t, filepath.Join(moduleB, "etc/module.xml"), `<?xml version="1.0"?><config><module name="Magento_B"/></config>`)

	moduleOrder := map[string]int{"Magento_B": 0, "Magento_A": 1}

	paths := FindDiXmlFiles(root, moduleOrder)
	var vendorPaths []string
	prefix := filepath.Join(root, "vendor/magento") + "/"
	for _, p := range paths {
		if strings.HasPrefix(p, prefix) {
			vendorPaths = append(vendorPaths, p)
		}
	}
	if len(vendorPaths) != 2 {
		t.Fatalf("vendorPaths = %v", vendorPaths)
	}
	if vendorPaths[0] != filepath.Join(moduleB, "etc/di.xml") || vendorPaths[1] != filepath.Join(moduleA, "etc/di.xml") {
		t.Fatalf("vendorPaths = %v", vendorPaths)
	}
	if paths[0] != filepath.Join(root, "app/etc/di.xml") {
		t.Fatalf("app/etc must be first: %v", paths)
	}
}

func TestComparePathsComponentWise(t *testing.T) {
	// Rust Path ordering compares components: "a/b" < "a-b" because "a" < "a-b".
	if comparePaths("/x/a/b", "/x/a-b") >= 0 {
		t.Fatal("expected component-wise ordering")
	}
}

func TestLoadFromMagentoRoot(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "app/etc/di.xml"), `<?xml version="1.0"?><config><preference for="A" type="B"/></config>`)
	writeFile(t, filepath.Join(root, "app/code/Acme/Mod/etc/di.xml"), `<?xml version="1.0"?><config><preference for="A" type="C"/></config>`)
	cfg, err := LoadFromMagentoRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.GetPreference("A"); got != "C" {
		t.Fatalf("got %q", got)
	}
}
