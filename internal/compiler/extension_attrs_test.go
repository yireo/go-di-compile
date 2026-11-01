package compiler

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yireo/go-di-compile/internal/dixml"
	"github.com/yireo/go-di-compile/internal/phpextract"
)

func extTestWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestParseExtensionAttributesFilesKeepsLastDuplicate(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "extension_attributes.xml")
	extTestWrite(t, f, `<?xml version="1.0"?>
<config xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">
    <extension_attributes for="\Magento\Sales\Api\Data\OrderInterface">
        <attribute code="a" type="string"/>
        <attribute code="b" type="int[]"/>
        <attribute code="a" type="bool">
            <resources/>
        </attribute>
    </extension_attributes>
    <attribute code="orphan" type="string"/>
</config>`)
	out := parseExtensionAttributesFiles([]string{f})
	attrs := out[`Magento\Sales\Api\Data\OrderInterface`]
	if len(out) != 1 || len(attrs) != 2 {
		t.Fatalf("unexpected: %+v", out)
	}
	if attrs[0].Code != "b" || attrs[0].PhpType != "int[]" || attrs[1].Code != "a" || attrs[1].PhpType != "bool" {
		t.Fatalf("unexpected order: %+v", attrs)
	}
}

func TestParseExtensionAttributesStopsOnMismatchedEndTag(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "extension_attributes.xml")
	extTestWrite(t, f, `<config><extension_attributes for="A\XInterface"><attribute code="a" type="string"/></wrong><attribute code="b" type="string"/></extension_attributes></config>`)
	attrs := parseExtensionAttributesFiles([]string{f})[`A\XInterface`]
	if len(attrs) != 1 || attrs[0].Code != "a" {
		t.Fatalf("unexpected: %+v", attrs)
	}
}

func TestCollectExtensionSpecs(t *testing.T) {
	dir := t.TempDir()
	ifacePath := filepath.Join(dir, "FooInterface.php")
	extTestWrite(t, ifacePath, `<?php
interface FooInterface {
    /**
     * @return \Vendor\Api\Data\FooExtensionInterface|null
     */
    public function getExtensionAttributes();
}`)
	classMap := map[string]*phpextract.ClassInfo{
		`Vendor\Api\Data\FooInterface`: {
			Path: ifacePath, Fqcn: `Vendor\Api\Data\FooInterface`, Kind: phpextract.KindInterface,
			PublicMethods: []phpextract.MethodSignature{{Name: "getExtensionAttributes"}},
		},
		`Vendor\Api\Data\BarInterface`: {
			Path: "__none__", Fqcn: `Vendor\Api\Data\BarInterface`, Kind: phpextract.KindInterface,
		},
	}
	xml := parseExtensionAttributesFiles(nil)
	xml[`Vendor\Api\Data\BarInterface`] = nil
	specs := collectExtensionSpecs(classMap, xml)
	if len(specs) != 2 {
		t.Fatalf("unexpected specs: %+v", specs)
	}
	if specs[0].ExtensionInterfaceFqcn != `Vendor\Api\Data\BarExtensionInterface` || specs[0].ExtensionClassFqcn != `Vendor\Api\Data\BarExtension` {
		t.Fatalf("unexpected spec 0: %+v", specs[0])
	}
	if specs[1].ExtensionInterfaceFqcn != `Vendor\Api\Data\FooExtensionInterface` || specs[1].SourceInterfaceFqcn != `Vendor\Api\Data\FooInterface` {
		t.Fatalf("unexpected spec 1: %+v", specs[1])
	}
}

func TestLoadModuleOrderFromConfigPhp(t *testing.T) {
	root := t.TempDir()
	extTestWrite(t, filepath.Join(root, "app/etc/config.php"), `<?php
return [
    'modules' => [
        'Magento_Store' => 1,
        'Magento_Disabled' => 0,
        "Magento_Catalog" => 1,
        'Magento_Store' => 1,
    ],
];`)
	got := loadModuleOrderFromConfigPhp(root)
	if len(got) != 2 || got["Magento_Store"] != 0 || got["Magento_Catalog"] != 2 {
		t.Fatalf("unexpected: %+v", got)
	}
}

