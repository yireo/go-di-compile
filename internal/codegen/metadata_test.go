package codegen

import (
	"strings"
	"testing"

	"github.com/yireo/go-di-compile/internal/resolver"
)

func TestInterceptionPhpFormat(t *testing.T) {
	m := map[string]bool{
		"Foo\\Bar":         false,
		"Foo\\Intercepted": true,
	}
	out := SerializeInterceptionPhp(m)
	if !strings.HasPrefix(out, "<?php return array (\n") {
		t.Fatalf("bad prefix: %q", out)
	}
	if !strings.Contains(out, "'Foo\\\\Bar' => false,") {
		t.Fatalf("missing Bar: %q", out)
	}
	if !strings.Contains(out, "'Foo\\\\Intercepted' => true,") {
		t.Fatalf("missing Intercepted: %q", out)
	}
	if !strings.HasSuffix(out, ");\n") {
		t.Fatalf("bad suffix: %q", out)
	}
}

func metaSingleArgMap(name string, v resolver.ResolvedArgValue) map[string][]resolver.ResolvedArg {
	return map[string][]resolver.ResolvedArg{
		"App\\Service": {{Name: name, Resolved: v}},
	}
}

func metaAssertContains(t *testing.T, out, needle string) {
	t.Helper()
	if !strings.Contains(out, needle) {
		t.Fatalf("expected output to contain %q, got:\n%s", needle, out)
	}
}

func metaAssertNotContains(t *testing.T, out, needle string) {
	t.Helper()
	if strings.Contains(out, needle) {
		t.Fatalf("expected output NOT to contain %q, got:\n%s", needle, out)
	}
}

func TestSharedInstance(t *testing.T) {
	out := SerializeArgumentsPhp(metaSingleArgMap("logger", resolver.ResolvedArgValue{Kind: resolver.RSharedInstance, Instance: "App\\Logger"}))
	metaAssertContains(t, out, "'_i_' => 'App\\\\Logger'")
}

func TestNullArg(t *testing.T) {
	out := SerializeArgumentsPhp(metaSingleArgMap("opt", resolver.ResolvedArgValue{Kind: resolver.RNull}))
	metaAssertContains(t, out, "'_vn_' => true,")
}

func TestArgClosesWithCommaNotDot(t *testing.T) {
	// Regression: array arg closing must be `),` not `).`
	out := SerializeArgumentsPhp(metaSingleArgMap("x", resolver.ResolvedArgValue{Kind: resolver.RSharedInstance, Instance: "App\\X"}))
	metaAssertNotContains(t, out, ").")
	metaAssertContains(t, out, "),")
}

func TestScalarStringNumericStaysQuoted(t *testing.T) {
	out := SerializeArgumentsPhp(metaSingleArgMap("num", resolver.ResolvedArgValue{
		Kind: resolver.RScalar, Scalar: resolver.ResolvedScalar{Kind: resolver.ScalarString, Str: "0123456789"},
	}))
	metaAssertContains(t, out, "'_v_' => '0123456789'")
}

func TestScalarNumberRendersUnquotedWhenSafe(t *testing.T) {
	out := SerializeArgumentsPhp(metaSingleArgMap("count", resolver.ResolvedArgValue{
		Kind: resolver.RScalar, Scalar: resolver.ResolvedScalar{Kind: resolver.ScalarNumber, Str: "10"},
	}))
	metaAssertContains(t, out, "'_v_' => 10,")
}

func TestScalarNumberWithLeadingZeroIsQuoted(t *testing.T) {
	out := SerializeArgumentsPhp(metaSingleArgMap("bad", resolver.ResolvedArgValue{
		Kind: resolver.RScalar, Scalar: resolver.ResolvedScalar{Kind: resolver.ScalarNumber, Str: "0123456789"},
	}))
	metaAssertContains(t, out, "'_v_' => '0123456789'")
}

