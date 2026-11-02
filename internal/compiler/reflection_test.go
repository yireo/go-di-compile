package compiler

import (
	"testing"

	"github.com/yireo/go-di-compile/internal/phpextract"
	"github.com/yireo/go-di-compile/internal/resolver"
)

func reflTestClassInfo(fqcn string, extends *string) *phpextract.ClassInfo {
	ns, name := specsSplitFqcn(fqcn)
	return &phpextract.ClassInfo{
		Path:          "__test__.php",
		Namespace:     ns,
		Name:          name,
		Fqcn:          fqcn,
		Kind:          phpextract.KindClass,
		Extends:       extends,
		Implements:    []string{},
		PublicMethods: []phpextract.MethodSignature{},
	}
}

func TestCanonicalizeInstanceReferenceCaseUpdatesInstancesInNestedValues(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{
		`Magento\Framework\Filesystem\Directory\ReadFactory`: reflTestClassInfo(`Magento\Framework\Filesystem\Directory\ReadFactory`, nil),
	}

	argsMap := map[string][]resolver.ResolvedArg{
		`Foo\Type`: {
			{
				Name: "readFactory",
				Resolved: resolver.ResolvedArgValue{
					Kind:     resolver.RSharedInstance,
					Instance: `Magento\Framework\FileSystem\Directory\ReadFactory`,
				},
			},
			{
				Name: "shape",
				Resolved: resolver.ResolvedArgValue{
					Kind: resolver.RPlainArray,
					PlainArray: []resolver.ResolvedArrayItem{{
						Name: "instance",
						Value: resolver.ResolvedArrayValue{
							Kind:   resolver.RArrScalar,
							Scalar: resolver.ResolvedScalar{Kind: resolver.ScalarString, Str: `Magento\Framework\FileSystem\Directory\ReadFactory`},
						},
					}},
				},
			},
		},
	}

	caseIndex := buildCaseIndex(classMap)
	applyCaseIndex(argsMap, caseIndex)

	args, ok := argsMap[`Foo\Type`]
	if !ok {
		t.Fatal("canonicalized args")
	}
	if args[0].Resolved.Kind != resolver.RSharedInstance || args[0].Resolved.Instance != `Magento\Framework\Filesystem\Directory\ReadFactory` {
		t.Fatalf("shared instance not canonicalized: %+v", args[0].Resolved)
	}
	item := args[1].Resolved.PlainArray[0]
	if item.Value.Kind != resolver.RArrScalar || item.Value.Scalar.Kind != resolver.ScalarString ||
		item.Value.Scalar.Str != `Magento\Framework\Filesystem\Directory\ReadFactory` {
		t.Fatalf("plain array instance not canonicalized: %+v", item)
	}
}

func TestNormalizeReflectedTypeHint(t *testing.T) {
	parent := `Vendor\Base`
	classMap := map[string]*phpextract.ClassInfo{
		`Vendor\Child`: reflTestClassInfo(`Vendor\Child`, &parent),
	}
	cases := []struct{ raw, want, wantProxy string }{
		{"self", `Vendor\Child`, `Vendor\Child`},
		{"static", "static", "static"},
		{"parent", `Vendor\Base`, `Vendor\Base`},
		{`?\Foo\Bar`, `?Foo\Bar`, `?Foo\Bar`},
		{`null|string|\Foo|int`, `Foo|int|string|null`, `Foo|int|string|null`},
		{"static|null", "static|null", "static|null"},
		{"?static", "?static", "?static"},
	}
	for _, c := range cases {
		if got := normalizeReflectedTypeHint(c.raw, `\Vendor\Child`, classMap); got != c.want {
			t.Errorf("normalizeReflectedTypeHint(%q) = %q, want %q", c.raw, got, c.want)
		}
		if got := normalizeReflectedTypeHintForProxy(c.raw, `Vendor\Child`, classMap); got != c.wantProxy {
			t.Errorf("normalizeReflectedTypeHintForProxy(%q) = %q, want %q", c.raw, got, c.wantProxy)
		}
	}
}

func TestPluginMethodToIntercepted(t *testing.T) {
	cases := map[string]string{"beforeSave": "save", "aroundGetById": "getById", "afterExecute": "execute"}
	for in, want := range cases {
		got, ok := pluginMethodToIntercepted(in)
		if !ok || got != want {
			t.Errorf("pluginMethodToIntercepted(%q) = %q,%v", in, got, ok)
		}
	}
	for _, in := range []string{"before", "save", "execute"} {
		if _, ok := pluginMethodToIntercepted(in); ok {
			t.Errorf("pluginMethodToIntercepted(%q) should be None", in)
		}
	}
}

func TestNormalizePhpDefaultValue(t *testing.T) {
	cases := map[string]string{" NULL ": "null", "array (\n)": "[]", "array (0 => 1)": "array (0 => 1)", "'x'": "'x'"}
	for in, want := range cases {
		if got := normalizePhpDefaultValue(in); got != want {
			t.Errorf("normalizePhpDefaultValue(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestReflectionWithoutWorkerPoolReturnsNone(t *testing.T) {
	if _, ok := reflectInterceptableMethods(`Foo\Bar`, "/nonexistent", "php"); ok {
		t.Error("expected None without worker pool")
	}
	if _, ok := reflectConstructorParams(`Foo\Bar`, "/nonexistent", "php"); ok {
		t.Error("expected None without worker pool")
	}
	if _, ok := reflectClassKind(`Foo\Bar`, "/nonexistent", "php"); ok {
		t.Error("expected None without worker pool")
	}
}

func TestPluginListCacheId(t *testing.T) {
	if got := pluginListCacheId("global"); got != "primary|global|plugin-list" {
		t.Error(got)
	}
	if got := pluginListCacheId("frontend"); got != "primary|global|frontend|plugin-list" {
		t.Error(got)
	}
}