func TestModuleRootAndFilterEnabledDiXml(t *testing.T) {
	root := t.TempDir()
	if r, ok := moduleRootFromDiXml("/m/vendor/acme/mod/etc/frontend/di.xml"); !ok || r != "/m/vendor/acme/mod" {
		t.Fatalf("moduleRootFromDiXml: %q %v", r, ok)
	}
	if _, ok := moduleRootFromDiXml("/x/di.xml"); ok {
		t.Fatal("expected None")
	}
	extTestWrite(t, filepath.Join(root, "vendor/acme/enabled/etc/module.xml"), `<config><module name="Acme_Enabled"/></config>`)
	extTestWrite(t, filepath.Join(root, "vendor/acme/disabled/etc/module.xml"), `<config><module name="Acme_Disabled"/></config>`)
	extTestWrite(t, filepath.Join(root, "vendor/acme/lib/registration.php"), `<?php`)
	files := []string{
		filepath.Join(root, "app/etc/di.xml"),
		filepath.Join(root, "vendor/acme/enabled/etc/di.xml"),
		filepath.Join(root, "vendor/acme/disabled/etc/di.xml"),
		filepath.Join(root, "vendor/acme/lib/etc/di.xml"),
		filepath.Join(root, "vendor/acme/nolib/etc/di.xml"),
		filepath.Join(root, "vendor/magento/magento2-functional-testing-framework/etc/di.xml"),
	}
	got := filterEnabledDiXml(files, map[string]int{"Acme_Enabled": 0}, root)
	want := []string{files[0], files[1], files[3]}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v", got)
		}
	}
}

func TestComposerAutoloadIndexResolve(t *testing.T) {
	root := t.TempDir()
	extTestWrite(t, filepath.Join(root, "vendor/composer/installed.json"), `{"packages":[
 {"name":"a/b","install-path":"../a/b","autoload":{"psr-4":{"A\\B\\":"src/","A\\":["other/"]},"psr-0":{"Zend_":"lib/"}}}
]}`)
	extTestWrite(t, filepath.Join(root, "vendor/a/b/src/Model/Foo.php"), `<?php`)
	extTestWrite(t, filepath.Join(root, "vendor/a/b/lib/Db/Select.php"), `<?php`)
	idx := composerAutoloadIndexFromMagentoRoot(root)
	if idx == nil {
		t.Fatal("expected index")
	}
	if len(idx.Psr4Prefixes) != 2 || idx.Psr4Prefixes[0].Prefix != `A\B\` {
		t.Fatalf("unexpected prefixes: %+v", idx.Psr4Prefixes)
	}
	if !idx.isLoadable(`\A\B\Model\Foo`) || idx.isLoadable(`A\B\Model\Missing`) {
		t.Fatal("psr-4 resolution mismatch")
	}
	if !idx.isLoadable(`Zend_Db_Select`) {
		t.Fatal("psr-0 resolution mismatch")
	}
	var nilIdx *ComposerAutoloadIndex
	if classExistsInScanOrComposer(map[string]*phpextract.ClassInfo{}, nilIdx, `A\B\Model\Foo`) {
		t.Fatal("nil index must not resolve")
	}
}

func TestCollectProxyTargetsFromDiConfigs(t *testing.T) {
	cfg := dixml.NewDiConfig()
	cfg.Preferences[`I`] = `\Vendor\Foo\Proxy`
	cfg.VirtualTypes[`VT`] = dixml.VirtualType{Name: "VT", TypeName: `Vendor\Bar\Proxy`}
	cfg.TypeConfigs[`T`] = &dixml.TypeConfig{Arguments: []dixml.Argument{
		{Kind: dixml.ArgArray, Name: "arr", Items: []dixml.Argument{{Kind: dixml.ArgObject, Name: "x", Value: `Vendor\Baz\Proxy`}}},
		{Kind: dixml.ArgString, Name: "s", Value: `Vendor\Str\Proxy`},
		{Kind: dixml.ArgObject, Name: "y", Value: `\Proxy`},
	}}
	got := collectProxyTargetsFromDiConfigs([]*dixml.DiConfig{cfg})
	if len(got) != 3 {
		t.Fatalf("got %v", got)
	}
	for _, k := range []string{`Vendor\Foo`, `Vendor\Bar`, `Vendor\Baz`} {
		if _, ok := got[k]; !ok {
			t.Fatalf("missing %s in %v", k, got)
		}
	}
}

func TestMergePluginsForInterception(t *testing.T) {
	g1 := dixml.NewDiConfig()
	g1.Plugins["Owner"] = []dixml.Plugin{{Name: "p1", TypeName: "P1", SortOrder: 20}, {Name: "p2", TypeName: "P2", SortOrder: 10}}
	g2 := dixml.NewDiConfig()
	g2.Plugins["Owner"] = []dixml.Plugin{{Name: "p1", Disabled: true}}
	a1 := dixml.NewDiConfig()
	a1.Plugins["Owner"] = []dixml.Plugin{{Name: "p1", TypeName: "P1Area", SortOrder: 5}, {Name: "p2", Disabled: true}}
	got := mergePluginsForInterception([]*dixml.DiConfig{g1, g2}, []*dixml.DiConfig{a1})["Owner"]
	if len(got) != 2 || got[0].Name != "p1" || got[0].TypeName != "P1Area" || got[0].Disabled ||
		got[1].Name != "p2" || got[1].Disabled {
		t.Fatalf("unexpected: %+v", got)
	}
}
