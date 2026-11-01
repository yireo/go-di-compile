package resolver

import (
	"reflect"
	"strings"
	"testing"

	"github.com/yireo/go-di-compile/internal/dixml"
	"github.com/yireo/go-di-compile/internal/phpextract"
)

func interceptorMakeClass(fqcn string, isFinal bool) *phpextract.ClassInfo {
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
		IsFinal:   isFinal,
	}
}

func interceptorMakePlugin(name, typeName string, sortOrder int32, disabled bool) dixml.Plugin {
	return dixml.Plugin{Name: name, TypeName: typeName, SortOrder: sortOrder, Disabled: disabled}
}

func interceptorMakeMethod(name string, isStatic bool) phpextract.MethodSignature {
	return phpextract.MethodSignature{Name: name, IsStatic: isStatic}
}

func interceptorSpecFqcns(specs []InterceptorSpec) map[string]bool {
	out := map[string]bool{}
	for _, s := range specs {
		out[s.Fqcn] = true
	}
	return out
}

func interceptorMethodNames(methods []phpextract.MethodSignature) []string {
	out := []string{}
	for _, m := range methods {
		out = append(out, m.Name)
	}
	return out
}

func TestDetectsClassWithPlugin(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{"Foo\\Bar": interceptorMakeClass("Foo\\Bar", false)}
	di := dixml.NewDiConfig()
	di.Plugins["Foo\\Bar"] = []dixml.Plugin{interceptorMakePlugin("my_plugin", "Foo\\Plugin", 10, false)}
	specs := DetectInterceptors(classMap, di)
	if len(specs) != 1 || specs[0].Fqcn != "Foo\\Bar" || len(specs[0].Plugins) != 1 {
		t.Fatalf("got %+v", specs)
	}
}

func TestSkipsFinalClass(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{"Foo\\Final": interceptorMakeClass("Foo\\Final", true)}
	di := dixml.NewDiConfig()
	di.Plugins["Foo\\Final"] = []dixml.Plugin{interceptorMakePlugin("p", "Foo\\P", 0, false)}
	if specs := DetectInterceptors(classMap, di); len(specs) != 0 {
		t.Fatalf("expected empty, got %+v", specs)
	}
}

func TestSkipsDisabledPlugins(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{"Foo\\Bar": interceptorMakeClass("Foo\\Bar", false)}
	di := dixml.NewDiConfig()
	di.Plugins["Foo\\Bar"] = []dixml.Plugin{interceptorMakePlugin("p", "Foo\\P", 0, true)}
	if specs := DetectInterceptors(classMap, di); len(specs) != 0 {
		t.Fatalf("expected empty, got %+v", specs)
	}
}

func TestChildClassInheritsInterceptor(t *testing.T) {
	// Parent has a plugin, child extends parent → child also needs interceptor.
	parent := interceptorMakeClass("Foo\\Parent", false)
	child := interceptorMakeClass("Foo\\Child", false)
	child.Extends = phpextract.StrPtr("Foo\\Parent")
	classMap := map[string]*phpextract.ClassInfo{"Foo\\Parent": parent, "Foo\\Child": child}

	di := dixml.NewDiConfig()
	di.Plugins["Foo\\Parent"] = []dixml.Plugin{interceptorMakePlugin("p", "Foo\\P", 10, false)}
	fqcns := interceptorSpecFqcns(DetectInterceptors(classMap, di))
	if !fqcns["Foo\\Parent"] || !fqcns["Foo\\Child"] {
		t.Fatalf("got %v", fqcns)
	}
}

func TestFinalChildNotInherited(t *testing.T) {
	// Parent has a plugin, child is final → child must not get an interceptor.
	parent := interceptorMakeClass("Foo\\Parent", false)
	child := interceptorMakeClass("Foo\\Child", true)
	child.Extends = phpextract.StrPtr("Foo\\Parent")
	classMap := map[string]*phpextract.ClassInfo{"Foo\\Parent": parent, "Foo\\Child": child}

	di := dixml.NewDiConfig()
	di.Plugins["Foo\\Parent"] = []dixml.Plugin{interceptorMakePlugin("p", "Foo\\P", 10, false)}
	fqcns := interceptorSpecFqcns(DetectInterceptors(classMap, di))
	if !fqcns["Foo\\Parent"] || fqcns["Foo\\Child"] {
		t.Fatalf("got %v", fqcns)
	}
}

