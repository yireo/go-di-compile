package resolver

import (
	"strings"
	"testing"

	"github.com/yireo/go-di-compile/internal/dixml"
	"github.com/yireo/go-di-compile/internal/phpextract"
)

func factoryMakeClassWithCtor(fqcn, paramType string) *phpextract.ClassInfo {
	name, ns := fqcn, ""
	if i := strings.LastIndex(fqcn, "\\"); i >= 0 {
		name, ns = fqcn[i+1:], fqcn[:i]
	}
	return &phpextract.ClassInfo{
		Path:      "dummy.php",
		Namespace: ns,
		Name:      name,
		Fqcn:      fqcn,
		Kind:      phpextract.KindClass,
		Constructor: &phpextract.Constructor{
			Params: []phpextract.ConstructorParam{{
				Name:     "dep",
				TypeHint: phpextract.StrPtr(paramType),
			}},
		},
	}
}

func factoryObjectTypeConfig(value string) *dixml.TypeConfig {
	return &dixml.TypeConfig{
		Arguments: []dixml.Argument{{
			Kind:  dixml.ArgObject,
			Name:  "factory",
			Value: value,
		}},
	}
}

func TestDetectsFactory(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{
		"Foo\\Bar": factoryMakeClassWithCtor("Foo\\Bar", "Foo\\Baz\\WidgetFactory"),
	}
	specs := DetectFactories(classMap, dixml.NewDiConfig())
	if len(specs) != 1 {
		t.Fatalf("len = %d", len(specs))
	}
	if specs[0].FactoryFqcn != "Foo\\Baz\\WidgetFactory" {
		t.Errorf("factory = %q", specs[0].FactoryFqcn)
	}
	if specs[0].TargetFqcn != "Foo\\Baz\\Widget" {
		t.Errorf("target = %q", specs[0].TargetFqcn)
	}
}

func TestSkipsExistingFactory(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{
		"Foo\\Bar": factoryMakeClassWithCtor("Foo\\Bar", "Foo\\Baz\\WidgetFactory"),
		// Factory already exists
		"Foo\\Baz\\WidgetFactory": factoryMakeClassWithCtor("Foo\\Baz\\WidgetFactory", ""),
	}
	specs := DetectFactories(classMap, dixml.NewDiConfig())
	if len(specs) != 0 {
		t.Fatalf("expected empty, got %+v", specs)
	}
}

func TestNullableFactoryTypeHintNormalized(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{
		"Foo\\Bar": factoryMakeClassWithCtor("Foo\\Bar", "?Foo\\Baz\\WidgetFactory"),
	}
	specs := DetectFactories(classMap, dixml.NewDiConfig())
	if len(specs) != 1 || specs[0].FactoryFqcn != "Foo\\Baz\\WidgetFactory" {
		t.Fatalf("got %+v", specs)
	}
}

func TestUnionFactoryTypeHintUsesFirstNonNullArm(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{
		"Foo\\Bar": factoryMakeClassWithCtor("Foo\\Bar", "null|Foo\\Baz\\WidgetFactory"),
	}
	specs := DetectFactories(classMap, dixml.NewDiConfig())
	if len(specs) != 1 || specs[0].FactoryFqcn != "Foo\\Baz\\WidgetFactory" {
		t.Fatalf("got %+v", specs)
	}
}

func TestFactoryFromXmlArgumentObject(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{}
	di := dixml.NewDiConfig()
	di.TypeConfigs["Foo\\Service"] = factoryObjectTypeConfig("Foo\\Baz\\WidgetFactory")
	specs := DetectFactories(classMap, di)
	if len(specs) != 1 || specs[0].FactoryFqcn != "Foo\\Baz\\WidgetFactory" {
		t.Fatalf("got %+v", specs)
	}
}

func TestFactoryVirtualTypeNameIsSkipped(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{}
	di := dixml.NewDiConfig()
	di.VirtualTypes["Foo\\Baz\\WidgetFactory"] = dixml.VirtualType{
		Name:     "Foo\\Baz\\WidgetFactory",
		TypeName: "Foo\\Real\\Type",
	}
	di.TypeConfigs["Foo\\Service"] = factoryObjectTypeConfig("Foo\\Baz\\WidgetFactory")
	specs := DetectFactories(classMap, di)
	if len(specs) != 0 {
		t.Fatalf("expected empty, got %+v", specs)
	}
}

func TestFactoryScannerPreservesCandidatesAcrossFileOverrides(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{}

	cfg1 := dixml.NewDiConfig()
	cfg1.TypeConfigs["Foo\\Service"] = factoryObjectTypeConfig("Foo\\One\\WidgetFactory")

	cfg2 := dixml.NewDiConfig()
	cfg2.TypeConfigs["Foo\\Service"] = factoryObjectTypeConfig("Foo\\Two\\WidgetFactory")

	merged := cfg2.Clone()
	specs := DetectFactoriesFromConfigs(classMap, merged, []*dixml.DiConfig{cfg1, cfg2}, dixml.NewDiConfig())
	if len(specs) != 2 {
		t.Fatalf("len = %d", len(specs))
	}
	if specs[0].FactoryFqcn != "Foo\\One\\WidgetFactory" || specs[1].FactoryFqcn != "Foo\\Two\\WidgetFactory" {
		t.Fatalf("got %+v", specs)
	}
}

func TestFactoryVirtualTypeNameFromAreaOnlyIsNotSkipped(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{}

	area := dixml.NewDiConfig()
	area.VirtualTypes["Foo\\Baz\\WidgetFactory"] = dixml.VirtualType{
		Name:     "Foo\\Baz\\WidgetFactory",
		TypeName: "Foo\\Real\\TypeFactory",
	}
	area.TypeConfigs["Foo\\Service"] = factoryObjectTypeConfig("Foo\\Baz\\WidgetFactory")

	specs := DetectFactoriesFromConfigs(classMap, area, []*dixml.DiConfig{area}, dixml.NewDiConfig())
	if len(specs) != 1 || specs[0].FactoryFqcn != "Foo\\Baz\\WidgetFactory" {
		t.Fatalf("got %+v", specs)
	}
}
