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

func TestInterfacesDoNotInheritParentInterfacePlugins(t *testing.T) {
	// Relations\Runtime::getParents() returns nothing for interfaces, so an
	// interface only gets its own plugins. A class implementing the child
	// interface still inherits the parent interface's plugins via
	// class_implements().
	parent := plClassInfo("Foo\\ParentIface", nil, nil, []string{"execute"})
	parent.Kind = phpextract.KindInterface
	childExt := "Foo\\ParentIface"
	child := plClassInfo("Foo\\ChildIface", &childExt, nil, []string{"execute"})
	child.Kind = phpextract.KindInterface
	classMap := map[string]*phpextract.ClassInfo{
		"Foo\\ParentIface": parent,
		"Foo\\ChildIface":  child,
		"Foo\\Action":      plClassInfo("Foo\\Action", nil, []string{"Foo\\ChildIface"}, []string{"execute"}),
		"Foo\\Plugin":      plClassInfo("Foo\\Plugin", nil, nil, []string{"beforeExecute"}),
	}
	di := dixml.NewDiConfig()
	di.Plugins["Foo\\ParentIface"] = []dixml.Plugin{plPlugin("p", "Foo\\Plugin", 0, false)}

	compiled := CompilePluginList(di, classMap, []string{"Foo\\ChildIface", "Foo\\Action"}, true)
	if v, ok := compiled.Inherited["Foo\\ChildIface"]; !ok || v != nil {
		t.Fatalf("child interface: want NULL inherited, got %v (present=%v)", v, ok)
	}
	if v := compiled.Inherited["Foo\\Action"]; v == nil || len(*v) != 1 {
		t.Fatalf("class should inherit the parent interface plugin, got %v", v)
	}
}

func TestDisabledOnlyReferenceDisablesInheritedPlugin(t *testing.T) {
	// adminhtml: <type name="Action"><plugin name="storeCheck" disabled="true"/></type>
	// while storeCheck is declared on the interface the action implements.
	iface := plClassInfo("Foo\\ActionInterface", nil, nil, []string{"execute"})
	iface.Kind = phpextract.KindInterface
	actionExt := "Foo\\Action"
	classMap := map[string]*phpextract.ClassInfo{
		"Foo\\ActionInterface": iface,
		"Foo\\Action":          plClassInfo("Foo\\Action", nil, []string{"Foo\\ActionInterface"}, []string{"execute"}),
		"Foo\\AdminAction":     plClassInfo("Foo\\AdminAction", &actionExt, nil, []string{"execute"}),
		"Foo\\StoreCheck":      plClassInfo("Foo\\StoreCheck", nil, nil, []string{"beforeExecute"}),
	}
	di := dixml.NewDiConfig()
	di.Plugins["Foo\\ActionInterface"] = []dixml.Plugin{{Name: "storeCheck", TypeName: "Foo\\StoreCheck"}}
	di.Plugins["Foo\\Action"] = []dixml.Plugin{{Name: "storeCheck", Disabled: true, HasDisabled: true}}

	compiled := CompilePluginList(di, classMap, nil, true)
	if got := compiled.PluginData["Foo\\Action"]; len(got) != 1 || !got[0].Disabled || got[0].Instance != "" {
		t.Fatalf("pluginData = %+v", got)
	}
	for _, key := range []string{"Foo\\Action_execute___self", "Foo\\AdminAction_execute___self"} {
		if p := compiled.Processed[key]; p != nil && len(p.Before) > 0 {
			t.Fatalf("%s still runs %v", key, p.Before)
		}
	}
	php := SerializePluginListPhp(compiled)
	if !strings.Contains(php, "'storeCheck' => \n      array (\n        'sortOrder' => 0,\n        'disabled' => true,\n      ),") {
		t.Fatalf("disabled-only entry not serialized like Magento:\n%s", php)
	}
}

func TestEqualSortOrderKeepsDeclarationOrder(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{
		"Foo\\Target": plClassInfo("Foo\\Target", nil, nil, []string{"save"}),
		"Foo\\Zeta":   plClassInfo("Foo\\Zeta", nil, nil, []string{"afterSave"}),
		"Foo\\Alpha":  plClassInfo("Foo\\Alpha", nil, nil, []string{"afterSave"}),
	}
	di := dixml.NewDiConfig()
	di.Plugins["Foo\\Target"] = []dixml.Plugin{
		{Name: "zeta", TypeName: "Foo\\Zeta"},
		{Name: "alpha", TypeName: "Foo\\Alpha"},
	}
	compiled := CompilePluginList(di, classMap, nil, true)
	got := compiled.Processed["Foo\\Target_save___self"].After
	if len(got) != 2 || got[0] != "zeta" || got[1] != "alpha" {
		t.Fatalf("after = %v, want declaration order [zeta alpha]", got)
	}
}
