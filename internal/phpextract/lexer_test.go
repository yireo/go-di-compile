package phpextract

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func extractStr(t *testing.T, php string) (*ClassInfo, *LexError) {
	t.Helper()
	f := filepath.Join(t.TempDir(), "test.php")
	if err := os.WriteFile(f, []byte(php), 0o644); err != nil {
		t.Fatal(err)
	}
	return LexerExtract(f)
}

func mustExtract(t *testing.T, php string) *ClassInfo {
	t.Helper()
	info, err := extractStr(t, php)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	return info
}

func TestSimpleClass(t *testing.T) {
	info := mustExtract(t, "<?php\nnamespace Foo\\Bar;\nclass Baz {}")
	if info.Namespace != "Foo\\Bar" || info.Name != "Baz" || info.Fqcn != "Foo\\Bar\\Baz" {
		t.Fatalf("got %+v", info)
	}
	if info.Kind != KindClass {
		t.Fatalf("kind %v", info.Kind)
	}
}

func TestInterface(t *testing.T) {
	info := mustExtract(t, "<?php\nnamespace Foo;\ninterface MyIface {}")
	if info.Kind != KindInterface {
		t.Fatalf("kind %v", info.Kind)
	}
}

func TestAbstractClass(t *testing.T) {
	info := mustExtract(t, "<?php\nnamespace Foo;\nabstract class AbstractThing {}")
	if !info.IsAbstract || info.Kind != KindAbstractClass {
		t.Fatalf("got %+v", info)
	}
}

func TestFinalClass(t *testing.T) {
	info := mustExtract(t, "<?php\nnamespace Foo;\nfinal class Thing {}")
	if !info.IsFinal {
		t.Fatal("expected final")
	}
}

func TestExtendsImplements(t *testing.T) {
	info := mustExtract(t, "<?php\nnamespace Foo;\nclass Bar extends \\Base\\Foo implements \\My\\Iface, Other {}")
	if StrOr(info.Extends, "<nil>") != "Base\\Foo" {
		t.Fatalf("extends %v", StrOr(info.Extends, "<nil>"))
	}
	// `Other` has no `use` import and no leading `\`, so it resolves to `Foo\Other`
	if !reflect.DeepEqual(info.Implements, []string{"My\\Iface", "Foo\\Other"}) {
		t.Fatalf("implements %v", info.Implements)
	}
}

func TestConstructorParams(t *testing.T) {
	info := mustExtract(t, `<?php
namespace Foo;
class Bar {
    public function __construct(
        \Magento\Framework\Thing $thing,
        ?string $name = null,
        array $items = []
    ) {}
}`)
	ctor := info.Constructor
	if ctor == nil || len(ctor.Params) != 3 {
		t.Fatalf("ctor %+v", ctor)
	}
	if StrOr(ctor.Params[0].TypeHint, "") != "Magento\\Framework\\Thing" {
		t.Fatalf("p0 %v", StrOr(ctor.Params[0].TypeHint, ""))
	}
	if ctor.Params[0].IsOptional {
		t.Fatal("p0 optional")
	}
	if StrOr(ctor.Params[1].TypeHint, "") != "?string" || !ctor.Params[1].IsOptional {
		t.Fatalf("p1 %+v", ctor.Params[1])
	}
	if !ctor.Params[2].IsPrimitive {
		t.Fatal("p2 not primitive")
	}
}

func TestEnumReturnsError(t *testing.T) {
	_, err := extractStr(t, "<?php\nenum Status { case Active; }")
	if err == nil || err.Kind != LexUnsupported {
		t.Fatalf("got %v", err)
	}
}

func TestIntersectionTypeEscalates(t *testing.T) {
	_, err := extractStr(t, "<?php\nnamespace Foo;\nclass Bar {\n    public function __construct(Foo&Bar $x) {}\n}")
	if err == nil || err.Kind != LexUnsupported {
		t.Fatalf("got %v", err)
	}
}

func TestConstructorPromotion(t *testing.T) {
	info := mustExtract(t, `<?php
namespace Foo;
class Bar {
    public function __construct(
        public readonly \Foo\Service $service,
        private string $name = 'default'
    ) {}
}`)
	ctor := info.Constructor
	if len(ctor.Params) != 2 || !ctor.Params[0].IsPromoted || !ctor.Params[1].IsPromoted {
		t.Fatalf("ctor %+v", ctor)
	}
}

func TestConstructorPromotionModifierOrder(t *testing.T) {
	for _, modifiers := range []string{
		"private readonly",
		"readonly private",
		"readonly public",
		"readonly protected",
		"protected final readonly",
		"readonly",
		"final",
	} {
		info := mustExtract(t, "<?php\nnamespace Foo;\nclass Bar {\n    public function __construct("+modifiers+" Service $service) {}\n}")
		params := info.Constructor.Params
		if len(params) != 1 || params[0].Name != "service" || StrOr(params[0].TypeHint, "") != "Foo\\Service" || !params[0].IsPromoted {
			t.Errorf("%s: params %+v", modifiers, params)
		}
	}
}

func TestPublicMethods(t *testing.T) {
	info := mustExtract(t, `<?php
namespace Foo;
class Bar {
    public function doThing(string $x): string { return $x; }
    private function secretMethod(): void {}
    final public function finalMethod(): void {}
    public static function staticMethod(): void {}
}`)
	if len(info.PublicMethods) != 2 {
		t.Fatalf("methods %+v", info.PublicMethods)
	}
	names := map[string]bool{}
	for _, m := range info.PublicMethods {
		names[m.Name] = true
	}
	if !names["doThing"] || !names["staticMethod"] {
		t.Fatalf("names %v", names)
	}
}

