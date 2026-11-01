package compiler

import (
	"testing"

	"github.com/yireo/go-di-compile/internal/codegen"
	"github.com/yireo/go-di-compile/internal/dixml"
	"github.com/yireo/go-di-compile/internal/phpextract"
	"github.com/yireo/go-di-compile/internal/resolver"
)

func interceptionClassInfo(fqcn string, extends *string, isAbstract bool) *phpextract.ClassInfo {
	return integrityClassInfoImpl(fqcn, extends, isAbstract, nil)
}

func interceptionClassInfoWithImplements(fqcn string, extends *string, implements []string) *phpextract.ClassInfo {
	return integrityClassInfoImpl(fqcn, extends, false, implements)
}

func interceptionContains(names []string, want string) bool {
	for _, n := range names {
		if n == want {
			return true
		}
	}
	return false
}

func interceptionExpect(t *testing.T, m map[string]bool, key string, want bool, msg string) {
	t.Helper()
	got, ok := m[key]
	if !ok || got != want {
		t.Errorf("%s: map[%q] = (%v, present=%v), want %v", msg, key, got, ok, want)
	}
}

func TestArgumentTypeNamesIncludeVtWhenDirectTypeIsIntercepted(t *testing.T) {
	baseClassMap := map[string]*phpextract.ClassInfo{
		"Vendor\\Payment\\Adapter": interceptionClassInfo("Vendor\\Payment\\Adapter", nil, false),
	}
	generatedClassMap := map[string]*phpextract.ClassInfo{}

	diConfig := dixml.NewDiConfig()
	diConfig.VirtualTypes["VendorPaymentFacade"] = dixml.VirtualType{
		Name:     "VendorPaymentFacade",
		TypeName: "Vendor\\Payment\\Adapter",
	}
	diConfig.TypeConfigs["VendorPaymentFacade"] = &dixml.TypeConfig{}

	interceptors := []resolver.InterceptorSpec{{Fqcn: "Vendor\\Payment\\Adapter"}}

	names := buildArgumentTypeNames(
		baseClassMap,
		generatedClassMap,
		diConfig,
		interceptors,
		[]resolver.FactorySpec{},
		[]resolver.ProxySpec{},
		[]SearchResultsSpec{},
		[]ProxyDeferredSpec{},
		[]codegen.ExtensionSpec{},
	)

	if !interceptionContains(names, "VendorPaymentFacade") {
		t.Errorf("expected VendorPaymentFacade in %v", names)
	}
}

func TestInterceptionTypeNamesFilterUnknownPreferenceTypes(t *testing.T) {
	baseClassMap := map[string]*phpextract.ClassInfo{
		"Known\\Concrete": interceptionClassInfo("Known\\Concrete", nil, false),
	}
	generatedClassMap := map[string]*phpextract.ClassInfo{}

	diConfig := dixml.NewDiConfig()
	diConfig.VirtualTypes["Known\\Virtual"] = dixml.VirtualType{
		Name:     "Known\\Virtual",
		TypeName: "Known\\Concrete",
	}
	diConfig.Preferences["Unknown\\Interface"] = "Unknown\\Implementation"
	diConfig.Preferences["Known\\Virtual"] = "Unknown\\Alias"
	diConfig.Preferences["Unknown\\External"] = "Known\\Concrete"

	names := buildInterceptionTypeNames(
		baseClassMap,
		generatedClassMap,
		diConfig,
		[]resolver.InterceptorSpec{},
		[]resolver.FactorySpec{},
		[]resolver.ProxySpec{},
		[]SearchResultsSpec{},
		[]ProxyDeferredSpec{},
		[]codegen.ExtensionSpec{},
	)

	for _, want := range []string{"Known\\Concrete", "Known\\Virtual"} {
		if !interceptionContains(names, want) {
			t.Errorf("expected %q in %v", want, names)
		}
	}
	for _, unwanted := range []string{"Unknown\\Interface", "Unknown\\Implementation", "Unknown\\Alias", "Unknown\\External"} {
		if interceptionContains(names, unwanted) {
			t.Errorf("did not expect %q in %v", unwanted, names)
		}
	}
}

func TestInterceptionRegistryMarksVirtualTypesAndAncestorsTrue(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{
		"Vendor\\AbstractParent": interceptionClassInfo("Vendor\\AbstractParent", nil, true),
		"Vendor\\ConcreteChild": interceptionClassInfo(
			"Vendor\\ConcreteChild",
			phpextract.StrPtr("Vendor\\AbstractParent"),
			false,
		),
	}

	diConfig := dixml.NewDiConfig()
	diConfig.VirtualTypes["Vendor\\Facade"] = dixml.VirtualType{
		Name:     "Vendor\\Facade",
		TypeName: "Vendor\\ConcreteChild",
	}
	diConfig.VirtualTypes["Vendor\\FacadeAlias"] = dixml.VirtualType{
		Name:     "Vendor\\FacadeAlias",
		TypeName: "Vendor\\Facade",
	}

	interceptors := []resolver.InterceptorSpec{{Fqcn: "Vendor\\ConcreteChild"}}
	typeNames := []string{
		"Vendor\\AbstractParent",
		"Vendor\\ConcreteChild",
		"Vendor\\Facade",
		"Vendor\\FacadeAlias",
		"Vendor\\Unrelated",
	}

	m := buildInterceptionRegistry(
		typeNames,
		interceptors,
		[]resolver.ProxySpec{},
		[]ProxyDeferredSpec{},
		diConfig,
		classMap,
	)
	interceptionExpect(t, m, "Vendor\\AbstractParent", true, "ancestor")
	interceptionExpect(t, m, "Vendor\\ConcreteChild", true, "direct")
	interceptionExpect(t, m, "Vendor\\Facade", true, "vt")
	interceptionExpect(t, m, "Vendor\\FacadeAlias", true, "vt chain")
	interceptionExpect(t, m, "Vendor\\Unrelated", false, "unrelated")
}

