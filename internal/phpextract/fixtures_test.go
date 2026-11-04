package phpextract

// Fixture tests (ported from tests/fixtures.rs).

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(name string) string {
	return filepath.Join("testdata", "fixtures", name)
}

func extractOK(t *testing.T, name string) *ClassInfo {
	t.Helper()
	r := ExtractFile(fixture(name))
	if r.Status != ExtractOK {
		t.Fatalf("Expected Ok for %s, got: %+v", name, r)
	}
	return r.Info
}

func assertNoClass(t *testing.T, name string) {
	t.Helper()
	r := ExtractFile(fixture(name))
	if r.Status != ExtractNoClass {
		t.Fatalf("Expected NoClass for %s, got: %+v", name, r)
	}
}

func TestFixtureSimpleClassFqcn(t *testing.T) {
	info := extractOK(t, "simple_class.php")
	if info.Fqcn != "Magento\\Framework\\App\\Application" || info.Namespace != "Magento\\Framework\\App" ||
		info.Name != "Application" || info.IsAbstract || info.IsFinal {
		t.Fatalf("got %+v", info)
	}
}

func TestFixtureSimpleClassConstructorParams(t *testing.T) {
	ctor := extractOK(t, "simple_class.php").Constructor
	if len(ctor.Params) != 2 {
		t.Fatalf("params %+v", ctor.Params)
	}
	if StrOr(ctor.Params[0].TypeHint, "") != "Magento\\Framework\\AppInterface" {
		t.Fatalf("p0 %v", StrOr(ctor.Params[0].TypeHint, ""))
	}
	if StrOr(ctor.Params[1].TypeHint, "") != "Magento\\Framework\\App\\State" {
		t.Fatalf("p1 %v", StrOr(ctor.Params[1].TypeHint, ""))
	}
}

func TestFixtureAbstractClass(t *testing.T) {
	info := extractOK(t, "abstract_class.php")
	if !info.IsAbstract || info.Fqcn != "Magento\\Framework\\App\\Action\\AbstractAction" {
		t.Fatalf("got %+v", info)
	}
	ctor := info.Constructor
	if len(ctor.Params) != 2 || !ctor.Params[0].IsPromoted || !ctor.Params[1].IsPromoted {
		t.Fatalf("ctor %+v", ctor)
	}
}

func TestFixtureInterface(t *testing.T) {
	info := extractOK(t, "interface.php")
	if info.Kind != KindInterface || info.Fqcn != "Magento\\Framework\\App\\ActionInterface" || info.Constructor != nil {
		t.Fatalf("got %+v", info)
	}
}

func TestFixtureTrait(t *testing.T) {
	info := extractOK(t, "trait.php")
	if info.Kind != KindTrait || info.Fqcn != "Magento\\Framework\\DataObject\\IdentityTrait" {
		t.Fatalf("got %+v", info)
	}
}

func TestFixtureEnumIsNoClass(t *testing.T) {
	assertNoClass(t, "enum_class.php")
}

func TestFixtureConstructorPromotion(t *testing.T) {
	ctor := extractOK(t, "constructor_promotion.php").Constructor
	if len(ctor.Params) != 4 {
		t.Fatalf("params %+v", ctor.Params)
	}
	for i := 0; i < 4; i++ {
		if !ctor.Params[i].IsPromoted {
			t.Fatalf("param %d not promoted", i)
		}
	}
	if !ctor.Params[2].IsOptional || StrOr(ctor.Params[2].TypeHint, "") != "string" || !ctor.Params[2].IsPrimitive {
		t.Fatalf("p2 %+v", ctor.Params[2])
	}
}

func TestFixtureNullableUnion(t *testing.T) {
	ctor := extractOK(t, "nullable_union.php").Constructor
	if len(ctor.Params) != 3 {
		t.Fatalf("params %+v", ctor.Params)
	}
	if !ctor.Params[0].IsOptional || StrOr(ctor.Params[0].TypeHint, "") != "?Magento\\Framework\\App\\RequestInterface" {
		t.Fatalf("p0 %+v", ctor.Params[0])
	}
	if StrOr(ctor.Params[1].TypeHint, "") != "string|int|null" || !ctor.Params[1].IsOptional {
		t.Fatalf("p1 %+v", ctor.Params[1])
	}
}

func TestFixtureVariadic(t *testing.T) {
	ctor := extractOK(t, "variadic.php").Constructor
	if len(ctor.Params) != 3 || !ctor.Params[2].IsVariadic ||
		StrOr(ctor.Params[2].TypeHint, "") != "Magento\\Framework\\Logger\\Handler" {
		t.Fatalf("ctor %+v", ctor)
	}
}

// In Rust, Tier 1 rejects this and Tier 2 (tree-sitter) extracts it. Tier 2 is
// not ported, so this goes through the Tier 3 PHP fallback and needs `php`.
func TestFixtureIntersectionTypeExtractedByFallback(t *testing.T) {
	if _, err := exec.LookPath(phpBin()); err != nil {
		t.Skip("php binary not available")
	}
	info := extractOK(t, "intersection_type.php")
	if info.Fqcn != "Magento\\Framework\\IntersectionExample" {
		t.Fatalf("fqcn %s", info.Fqcn)
	}
	ctor := info.Constructor
	if ctor == nil || len(ctor.Params) != 1 || ctor.Params[0].Name != "collection" {
		t.Fatalf("ctor %+v", ctor)
	}
}

