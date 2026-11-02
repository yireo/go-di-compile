package codegen

import (
	"strings"
	"testing"

	"github.com/yireo/go-di-compile/internal/phpextract"
	"github.com/yireo/go-di-compile/internal/resolver"
)

func requireContains(t *testing.T, out, needle string) {
	t.Helper()
	if !strings.Contains(out, needle) {
		t.Errorf("output does not contain %q:\n%s", needle, out)
	}
}

func TestInterceptorPath(t *testing.T) {
	if got := InterceptorPath(`Foo\Bar\Baz`); got != "Foo/Bar/Baz/Interceptor.php" {
		t.Fatalf("got %q", got)
	}
}

func TestGenerateInterceptorBasic(t *testing.T) {
	spec := &resolver.InterceptorSpec{
		Fqcn:    `Foo\Bar`,
		Plugins: []resolver.PluginRef{{Name: "p", TypeName: "P", SortOrder: 0}},
	}
	out := GenerateInterceptor(spec, nil)
	requireContains(t, out, `namespace Foo\Bar;`)
	requireContains(t, out, `class Interceptor extends \Foo\Bar`)
	requireContains(t, out, `use \Magento\Framework\Interception\Interceptor;`)
}

func TestNestedTargetNamespaceMatchesPathMapping(t *testing.T) {
	spec := &resolver.InterceptorSpec{Fqcn: `Vendor\Module\Service\Runner`}
	out := GenerateInterceptor(spec, nil)
	requireContains(t, out, `namespace Vendor\Module\Service\Runner;`)
	requireContains(t, out, `class Interceptor extends \Vendor\Module\Service\Runner`)
	if got := InterceptorPath(`Vendor\Module\Service\Runner`); got != "Vendor/Module/Service/Runner/Interceptor.php" {
		t.Fatalf("got %q", got)
	}
}

func TestRenderTypeHintPrimitives(t *testing.T) {
	for _, p := range []string{"string", "int", "bool", "array", "void"} {
		if got := RenderTypeHint(p); got != p {
			t.Errorf("RenderTypeHint(%q) = %q", p, got)
		}
	}
}

func TestRenderTypeHintClass(t *testing.T) {
	if got := RenderTypeHint(`Foo\Bar`); got != `\Foo\Bar` {
		t.Errorf("got %q", got)
	}
	if got := RenderTypeHint(`?Foo\Bar`); got != `?\Foo\Bar` {
		t.Errorf("got %q", got)
	}
}

func TestRenderTypeHintNullablePrimitive(t *testing.T) {
	if got := RenderTypeHint("?string"); got != "?string" {
		t.Errorf("got %q", got)
	}
	if got := RenderTypeHint("?int"); got != "?int" {
		t.Errorf("got %q", got)
	}
}

func TestRenderTypeHintUnion(t *testing.T) {
	cases := map[string]string{
		`Foo\Bar|null`:       `?\Foo\Bar`,
		`?Foo\Bar|null`:      `?\Foo\Bar`,
		`string|null`:        `string|null`,
		`Foo | \Bar\Baz|int`: `\Foo|\Bar\Baz|int`,
	}
	for in, want := range cases {
		if got := RenderTypeHint(in); got != want {
			t.Errorf("RenderTypeHint(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStaticMethodSkipped(t *testing.T) {
	method := phpextract.MethodSignature{
		Name:       "getInstance",
		ReturnType: phpextract.StrPtr("self"),
		IsStatic:   true,
	}
	if _, ok := renderInterceptedMethod(&method); ok {
		t.Fatal("static methods must be skipped")
	}
}

func TestStaticReturnTypePreserved(t *testing.T) {
	method := phpextract.MethodSignature{
		Name:       "afterSave",
		ReturnType: phpextract.StrPtr("static"),
	}
	out, ok := renderInterceptedMethod(&method)
	if !ok {
		t.Fatal("method should be rendered")
	}
	requireContains(t, out, "afterSave() : static")
}

func TestVoidMethodNoReturn(t *testing.T) {
	method := phpextract.MethodSignature{
		Name:       "doSomething",
		ReturnType: phpextract.StrPtr("void"),
	}
	result, ok := renderInterceptedMethod(&method)
	if !ok {
		t.Fatal("expected rendered method")
	}
	if strings.Contains(result, "return $pluginInfo") {
		t.Error("void method must not use return")
	}
	requireContains(t, result, "$pluginInfo ? $this->___callPlugins")
}

func TestMethodSignatureRendersByRefAndVariadicOrder(t *testing.T) {
	method := phpextract.MethodSignature{
		Name: "resolve",
		Params: []phpextract.MethodParam{
			{Name: "value", TypeHint: phpextract.StrPtr(`?Foo\Bar|null`), IsByRef: true},
			{Name: "rest", TypeHint: phpextract.StrPtr(`Baz\Qux`), IsVariadic: true},
		},
		ReturnType:       phpextract.StrPtr("string|null"),
		ReturnsReference: true,
	}
	rendered, ok := renderInterceptedMethod(&method)
	if !ok {
		t.Fatal("expected rendered method")
	}
	requireContains(t, rendered, "public function & resolve(")
	requireContains(t, rendered, "&$value")
	requireContains(t, rendered, `\Baz\Qux ...$rest`)
	requireContains(t, rendered, ") : string|null")
}

func TestGenerateInterceptorFullOutput(t *testing.T) {
	spec := &resolver.InterceptorSpec{
		Fqcn: `\Foo\Bar`,
		PublicMethods: []phpextract.MethodSignature{
			{Name: "run", Params: []phpextract.MethodParam{{Name: "opts", TypeHint: phpextract.StrPtr("array"), HasDefault: true, DefaultValue: phpextract.StrPtr(`__json__:{"a":1}`)}}, ReturnType: phpextract.StrPtr("int")},
			{Name: "stop", ReturnType: phpextract.StrPtr("void")},
		},
	}
	info := &phpextract.ClassInfo{Constructor: &phpextract.Constructor{Params: []phpextract.ConstructorParam{
		{Name: "dep", TypeHint: phpextract.StrPtr(`Dep\X`)},
		{Name: "extra", DefaultValue: phpextract.StrPtr("null"), IsOptional: true},
		{Name: "more", IsVariadic: true, DefaultValue: phpextract.StrPtr("ignored")},
	}}}
	want := `<?php
namespace Foo\Bar;

/**
 * Interceptor class for @see \Foo\Bar
 */
class Interceptor extends \Foo\Bar implements \Magento\Framework\Interception\InterceptorInterface
{
    use \Magento\Framework\Interception\Interceptor;

    public function __construct(\Dep\X $dep, $extra = null, ...$more)
    {
        $this->___init();
        parent::__construct($dep, $extra, ...$more);
    }

    /**
     * {@inheritdoc}
     */
    public function run(array $opts = ['a' => 1]) : int
    {
        $pluginInfo = $this->pluginList->getNext($this->subjectType, 'run');
        return $pluginInfo ? $this->___callPlugins('run', func_get_args(), $pluginInfo) : parent::run($opts);
    }

    /**
     * {@inheritdoc}
     */
    public function stop() : void
    {
        $pluginInfo = $this->pluginList->getNext($this->subjectType, 'stop');
        $pluginInfo ? $this->___callPlugins('stop', func_get_args(), $pluginInfo) : parent::stop();
    }
}
`
	if got := GenerateInterceptor(spec, info); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
