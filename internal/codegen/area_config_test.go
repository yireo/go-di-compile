package codegen

import (
	"strings"
	"testing"

	"github.com/yireo/go-di-compile/internal/dixml"
	"github.com/yireo/go-di-compile/internal/resolver"
)

func TestEmptyAreaConfig(t *testing.T) {
	out := GenerateAreaConfig(map[string][]resolver.ResolvedArg{}, dixml.NewDiConfig())
	if !strings.HasPrefix(out, "<?php return array (\n") {
		t.Fatalf("bad prefix: %q", out)
	}
	metaAssertContains(t, out, "'arguments'")
	metaAssertContains(t, out, "'preferences'")
	metaAssertContains(t, out, "'instanceTypes'")
	if !strings.HasSuffix(out, ");\n") {
		t.Fatalf("bad suffix: %q", out)
	}
}

func TestPreferencesInAreaConfig(t *testing.T) {
	di := dixml.NewDiConfig()
	di.Preferences["Foo\\Interface"] = "Foo\\Impl"
	out := GenerateAreaConfig(map[string][]resolver.ResolvedArg{}, di)
	metaAssertContains(t, out, "'Foo\\\\Interface' => 'Foo\\\\Impl'")
}

func TestNestedConfiguredArraysAreFlatInVac(t *testing.T) {
	out := GenerateAreaConfig(metaNestedSourcesArgs(), dixml.NewDiConfig())
	metaAssertContains(t, out, "'sortOrder' => '10',")
	metaAssertNotContains(t, out, "'modular' => \n        array (\n          '_vac_' =>")
	metaAssertNotContains(t, out, "'sortOrder' => \n            array (\n              '_v_' => '10',")
}

func TestAreaGlobalArgRefAlwaysEmitsDefaultKey(t *testing.T) {
	out := GenerateAreaConfig(metaSingleArgMap("mode", resolver.ResolvedArgValue{Kind: resolver.RGlobalArgRef, ArgName: "MAGE_MODE"}), dixml.NewDiConfig())
	metaAssertContains(t, out, "'_a_' => 'MAGE_MODE'")
	metaAssertContains(t, out, "'_d_' => NULL,")
}

func TestAreaNestedGlobalArgRefAlwaysEmitsDefaultKey(t *testing.T) {
	out := GenerateAreaConfig(metaSingleArgMap("nested", resolver.ResolvedArgValue{Kind: resolver.RArray, Array: []resolver.ResolvedArg{{
		Name:     "mode",
		Resolved: resolver.ResolvedArgValue{Kind: resolver.RGlobalArgRef, ArgName: "MAGE_MODE"},
	}}}), dixml.NewDiConfig())
	metaAssertContains(t, out, "'mode' =>")
	metaAssertContains(t, out, "'_a_' => 'MAGE_MODE'")
	metaAssertContains(t, out, "'_d_' => NULL,")
}

func TestAreaConfigOverridesAndInstanceTypes(t *testing.T) {
	di := dixml.NewDiConfig()
	di.Preferences["A\\I"] = "A\\Impl"
	di.VirtualTypes["VtA"] = dixml.VirtualType{Name: "VtA", TypeName: "VtB"}
	di.VirtualTypes["VtB"] = dixml.VirtualType{Name: "VtB", TypeName: "\\Concrete\\C"}
	baseline := map[string][]resolver.ResolvedArg{"X": nil, "Y": nil}
	delta := metaSingleArgMap("n", resolver.ResolvedArgValue{Kind: resolver.RNull})
	delta["X"] = []resolver.ResolvedArg{{Name: "z", Resolved: resolver.ResolvedArgValue{Kind: resolver.RNull}}}
	out := GenerateAreaConfigWithOverrides(baseline, delta, di,
		map[string]string{"A\\I": "A\\Interceptor"},
		map[string]string{"Concrete\\C": "Concrete\\C\\Interceptor"})
	want := "<?php return array (\n  'arguments' => \n  array (\n" +
		"    'App\\\\Service' => \n    array (\n      'n' => \n      array (\n        '_vn_' => true,\n      ),\n    ),\n" +
		"    'X' => \n    array (\n      'z' => \n      array (\n        '_vn_' => true,\n      ),\n    ),\n" +
		"    'Y' => NULL,\n" +
		"  ),\n  'preferences' => \n  array (\n" +
		"    'A\\\\I' => 'A\\\\Interceptor',\n" +
		"  ),\n  'instanceTypes' => \n  array (\n" +
		"    'VtA' => 'Concrete\\\\C\\\\Interceptor',\n" +
		"    'VtB' => 'Concrete\\\\C\\\\Interceptor',\n" +
		"  ),\n);\n"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}
