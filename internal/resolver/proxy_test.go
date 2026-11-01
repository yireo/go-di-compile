package resolver

import (
	"strings"
	"testing"

	"github.com/yireo/go-di-compile/internal/dixml"
	"github.com/yireo/go-di-compile/internal/phpextract"
)

func proxyMakeClass(fqcn string, kind phpextract.ClassKind) *phpextract.ClassInfo {
	name, ns := fqcn, ""
	if i := strings.LastIndex(fqcn, "\\"); i >= 0 {
		name, ns = fqcn[i+1:], fqcn[:i]
	}
	return &phpextract.ClassInfo{
		Path:        "dummy.php",
		Namespace:   ns,
		Name:        name,
		Fqcn:        fqcn,
		Kind:        kind,
		Constructor: &phpextract.Constructor{},
	}
}

func proxyObjectTypeConfig(value string) *dixml.TypeConfig {
	return &dixml.TypeConfig{
		Arguments: []dixml.Argument{{Kind: dixml.ArgObject, Name: "dep", Value: value}},
	}
}

func TestProxyFromPreferenceType(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{"Foo\\Baz": proxyMakeClass("Foo\\Baz", phpextract.KindClass)}
	di := dixml.NewDiConfig()
	di.Preferences["Foo\\Iface"] = "Foo\\Baz\\Proxy"
	specs := DetectProxies(classMap, di)
	if len(specs) != 1 || specs[0].ProxyFqcn != "Foo\\Baz\\Proxy" || specs[0].TargetFqcn != "Foo\\Baz" {
		t.Fatalf("got %+v", specs)
	}
}

func TestProxyFromDiXmlArgument(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{"Foo\\Heavy": proxyMakeClass("Foo\\Heavy", phpextract.KindClass)}
	di := dixml.NewDiConfig()
	di.TypeConfigs["Foo\\Service"] = proxyObjectTypeConfig("Foo\\Heavy\\Proxy")
	specs := DetectProxies(classMap, di)
	if len(specs) != 1 || specs[0].ProxyFqcn != "Foo\\Heavy\\Proxy" {
		t.Fatalf("got %+v", specs)
	}
}

func TestProxySkipsExisting(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{
		"Foo\\Baz": proxyMakeClass("Foo\\Baz", phpextract.KindClass),
		// The proxy already exists
		"Foo\\Baz\\Proxy": proxyMakeClass("Foo\\Baz\\Proxy", phpextract.KindClass),
	}
	di := dixml.NewDiConfig()
	di.Preferences["Foo\\Iface"] = "Foo\\Baz\\Proxy"
	if specs := DetectProxies(classMap, di); len(specs) != 0 {
		t.Fatalf("expected empty, got %+v", specs)
	}
}

func TestProxyRequiresExistingTargetClassOrInterface(t *testing.T) {
	if specs := DetectProxies(map[string]*phpextract.ClassInfo{}, dixml.NewDiConfig()); len(specs) != 0 {
		t.Fatalf("expected empty, got %+v", specs)
	}
}

func TestProxyFromVirtualTypeParent(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{"Foo\\Baz\\Api": proxyMakeClass("Foo\\Baz\\Api", phpextract.KindInterface)}
	di := dixml.NewDiConfig()
	di.VirtualTypes["Foo\\Some\\Virtual"] = dixml.VirtualType{
		Name:     "Foo\\Some\\Virtual",
		TypeName: "Foo\\Baz\\Api\\Proxy",
	}
	specs := DetectProxies(classMap, di)
	if len(specs) != 1 || specs[0].ProxyFqcn != "Foo\\Baz\\Api\\Proxy" || specs[0].TargetFqcn != "Foo\\Baz\\Api" {
		t.Fatalf("got %+v", specs)
	}
}

func TestProxyFromNestedDiXmlItemArgument(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{"Foo\\Heavy": proxyMakeClass("Foo\\Heavy", phpextract.KindClass)}
	di := dixml.NewDiConfig()
	di.TypeConfigs["Foo\\Service"] = &dixml.TypeConfig{
		Arguments: []dixml.Argument{{
			Kind: dixml.ArgArray,
			Name: "deps",
			Items: []dixml.Argument{{
				Kind:  dixml.ArgObject,
				Name:  "dep",
				Value: "Foo\\Heavy\\Proxy",
			}},
		}},
	}
	specs := DetectProxies(classMap, di)
	if len(specs) != 1 || specs[0].ProxyFqcn != "Foo\\Heavy\\Proxy" {
		t.Fatalf("got %+v", specs)
	}
}

func TestProxyScannerPreservesPreferenceCandidatesAcrossFileOverrides(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{
		"Foo\\One\\Target": proxyMakeClass("Foo\\One\\Target", phpextract.KindClass),
		"Foo\\Two\\Target": proxyMakeClass("Foo\\Two\\Target", phpextract.KindClass),
	}
	cfg1 := dixml.NewDiConfig()
	cfg1.Preferences["Foo\\Iface"] = "Foo\\One\\Target\\Proxy"
	cfg2 := dixml.NewDiConfig()
	cfg2.Preferences["Foo\\Iface"] = "Foo\\Two\\Target\\Proxy"

	specs := DetectProxiesFromConfigs(classMap, []*dixml.DiConfig{cfg1, cfg2})
	if len(specs) != 2 || specs[0].ProxyFqcn != "Foo\\One\\Target\\Proxy" || specs[1].ProxyFqcn != "Foo\\Two\\Target\\Proxy" {
		t.Fatalf("got %+v", specs)
	}
}

func TestProxyVirtualTypeNameIsSkipped(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{"Foo\\Target": proxyMakeClass("Foo\\Target", phpextract.KindClass)}
	di := dixml.NewDiConfig()
	di.VirtualTypes["Foo\\Target\\Proxy"] = dixml.VirtualType{
		Name:     "Foo\\Target\\Proxy",
		TypeName: "Foo\\Other\\Type",
	}
	di.TypeConfigs["Foo\\Service"] = proxyObjectTypeConfig("Foo\\Target\\Proxy")
	if specs := DetectProxies(classMap, di); len(specs) != 0 {
		t.Fatalf("expected empty, got %+v", specs)
	}
}

func TestProxyTargetCanBeResolvedFromExtraExistingTypes(t *testing.T) {
	di := dixml.NewDiConfig()
	di.TypeConfigs["Foo\\Service"] = proxyObjectTypeConfig("Psr\\Log\\LoggerInterface\\Proxy")
	extra := map[string]struct{}{"Psr\\Log\\LoggerInterface": {}}

	specs := DetectProxiesFromConfigsWithExisting(map[string]*phpextract.ClassInfo{}, []*dixml.DiConfig{di}, extra)
	if len(specs) != 1 || specs[0].ProxyFqcn != "Psr\\Log\\LoggerInterface\\Proxy" || specs[0].TargetFqcn != "Psr\\Log\\LoggerInterface" {
		t.Fatalf("got %+v", specs)
	}
}