func TestScalarBoolRendersUnquoted(t *testing.T) {
	out := SerializeArgumentsPhp(metaSingleArgMap("enabled", resolver.ResolvedArgValue{
		Kind: resolver.RScalar, Scalar: resolver.ResolvedScalar{Kind: resolver.ScalarBool, Bool: true},
	}))
	metaAssertContains(t, out, "'_v_' => true,")
}

func metaNestedSourcesArgs() map[string][]resolver.ResolvedArg {
	return map[string][]resolver.ResolvedArg{
		"Magento\\Framework\\App\\Config\\ConfigSourceAggregated": {{
			Name: "sources",
			Resolved: resolver.ResolvedArgValue{Kind: resolver.RArray, Array: []resolver.ResolvedArg{{
				Name: "modular",
				Resolved: resolver.ResolvedArgValue{Kind: resolver.RArray, Array: []resolver.ResolvedArg{
					{
						Name:     "source",
						Resolved: resolver.ResolvedArgValue{Kind: resolver.RSharedInstance, Instance: "Magento\\Config\\App\\Config\\Source\\ModularConfigSource"},
					},
					{
						Name: "sortOrder",
						Resolved: resolver.ResolvedArgValue{Kind: resolver.RScalar, Scalar: resolver.ResolvedScalar{
							Kind: resolver.ScalarString, Str: "10",
						}},
					},
				}},
			}}},
		}},
	}
}

func TestConfiguredArrayNestedEntriesAreFlatInsideVac(t *testing.T) {
	out := SerializeArgumentsPhp(metaNestedSourcesArgs())
	metaAssertContains(t, out, "'modular' =>")
	metaAssertContains(t, out, "'sortOrder' => '10',")
	metaAssertNotContains(t, out, "'modular' => \n      array (\n        '_vac_' =>")
	metaAssertNotContains(t, out, "'sortOrder' => \n          array (\n            '_v_' => '10',")
}

func TestGlobalArgRefAlwaysEmitsDefaultKey(t *testing.T) {
	out := SerializeArgumentsPhp(metaSingleArgMap("mode", resolver.ResolvedArgValue{Kind: resolver.RGlobalArgRef, ArgName: "MAGE_MODE"}))
	metaAssertContains(t, out, "'_a_' => 'MAGE_MODE'")
	metaAssertContains(t, out, "'_d_' => NULL,")
}

func TestConfiguredArrayGlobalArgRefEmitsDefaultKey(t *testing.T) {
	out := SerializeArgumentsPhp(metaSingleArgMap("nested", resolver.ResolvedArgValue{Kind: resolver.RArray, Array: []resolver.ResolvedArg{{
		Name:     "mode",
		Resolved: resolver.ResolvedArgValue{Kind: resolver.RGlobalArgRef, ArgName: "MAGE_MODE"},
	}}}))
	metaAssertContains(t, out, "'mode' =>")
	metaAssertContains(t, out, "'_a_' => 'MAGE_MODE'")
	metaAssertContains(t, out, "'_d_' => NULL,")
}

func TestIsSafePhpNumericLiteral(t *testing.T) {
	cases := map[string]bool{
		"10": true, "-10": true, "+1.5": true, "1e5": true, "0": true, "0.5": true,
		"1.": true, ".5": true, "infinity": true, "1e400": true,
		"0123": false, "": false, "abc": false, "inf": false, "NaN": false,
		"0x10": false, "1_000": false, "1e": false, ".": false, "-": false,
	}
	for in, want := range cases {
		if got := isSafePhpNumericLiteral(in); got != want {
			t.Errorf("isSafePhpNumericLiteral(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestMetadataEscapePhp(t *testing.T) {
	if got := EscapePhp(`Foo\Bar's`); got != `Foo\\Bar\'s` {
		t.Fatalf("got %q", got)
	}
	if got := EscapePhp("plain"); got != "plain" {
		t.Fatalf("got %q", got)
	}
}