func TestPluginSortOrder(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{"Foo\\Bar": interceptorMakeClass("Foo\\Bar", false)}
	di := dixml.NewDiConfig()
	di.Plugins["Foo\\Bar"] = []dixml.Plugin{
		interceptorMakePlugin("b", "B", 20, false),
		interceptorMakePlugin("a", "A", 10, false),
	}
	specs := DetectInterceptors(classMap, di)
	if specs[0].Plugins[0].Name != "a" || specs[0].Plugins[1].Name != "b" {
		t.Fatalf("got %+v", specs[0].Plugins)
	}
}

func TestMethodsFilteredByPluginMethodListAndSkipRules(t *testing.T) {
	target := interceptorMakeClass("Foo\\Bar", false)
	target.PublicMethods = []phpextract.MethodSignature{
		interceptorMakeMethod("run", false),
		interceptorMakeMethod("__sleep", false),
		interceptorMakeMethod("_resetState", false),
		interceptorMakeMethod("staticMethod", true),
	}
	plugin := interceptorMakeClass("Foo\\Plugin", false)
	plugin.PublicMethods = []phpextract.MethodSignature{
		interceptorMakeMethod("beforeRun", false),
		interceptorMakeMethod("aroundRun", false),
		interceptorMakeMethod("afterRun", false),
		interceptorMakeMethod("beforeStaticMethod", false),
	}
	classMap := map[string]*phpextract.ClassInfo{"Foo\\Bar": target, "Foo\\Plugin": plugin}

	di := dixml.NewDiConfig()
	di.Plugins["Foo\\Bar"] = []dixml.Plugin{interceptorMakePlugin("p", "Foo\\Plugin", 10, false)}

	specs := DetectInterceptors(classMap, di)
	if len(specs) != 1 {
		t.Fatalf("len = %d", len(specs))
	}
	if got := interceptorMethodNames(specs[0].PublicMethods); !reflect.DeepEqual(got, []string{"run"}) {
		t.Fatalf("got %v", got)
	}
}

func TestUnresolvedPluginClassFallsBackToDeclaredMethodsOnly(t *testing.T) {
	base := interceptorMakeClass("Foo\\Base", false)
	base.PublicMethods = []phpextract.MethodSignature{interceptorMakeMethod("baseMethod", false)}
	target := interceptorMakeClass("Foo\\Bar", false)
	target.Extends = phpextract.StrPtr("Foo\\Base")
	target.PublicMethods = []phpextract.MethodSignature{interceptorMakeMethod("run", false)}
	classMap := map[string]*phpextract.ClassInfo{"Foo\\Base": base, "Foo\\Bar": target}

	di := dixml.NewDiConfig()
	di.Plugins["Foo\\Bar"] = []dixml.Plugin{interceptorMakePlugin("p", "Foo\\MissingPluginClass", 10, false)}

	specs := DetectInterceptors(classMap, di)
	if len(specs) != 1 {
		t.Fatalf("len = %d", len(specs))
	}
	if got := interceptorMethodNames(specs[0].PublicMethods); !reflect.DeepEqual(got, []string{"run"}) {
		t.Fatalf("got %v", got)
	}
}

func TestInheritedInterceptorUsesAncestorPluginMethodSurface(t *testing.T) {
	parent := interceptorMakeClass("Foo\\Parent", false)
	parent.PublicMethods = []phpextract.MethodSignature{interceptorMakeMethod("getForm", false)}
	child := interceptorMakeClass("Foo\\Child", false)
	child.Extends = phpextract.StrPtr("Foo\\Parent")
	child.PublicMethods = []phpextract.MethodSignature{
		interceptorMakeMethod("getSupportTopics", false),
		interceptorMakeMethod("getIssuesTopics", false),
	}
	plugin := interceptorMakeClass("Foo\\Plugin", false)
	plugin.PublicMethods = []phpextract.MethodSignature{interceptorMakeMethod("afterGetForm", false)}
	classMap := map[string]*phpextract.ClassInfo{
		"Foo\\Parent": parent,
		"Foo\\Child":  child,
		"Foo\\Plugin": plugin,
	}

	di := dixml.NewDiConfig()
	di.Plugins["Foo\\Parent"] = []dixml.Plugin{interceptorMakePlugin("p", "Foo\\Plugin", 10, false)}

	specs := DetectInterceptors(classMap, di)
	var childSpec *InterceptorSpec
	for i := range specs {
		if specs[i].Fqcn == "Foo\\Child" {
			childSpec = &specs[i]
		}
	}
	if childSpec == nil {
		t.Fatal("child interceptor")
	}
	if got := interceptorMethodNames(childSpec.PublicMethods); !reflect.DeepEqual(got, []string{"getForm"}) {
		t.Fatalf("got %v", got)
	}
}