// A fallback class whose parent lives in another file must be loadable
// through the configured autoloader.
func TestTier3UsesAutoloaderForParentClass(t *testing.T) {
	if _, err := exec.LookPath(phpBin()); err != nil {
		t.Skip("php binary not available")
	}
	root := t.TempDir()
	write := func(rel, src string) string {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	write("src/Base.php", "<?php\nnamespace Foo;\nclass Base { public function __construct(\\Countable $c) {} }\n")
	child := write("src/Child.php", "<?php\nnamespace Foo;\nclass Child extends Base\n{\n    public function __construct(\n        private readonly \\Countable&\\Iterator $collection,\n    ) {\n        parent::__construct($collection);\n    }\n}\n")
	autoload := write("vendor/autoload.php", "<?php\nspl_autoload_register(function ($c) { $f = __DIR__ . '/../src/' . substr($c, 4) . '.php'; if (is_file($f)) require $f; });\n")

	SetAutoloadFile(autoload)
	defer SetAutoloadFile("")
	result := ExtractFile(child)
	if result.Status != ExtractOK || result.Info == nil {
		t.Fatalf("status %v: %s", result.Status, result.Err)
	}
	ctor := result.Info.Constructor
	if result.Info.Fqcn != `Foo\Child` || ctor == nil || len(ctor.Params) != 1 || !ctor.Params[0].IsPromoted {
		t.Fatalf("got %+v ctor %+v", result.Info, ctor)
	}
}

func TestFixtureFinalClass(t *testing.T) {
	info := extractOK(t, "final_class.php")
	if !info.IsFinal || info.Fqcn != "Magento\\Framework\\App\\Registry" {
		t.Fatalf("got %+v", info)
	}
}

func TestFixtureNoNamespace(t *testing.T) {
	info := extractOK(t, "no_namespace.php")
	if info.Namespace != "" || info.Fqcn != "LegacyClass" {
		t.Fatalf("got %+v", info)
	}
}

func TestFixtureExtendsImplements(t *testing.T) {
	info := extractOK(t, "extends_implements.php")
	if StrOr(info.Extends, "") != "Magento\\Framework\\DataObject" {
		t.Fatalf("extends %v", StrOr(info.Extends, ""))
	}
	if len(info.Implements) != 2 {
		t.Fatalf("implements %v", info.Implements)
	}
	has := func(s string) bool {
		for _, i := range info.Implements {
			if strings.Contains(i, s) {
				return true
			}
		}
		return false
	}
	if !has("ObjectRelationInterface") || !has("IdentityInterface") {
		t.Fatalf("implements %v", info.Implements)
	}
}

func TestFixturePublicMethods(t *testing.T) {
	info := extractOK(t, "public_methods.php")
	names := map[string]bool{}
	for _, m := range info.PublicMethods {
		names[m.Name] = true
	}
	for _, n := range []string{"getData", "create", "processRequest"} {
		if !names[n] {
			t.Fatalf("missing %s: %v", n, names)
		}
	}
	for _, n := range []string{"getVersion", "internalMethod", "protectedMethod"} {
		if names[n] {
			t.Fatalf("%s should be excluded", n)
		}
	}
}

func TestFixtureCommentWithClassKeyword(t *testing.T) {
	info := extractOK(t, "comment_with_class.php")
	if info.Name != "CommentTest" || info.Fqcn != "Magento\\Framework\\CommentTest" {
		t.Fatalf("got %+v", info)
	}
}

func TestFixtureReadonlyClass(t *testing.T) {
	info := extractOK(t, "readonly_class.php")
	if info.Fqcn != "Magento\\Framework\\ValueObject" {
		t.Fatalf("got %+v", info)
	}
}

func TestFixtureStringWithKeywords(t *testing.T) {
	info := extractOK(t, "string_with_keywords.php")
	if info.Name != "StringEdgeCase" {
		t.Fatalf("got %+v", info)
	}
}

func TestFixtureComplexDefaults(t *testing.T) {
	ctor := extractOK(t, "complex_defaults.php").Constructor
	if len(ctor.Params) != 5 {
		t.Fatalf("params %+v", ctor.Params)
	}
	p := ctor.Params
	if p[0].Name != "service" || p[1].Name != "config" || !p[1].IsOptional || p[2].Name != "name" ||
		!p[3].IsOptional || p[4].Name != "timeout" || !p[4].IsOptional {
		t.Fatalf("params %+v", p)
	}
}

func TestFixtureInterfaceExtends(t *testing.T) {
	info := extractOK(t, "interface_extends.php")
	if info.Kind != KindInterface || info.Fqcn != "Magento\\Framework\\Data\\CollectionInterface" {
		t.Fatalf("got %+v", info)
	}
	// extends multiple → additional ones go into implements
	if len(info.Implements) == 0 {
		t.Fatal("expected implements")
	}
}