// interceptionRegistry builds a minimal registry call with no VTs, proxies, or proxy_deferred.
func interceptionRegistry(typeNames []string, interceptors []string, classMap map[string]*phpextract.ClassInfo) map[string]bool {
	specs := make([]resolver.InterceptorSpec, 0, len(interceptors))
	for _, fqcn := range interceptors {
		specs = append(specs, resolver.InterceptorSpec{Fqcn: fqcn})
	}
	return buildInterceptionRegistry(typeNames, specs, nil, nil, dixml.NewDiConfig(), classMap)
}

func TestInterfacePropagationMarksImplementorIntercepted(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{
		"Magento\\Framework\\App\\ActionInterface": interceptionClassInfo("Magento\\Framework\\App\\ActionInterface", nil, false),
		"Magento\\Framework\\App\\Action\\AbstractAction": interceptionClassInfoWithImplements(
			"Magento\\Framework\\App\\Action\\AbstractAction",
			nil,
			[]string{"Magento\\Framework\\App\\ActionInterface"},
		),
	}

	typeNames := []string{
		"Magento\\Framework\\App\\ActionInterface",
		"Magento\\Framework\\App\\Action\\AbstractAction",
	}
	m := interceptionRegistry(typeNames, []string{"Magento\\Framework\\App\\ActionInterface"}, classMap)

	interceptionExpect(t, m, "Magento\\Framework\\App\\ActionInterface", true, "interface")
	interceptionExpect(t, m, "Magento\\Framework\\App\\Action\\AbstractAction", true,
		"implementor of intercepted interface must be marked intercepted")
}

func TestInterfacePropagationTwoLevelsDeep(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{
		"Vendor\\IFace":     interceptionClassInfo("Vendor\\IFace", nil, false),
		"Vendor\\A":         interceptionClassInfoWithImplements("Vendor\\A", nil, []string{"Vendor\\IFace"}),
		"Vendor\\B":         interceptionClassInfoWithImplements("Vendor\\B", nil, []string{"Vendor\\A"}),
		"Vendor\\Unrelated": interceptionClassInfo("Vendor\\Unrelated", nil, false),
	}

	typeNames := []string{"Vendor\\IFace", "Vendor\\A", "Vendor\\B", "Vendor\\Unrelated"}
	m := interceptionRegistry(typeNames, []string{"Vendor\\IFace"}, classMap)

	interceptionExpect(t, m, "Vendor\\IFace", true, "iface")
	interceptionExpect(t, m, "Vendor\\A", true, "A")
	interceptionExpect(t, m, "Vendor\\B", true, "transitive via implements chain")
	interceptionExpect(t, m, "Vendor\\Unrelated", false, "unrelated")
}

func TestInterfacePropagationDoesNotAffectUnrelatedClasses(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{
		"Vendor\\Intercepted": interceptionClassInfo("Vendor\\Intercepted", nil, false),
		"Vendor\\Unrelated":   interceptionClassInfo("Vendor\\Unrelated", nil, false),
		"Vendor\\AlsoUnrelated": interceptionClassInfoWithImplements(
			"Vendor\\AlsoUnrelated",
			nil,
			[]string{"Vendor\\SomeOtherInterface"},
		),
	}

	typeNames := []string{"Vendor\\Intercepted", "Vendor\\Unrelated", "Vendor\\AlsoUnrelated"}
	m := interceptionRegistry(typeNames, []string{"Vendor\\Intercepted"}, classMap)

	interceptionExpect(t, m, "Vendor\\Intercepted", true, "intercepted")
	interceptionExpect(t, m, "Vendor\\Unrelated", false, "unrelated")
	interceptionExpect(t, m, "Vendor\\AlsoUnrelated", false,
		"implementing an unrelated interface must not cause interception")
}

func TestInterfacePropagationWithLeadingBackslashInImplements(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{
		"Vendor\\ActionInterface": interceptionClassInfo("Vendor\\ActionInterface", nil, false),
		"Vendor\\ConcreteAction": interceptionClassInfoWithImplements(
			"Vendor\\ConcreteAction",
			nil,
			[]string{"\\Vendor\\ActionInterface"}, // leading backslash
		),
	}

	typeNames := []string{"Vendor\\ActionInterface", "Vendor\\ConcreteAction"}
	m := interceptionRegistry(typeNames, []string{"Vendor\\ActionInterface"}, classMap)

	interceptionExpect(t, m, "Vendor\\ConcreteAction", true,
		"leading backslash in implements list must be normalized")
}

func TestInterfacePropagationClassImplementingMultipleInterfacesOneIntercepted(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{
		"Vendor\\InterceptedInterface": interceptionClassInfo("Vendor\\InterceptedInterface", nil, false),
		"Vendor\\OtherInterface":       interceptionClassInfo("Vendor\\OtherInterface", nil, false),
		"Vendor\\MultiImpl": interceptionClassInfoWithImplements(
			"Vendor\\MultiImpl",
			nil,
			[]string{"Vendor\\OtherInterface", "Vendor\\InterceptedInterface"},
		),
	}

	typeNames := []string{"Vendor\\InterceptedInterface", "Vendor\\OtherInterface", "Vendor\\MultiImpl"}
	m := interceptionRegistry(typeNames, []string{"Vendor\\InterceptedInterface"}, classMap)

	interceptionExpect(t, m, "Vendor\\MultiImpl", true, "multi impl")
	interceptionExpect(t, m, "Vendor\\OtherInterface", false, "other iface")
}
