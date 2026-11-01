package codegen

import (
	"testing"

	"github.com/yireo/go-di-compile/internal/resolver"
)

func TestProxyPath(t *testing.T) {
	if got := ProxyPath(`Foo\Bar\Proxy`); got != "Foo/Bar/Proxy.php" {
		t.Fatalf("got %q", got)
	}
}

func TestGenerateProxyForClass(t *testing.T) {
	spec := &resolver.ProxySpec{TargetFqcn: `Foo\Heavy`, ProxyFqcn: `Foo\Heavy\Proxy`}
	out := GenerateProxy(spec, nil)
	requireContains(t, out, `namespace Foo\Heavy;`)
	requireContains(t, out, `class Proxy extends \Foo\Heavy`)
	requireContains(t, out, "_getSubject")
	requireContains(t, out, `$instanceName = '\\Foo\\Heavy', $shared = true)`)
}
