package codegen

import (
	"testing"

	"github.com/yireo/go-di-compile/internal/phpextract"
)

func TestProxyDeferredPath(t *testing.T) {
	if got := ProxyDeferredPath(`Foo\Bar\ProxyDeferred`); got != "Foo/Bar/ProxyDeferred.php" {
		t.Fatalf("got %q", got)
	}
}

func TestGenerateProxyDeferred(t *testing.T) {
	info := &phpextract.ClassInfo{
		Path:      "dummy.php",
		Namespace: `Foo\Bar`,
		Name:      "Target",
		Fqcn:      `Foo\Bar\Target`,
		Kind:      phpextract.KindClass,
		PublicMethods: []phpextract.MethodSignature{
			{Name: "getValue"},
		},
	}
	out := GenerateProxyDeferred(`Foo\Bar\ProxyDeferred`, `Foo\Bar\Target`, info)
	requireContains(t, out, `namespace Foo\Bar;`)
	requireContains(t, out, `class ProxyDeferred extends \Foo\Bar\Target`)
	requireContains(t, out, "private function wait()")
	requireContains(t, out, "return $this->instance->getValue();")
	requireContains(t, out, "return $this->instance->getValue();\n    }\n}\n")
}