func TestNoNamespace(t *testing.T) {
	info := mustExtract(t, "<?php\nclass Foo {}")
	if info.Namespace != "" || info.Fqcn != "Foo" {
		t.Fatalf("got %+v", info)
	}
}

func TestTrait(t *testing.T) {
	info := mustExtract(t, "<?php\nnamespace Foo;\ntrait MyTrait {}")
	if info.Kind != KindTrait {
		t.Fatalf("kind %v", info.Kind)
	}
}

func TestUnionTypePreserved(t *testing.T) {
	info := mustExtract(t, `<?php
namespace Foo;
class Bar {
    public function __construct(Baz|null $dep = null) {}
}`)
	p := info.Constructor.Params[0]
	// `Baz` in namespace `Foo` resolves to `Foo\Baz`, union with `null` preserved
	if StrOr(p.TypeHint, "") != "Foo\\Baz|null" || !p.IsOptional {
		t.Fatalf("p %+v", p)
	}
}

func TestMethodNullableUnionAndReferencePreserved(t *testing.T) {
	info := mustExtract(t, `<?php
namespace Foo;
class Bar {
    public function & resolve(\A\B|C|null &$value, D|E $next = null): \X\Y|Z|null
    {
        return $value;
    }
}`)
	if len(info.PublicMethods) != 1 {
		t.Fatalf("methods %+v", info.PublicMethods)
	}
	m := info.PublicMethods[0]
	if m.Name != "resolve" || !m.ReturnsReference || len(m.Params) != 2 {
		t.Fatalf("m %+v", m)
	}
	if StrOr(m.Params[0].TypeHint, "") != "A\\B|Foo\\C|null" || !m.Params[0].IsByRef {
		t.Fatalf("p0 %+v", m.Params[0])
	}
	if StrOr(m.Params[1].TypeHint, "") != "Foo\\D|Foo\\E" || !m.Params[1].HasDefault {
		t.Fatalf("p1 %+v", m.Params[1])
	}
	if StrOr(m.ReturnType, "") != "X\\Y|Foo\\Z|null" {
		t.Fatalf("rt %v", StrOr(m.ReturnType, ""))
	}
}

func TestVariadicParam(t *testing.T) {
	info := mustExtract(t, `<?php
namespace Foo;
class Bar {
    public function __construct(\Foo\Dep ...$deps) {}
}`)
	if !info.Constructor.Params[0].IsVariadic {
		t.Fatal("expected variadic")
	}
}

// Additional (non-Rust) check: use-import resolution including group imports.
func TestUseImportResolution(t *testing.T) {
	info := mustExtract(t, `<?php
namespace App;
use Foo\Bar;
use Foo\Baz as Q;
use Grp\{One, Two as T};
class X extends Bar implements Q, T {
    public function __construct(Bar\Sub $a, One $b, T $c, Local $d) {}
}`)
	if StrOr(info.Extends, "") != "Foo\\Bar" {
		t.Fatalf("extends %v", StrOr(info.Extends, ""))
	}
	if !reflect.DeepEqual(info.Implements, []string{"Foo\\Baz", "Grp\\Two"}) {
		t.Fatalf("implements %v", info.Implements)
	}
	want := []string{"Foo\\Bar\\Sub", "Grp\\One", "Grp\\Two", "App\\Local"}
	for i, w := range want {
		if got := StrOr(info.Constructor.Params[i].TypeHint, ""); got != w {
			t.Fatalf("param %d: got %q want %q", i, got, w)
		}
	}
}

func TestByRefWithSpaceIsNotIntersection(t *testing.T) {
	info := mustExtract(t, "<?php\nnamespace Foo;\nclass Col {\n    public function __construct(array & $data, string & ...$rest) {}\n    public function prepareItems(array & $items) {}\n}")
	if info.Constructor == nil || len(info.Constructor.Params) != 2 {
		t.Fatalf("ctor: %+v", info.Constructor)
	}
	if p := info.Constructor.Params[1]; p.Name != "rest" || !p.IsVariadic {
		t.Fatalf("variadic by-ref param: %+v", p)
	}
	if len(info.PublicMethods) != 1 {
		t.Fatalf("methods: %+v", info.PublicMethods)
	}
	m := info.PublicMethods[0].Params[0]
	if m.Name != "items" || !m.IsByRef || StrOr(m.TypeHint, "") != "array" {
		t.Fatalf("param: %+v", m)
	}
}

func TestNowdocClassConstantKeepsConstructor(t *testing.T) {
	info := mustExtract(t, "<?php\nnamespace A;\nclass B\n{\n    private const X = <<<'LUA'\nreturn {a, b} -- (\"x\"|'y')\nLUA;\n\n    public function __construct($redis, bool $enabled = true) {}\n\n    public function foo(): int { return 1; }\n}\n")
	if info.Constructor == nil || len(info.Constructor.Params) != 2 {
		t.Fatalf("constructor lost: %+v", info.Constructor)
	}
	if len(info.PublicMethods) != 1 || info.PublicMethods[0].Name != "foo" {
		t.Fatalf("methods: %+v", info.PublicMethods)
	}
}

func TestFlexibleHeredocClosingMarker(t *testing.T) {
	info := mustExtract(t, "<?php\nnamespace A;\nclass B\n{\n    public function __construct($redis)\n    {\n        $x = <<<EOT\n            hi }\n            EOT;\n        $y = sprintf(<<<\"SQL\"\n            SELECT 1\n            SQL, 1);\n    }\n\n    public function foo(): int { return 1; }\n}\n")
	if info.Constructor == nil || len(info.Constructor.Params) != 1 {
		t.Fatalf("constructor: %+v", info.Constructor)
	}
	if len(info.PublicMethods) != 1 || info.PublicMethods[0].Name != "foo" {
		t.Fatalf("methods: %+v", info.PublicMethods)
	}
}
