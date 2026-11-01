package compiler

import (
	"testing"

	"github.com/yireo/go-di-compile/internal/codegen"
	"github.com/yireo/go-di-compile/internal/dixml"
	"github.com/yireo/go-di-compile/internal/phpextract"
	"github.com/yireo/go-di-compile/internal/resolver"
)

func fpTestClassInfo(fqcn string) *phpextract.ClassInfo {
	namespace, name := "", fqcn
	for i := len(fqcn) - 1; i >= 0; i-- {
		if fqcn[i] == '\\' {
			namespace, name = fqcn[:i], fqcn[i+1:]
			break
		}
	}
	return &phpextract.ClassInfo{
		Path:      "__test__.php",
		Namespace: namespace,
		Name:      name,
		Fqcn:      fqcn,
		Kind:      phpextract.KindClass,
	}
}

func fpTestCompute(classMap map[string]*phpextract.ClassInfo, diConfig *dixml.DiConfig) [8]byte {
	return computePhase7Fp(
		classMap,
		diConfig,
		[]resolver.InterceptorSpec{},
		[]resolver.FactorySpec{},
		[]resolver.ProxySpec{},
		[]SearchResultsSpec{},
		[]ProxyDeferredSpec{},
		[]codegen.ExtensionSpec{},
		map[string]ResolvedConstValue{},
		[]string{},
	)
}

func TestPhase7FingerprintChangesWhenPublicPluginMethodChanges(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{}
	pluginInfo := fpTestClassInfo("Vendor\\Module\\Plugin")
	pluginInfo.PublicMethods = []phpextract.MethodSignature{{
		Name:   "beforeSave",
		Params: []phpextract.MethodParam{},
	}}
	cp := *pluginInfo
	cp.PublicMethods = append([]phpextract.MethodSignature(nil), pluginInfo.PublicMethods...)
	classMap[pluginInfo.Fqcn] = &cp

	diConfig := dixml.NewDiConfig()
	before := fpTestCompute(classMap, diConfig)

	pluginInfo.PublicMethods[0].Name = "afterSave"
	classMap[pluginInfo.Fqcn] = pluginInfo
	after := fpTestCompute(classMap, diConfig)

	if before == after {
		t.Fatalf("fingerprint did not change: %x", before)
	}
}

func TestPhase7FingerprintIsStable(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{
		"A\\B": fpTestClassInfo("A\\B"),
		"C\\D": fpTestClassInfo("C\\D"),
	}
	diConfig := dixml.NewDiConfig()
	diConfig.Preferences["X"] = "Y"
	if fpTestCompute(classMap, diConfig) != fpTestCompute(classMap, diConfig) {
		t.Fatal("fingerprint is not deterministic")
	}
}
