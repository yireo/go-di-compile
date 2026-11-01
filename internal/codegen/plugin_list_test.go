package codegen

import (
	"strings"
	"testing"

	"github.com/yireo/go-di-compile/internal/dixml"
	"github.com/yireo/go-di-compile/internal/phpextract"
)

func plMethod(name string) phpextract.MethodSignature {
	return phpextract.MethodSignature{Name: name}
}

func plClassInfo(fqcn string, extends *string, implements []string, methods []string) *phpextract.ClassInfo {
	name, namespace := fqcn, ""
	if idx := strings.LastIndex(fqcn, "\\"); idx >= 0 {
		name, namespace = fqcn[idx+1:], fqcn[:idx]
	}
	ms := make([]phpextract.MethodSignature, 0, len(methods))
	for _, m := range methods {
		ms = append(ms, plMethod(m))
	}
	return &phpextract.ClassInfo{
		Path:          "dummy.php",
		Namespace:     namespace,
		Name:          name,
		Fqcn:          fqcn,
		Kind:          phpextract.KindClass,
		Extends:       extends,
		Implements:    append([]string{}, implements...),
		PublicMethods: ms,
	}
}

func plPlugin(name, instance string, sortOrder int32, disabled bool) dixml.Plugin {
	return dixml.Plugin{Name: name, TypeName: instance, SortOrder: sortOrder, Disabled: disabled}
}

func plClassDefs(m map[string]*phpextract.ClassInfo) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestDisabledPluginStaysInInheritedButNotProcessed(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{
		"Foo\\Target": plClassInfo("Foo\\Target", nil, nil, []string{"run"}),
		"Foo\\Plugin": plClassInfo("Foo\\Plugin", nil, nil, []string{"beforeRun"}),
	}
	di := dixml.NewDiConfig()
	di.Plugins["Foo\\Target"] = []dixml.Plugin{plPlugin("p", "Foo\\Plugin", 10, true)}

	compiled := CompilePluginList(di, classMap, plClassDefs(classMap), true)
	inherited := compiled.Inherited["Foo\\Target"]
	if inherited == nil {
		t.Fatal("missing inherited")
	}
	if len(*inherited) != 1 {
		t.Fatalf("len = %d", len(*inherited))
	}
	if !(*inherited)[0].Disabled {
		t.Fatal("expected disabled")
	}
	if len(compiled.Processed) != 0 {
		t.Fatalf("processed not empty: %v", compiled.Processed)
	}
}

func TestAroundChainCurrentKeyProgression(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{
		"Foo\\Target": plClassInfo("Foo\\Target", nil, nil, []string{"run"}),
		"Foo\\Around": plClassInfo("Foo\\Around", nil, nil, []string{"aroundRun"}),
		"Foo\\Before": plClassInfo("Foo\\Before", nil, nil, []string{"beforeRun"}),
	}
	di := dixml.NewDiConfig()
	di.Plugins["Foo\\Target"] = []dixml.Plugin{
		plPlugin("around_p", "Foo\\Around", 10, false),
		plPlugin("before_p", "Foo\\Before", 20, false),
	}

	compiled := CompilePluginList(di, classMap, plClassDefs(classMap), true)

	selfKey, ok := compiled.Processed["Foo\\Target_run___self"]
	if !ok {
		t.Fatal("missing self key")
	}
	if selfKey.Around == nil || *selfKey.Around != "around_p" {
		t.Fatalf("around = %v", selfKey.Around)
	}

	aroundKey, ok := compiled.Processed["Foo\\Target_run_around_p"]
	if !ok {
		t.Fatal("missing around key")
	}
	if len(aroundKey.Before) != 1 || aroundKey.Before[0] != "before_p" {
		t.Fatalf("before = %v", aroundKey.Before)
	}
}

func TestParentPluginsInheritIntoChild(t *testing.T) {
	parent := "Foo\\Parent"
	classMap := map[string]*phpextract.ClassInfo{
		"Foo\\Parent": plClassInfo("Foo\\Parent", nil, nil, []string{"run"}),
		"Foo\\Child":  plClassInfo("Foo\\Child", &parent, nil, []string{"childOnly"}),
		"Foo\\Plugin": plClassInfo("Foo\\Plugin", nil, nil, []string{"beforeRun"}),
	}
	di := dixml.NewDiConfig()
	di.Plugins["Foo\\Parent"] = []dixml.Plugin{plPlugin("parent_plugin", "Foo\\Plugin", 10, false)}

	compiled := CompilePluginList(di, classMap, plClassDefs(classMap), true)
	childPlugins := compiled.Inherited["Foo\\Child"]
	if childPlugins == nil {
		t.Fatal("child should inherit plugins")
	}
	if len(*childPlugins) != 1 {
		t.Fatalf("len = %d", len(*childPlugins))
	}
	if (*childPlugins)[0].Name != "parent_plugin" {
		t.Fatalf("name = %q", (*childPlugins)[0].Name)
	}
	if _, ok := compiled.Processed["Foo\\Child_run___self"]; !ok {
		t.Fatal("missing Foo\\Child_run___self")
	}
}

func TestPhpSerializationSections(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{
		"Foo\\Target": plClassInfo("Foo\\Target", nil, nil, []string{"run"}),
		"Foo\\Plugin": plClassInfo("Foo\\Plugin", nil, nil, []string{"beforeRun"}),
	}
	di := dixml.NewDiConfig()
	di.Plugins["Foo\\Target"] = []dixml.Plugin{plPlugin("p", "Foo\\Plugin", 10, false)}

	out := GeneratePluginListPhp(di, classMap, plClassDefs(classMap))
	if !strings.HasPrefix(out, "<?php return array (\n") {
		t.Fatalf("bad prefix: %q", out)
	}
	metaAssertContains(t, out, "  0 => ")
	metaAssertContains(t, out, "  1 => ")
	metaAssertContains(t, out, "  2 => ")
	metaAssertContains(t, out, "'Foo\\\\Target_run___self'")
	if !strings.HasSuffix(out, ");\n") {
		t.Fatalf("bad suffix: %q", out)
	}

	want := "<?php return array (\n" +
		"  0 => \n  array (\n" +
		"    'Foo\\\\Target' => \n    array (\n" +
		"      'p' => \n      array (\n        'sortOrder' => 10,\n        'instance' => 'Foo\\\\Plugin',\n      ),\n" +
		"    ),\n  ),\n" +
		"  1 => \n  array (\n" +
		"    'Foo\\\\Plugin' => NULL,\n" +
		"    'Foo\\\\Target' => \n    array (\n" +
		"      'p' => \n      array (\n        'sortOrder' => 10,\n        'instance' => 'Foo\\\\Plugin',\n      ),\n" +
		"    ),\n  ),\n" +
		"  2 => \n  array (\n" +
		"    'Foo\\\\Target_run___self' => \n    array (\n" +
		"      1 => \n      array (\n        0 => 'p',\n      ),\n" +
		"    ),\n  ),\n" +
		");\n"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}
