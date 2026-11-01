package codegen

import (
	"testing"

	"github.com/yireo/go-di-compile/internal/resolver"
)

func TestFactoryPath(t *testing.T) {
	if got := FactoryPath(`Foo\Bar\WidgetFactory`); got != "Foo/Bar/WidgetFactory.php" {
		t.Fatalf("got %q", got)
	}
}

func TestGenerateFactory(t *testing.T) {
	spec := &resolver.FactorySpec{TargetFqcn: `Foo\Bar\Widget`, FactoryFqcn: `Foo\Bar\WidgetFactory`}
	out := GenerateFactory(spec)
	requireContains(t, out, `namespace Foo\Bar;`)
	requireContains(t, out, "class WidgetFactory")
	requireContains(t, out, `\Foo\Bar\Widget`)
	requireContains(t, out, `public function __construct(\Magento\Framework\ObjectManagerInterface $objectManager, $instanceName = '\\Foo\\Bar\\Widget')`)
	requireContains(t, out, "public function create(array $data = [])")
}

func TestGenerateExtensionInterfaceFactory(t *testing.T) {
	spec := &resolver.FactorySpec{
		TargetFqcn:  `Foo\Api\Data\OrderExtensionInterface`,
		FactoryFqcn: `Foo\Api\Data\OrderExtensionInterfaceFactory`,
	}
	out := GenerateFactory(spec)
	requireContains(t, out, ` * ExtensionInterfaceFactory class for @see \Foo\Api\Data\OrderExtension`+"\n")
	requireContains(t, out, "ExtensionInterfaceFactory constructor")
	requireContains(t, out, `$instanceName = '\\Foo\\Api\\Data\\OrderExtension')`)
}
