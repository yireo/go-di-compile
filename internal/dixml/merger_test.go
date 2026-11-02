package dixml

import "testing"

func TestPreferenceLastWins(t *testing.T) {
	c1 := NewDiConfig()
	c1.Preferences["Iface"] = "Impl1"
	c2 := NewDiConfig()
	c2.Preferences["Iface"] = "Impl2"

	merged := MergeConfigs([]*DiConfig{c1, c2})
	if got := merged.Preferences["Iface"]; got != "Impl2" {
		t.Fatalf("got %q", got)
	}
}

func TestPluginsMergedByName(t *testing.T) {
	c1 := NewDiConfig()
	c1.Plugins["Foo"] = []Plugin{
		{Name: "p1", TypeName: "T1", SortOrder: 10, HasSortOrder: true},
		{Name: "p2", TypeName: "T2", SortOrder: 20, HasSortOrder: true},
	}
	c2 := NewDiConfig()
	c2.Plugins["Foo"] = []Plugin{
		{Name: "p1", TypeName: "T1Updated", SortOrder: 5, HasSortOrder: true},
		{Name: "p3", TypeName: "T3", SortOrder: 30, HasSortOrder: true},
	}

	merged := MergeConfigs([]*DiConfig{c1, c2})
	plugins := merged.Plugins["Foo"]
	if len(plugins) != 3 {
		t.Fatalf("len = %d", len(plugins))
	}
	var p1 *Plugin
	for i := range plugins {
		if plugins[i].Name == "p1" {
			p1 = &plugins[i]
		}
	}
	if p1 == nil || p1.TypeName != "T1Updated" || p1.SortOrder != 5 {
		t.Fatalf("p1 = %+v", p1)
	}
}

func TestVirtualTypeOverrideWithoutTypeKeepsPreviousBaseType(t *testing.T) {
	c1 := NewDiConfig()
	c1.VirtualTypes["AssetPreProcessorPool"] = VirtualType{
		Name:     "AssetPreProcessorPool",
		TypeName: "Magento\\Framework\\View\\Asset\\PreProcessor\\Pool",
	}
	c1.TypeConfigs["AssetPreProcessorPool"] = &TypeConfig{
		Arguments: []Argument{{Kind: ArgArray, Name: "preprocessors", Items: []Argument{{Kind: ArgArray, Name: "js", Items: []Argument{}}}}},
	}

	// Later config overrides only arguments and omits `type` attribute.
	c2 := NewDiConfig()
	c2.VirtualTypes["AssetPreProcessorPool"] = VirtualType{Name: "AssetPreProcessorPool", TypeName: ""}
	c2.TypeConfigs["AssetPreProcessorPool"] = &TypeConfig{
		Arguments: []Argument{{Kind: ArgArray, Name: "preprocessors", Items: []Argument{{Kind: ArgArray, Name: "json", Items: []Argument{}}}}},
	}

	merged := MergeConfigs([]*DiConfig{c1, c2})
	vt := merged.VirtualTypes["AssetPreProcessorPool"]
	if vt.TypeName != "Magento\\Framework\\View\\Asset\\PreProcessor\\Pool" {
		t.Fatalf("vt = %+v", vt)
	}
	// Arrays are deep-merged by item name.
	items := merged.TypeConfigs["AssetPreProcessorPool"].Arguments[0].Items
	if len(items) != 2 || items[0].Name != "js" || items[1].Name != "json" {
		t.Fatalf("items = %+v", items)
	}
	// Inputs not mutated.
	if len(c1.TypeConfigs["AssetPreProcessorPool"].Arguments[0].Items) != 1 {
		t.Fatal("input mutated")
	}
}

func TestVirtualTypeOverrideWithNonEmptyTypeReplacesPreviousBaseType(t *testing.T) {
	c1 := NewDiConfig()
	c1.VirtualTypes["FooVirtual"] = VirtualType{Name: "FooVirtual", TypeName: "BaseA"}
	c2 := NewDiConfig()
	c2.VirtualTypes["FooVirtual"] = VirtualType{Name: "FooVirtual", TypeName: "BaseB"}

	merged := MergeConfigs([]*DiConfig{c1, c2})
	if vt := merged.VirtualTypes["FooVirtual"]; vt.TypeName != "BaseB" {
		t.Fatalf("vt = %+v", vt)
	}
}

func TestApplyModuleConfigOnPrimaryReplacesArgumentValueShallow(t *testing.T) {
	primary := NewDiConfig()
	primary.TypeConfigs["Magento\\Framework\\EntityManager\\OperationPool"] = &TypeConfig{
		Arguments: []Argument{{
			Kind: ArgArray, Name: "operations",
			Items: []Argument{{
				Kind: ArgArray, Name: "default",
				Items: []Argument{{Kind: ArgString, Name: "create", Value: "Create"}},
			}},
		}},
	}

	module := NewDiConfig()
	module.TypeConfigs["Magento\\Framework\\EntityManager\\OperationPool"] = &TypeConfig{
		Arguments: []Argument{{
			Kind: ArgArray, Name: "operations",
			Items: []Argument{{
				Kind: ArgArray, Name: "Magento\\AsynchronousOperations\\Api\\Data\\OperationListInterface",
				Items: []Argument{{Kind: ArgString, Name: "create", Value: "CreateByTopic"}},
			}},
		}},
	}

	merged := ApplyModuleConfigOnPrimary(primary, module)
	tc, ok := merged.TypeConfigs["Magento\\Framework\\EntityManager\\OperationPool"]
	if !ok {
		t.Fatal("operation pool config")
	}
	var operations *Argument
	for i := range tc.Arguments {
		if tc.Arguments[i].Kind == ArgArray && tc.Arguments[i].Name == "operations" {
			operations = &tc.Arguments[i]
		}
	}
	if operations == nil {
		t.Fatal("operations argument")
	}
	var names []string
	for _, item := range operations.Items {
		if item.Kind != ArgArray {
			t.Fatalf("expected nested array item, got %+v", item)
		}
		names = append(names, item.Name)
	}
	if len(names) != 1 || names[0] != "Magento\\AsynchronousOperations\\Api\\Data\\OperationListInterface" {
		t.Fatalf("names = %v", names)
	}
}

func TestApplyModuleConfigOnPrimaryKeepsNonOverriddenArguments(t *testing.T) {
	primary := NewDiConfig()
	primary.TypeConfigs["Foo\\Type"] = &TypeConfig{Arguments: []Argument{
		{Kind: ArgString, Name: "first", Value: "one"},
		{Kind: ArgString, Name: "second", Value: "two"},
	}}
	module := NewDiConfig()
	module.TypeConfigs["Foo\\Type"] = &TypeConfig{Arguments: []Argument{
		{Kind: ArgString, Name: "second", Value: "override"},
	}}

	merged := ApplyModuleConfigOnPrimary(primary, module)
	tc := merged.TypeConfigs["Foo\\Type"]
	vals := map[string]string{}
	for _, a := range tc.Arguments {
		if a.Kind == ArgString {
			vals[a.Name] = a.Value
		}
	}
	if vals["first"] != "one" || vals["second"] != "override" {
		t.Fatalf("vals = %v", vals)
	}
}

func TestPluginDisableIsStickyAcrossLaterRedeclarations(t *testing.T) {
	c1 := NewDiConfig()
	c1.Plugins["Foo\\Bar"] = []Plugin{{Name: "p", TypeName: "Foo\\Plugin", SortOrder: 10, HasSortOrder: true}}
	// Disabled-only override (no type) flips plugin off.
	c2 := NewDiConfig()
	c2.Plugins["Foo\\Bar"] = []Plugin{{Name: "p", TypeName: "", SortOrder: 0, Disabled: true, HasDisabled: true}}
	// A later redeclaration without a disabled attribute does not re-enable
	// the plugin (Magento's DOM merge keeps the attribute).
	c3 := NewDiConfig()
	c3.Plugins["Foo\\Bar"] = []Plugin{{Name: "p", TypeName: "Foo\\Plugin\\Override", SortOrder: 20, HasSortOrder: true}}

	merged := MergeConfigs([]*DiConfig{c1, c2, c3})
	var plugin *Plugin
	for i, p := range merged.Plugins["Foo\\Bar"] {
		if p.Name == "p" {
			plugin = &merged.Plugins["Foo\\Bar"][i]
		}
	}
	if plugin == nil {
		t.Fatal("merged plugin")
	}
	if plugin.TypeName != "Foo\\Plugin\\Override" || !plugin.Disabled {
		t.Fatalf("plugin = %+v", plugin)
	}
}

// C1 regression: MergeConfigs must include ALL input configs.
func TestMergeConfigsIncludesPreferencesFromAllInputs(t *testing.T) {
	c1 := NewDiConfig()
	c1.Preferences["Iface\\A"] = "Impl\\A"
	c2 := NewDiConfig()
	c2.Preferences["Iface\\B"] = "Impl\\B"
	c3 := NewDiConfig()
	c3.Preferences["Iface\\C"] = "Impl\\C"

	merged := MergeConfigs([]*DiConfig{c1, c2, c3})
	for k, v := range map[string]string{"Iface\\A": "Impl\\A", "Iface\\B": "Impl\\B", "Iface\\C": "Impl\\C"} {
		if merged.Preferences[k] != v {
			t.Fatalf("%s preference must be present", k)
		}
	}
	if merged.PreferenceKeysLc["iface\\a"] != "Iface\\A" {
		t.Fatal("lowercase index not maintained")
	}
}

func TestMergeConfigsIncludesPluginsFromAllInputs(t *testing.T) {
	mk := func(name, typeName string) Plugin { return Plugin{Name: name, TypeName: typeName} }
	c1 := NewDiConfig()
	c1.Plugins["Owner\\A"] = []Plugin{mk("p1", "Type\\P1")}
	c2 := NewDiConfig()
	c2.Plugins["Owner\\B"] = []Plugin{mk("p2", "Type\\P2")}
	c3 := NewDiConfig()
	c3.Plugins["Owner\\C"] = []Plugin{mk("p3", "Type\\P3")}

	merged := MergeConfigs([]*DiConfig{c1, c2, c3})
	for _, owner := range []string{"Owner\\A", "Owner\\B", "Owner\\C"} {
		if _, ok := merged.Plugins[owner]; !ok {
			t.Fatalf("%s plugins must be present", owner)
		}
	}
}

func TestMergeConfigsEmptyInputProducesEmptyConfig(t *testing.T) {
	merged := MergeConfigs(nil)
	if len(merged.Preferences) != 0 || len(merged.Plugins) != 0 || len(merged.VirtualTypes) != 0 {
		t.Fatal("expected empty config")
	}
}

func TestMergeIntoTypeConfigIndex(t *testing.T) {
	dst := NewDiConfig()
	src := NewDiConfig()
	src.TypeConfigs["Foo\\Bar"] = &TypeConfig{Shared: BoolPtr(false)}
	MergeInto(dst, src)
	if dst.IsShared("foo\\bar") {
		t.Fatal("expected case-insensitive non-shared lookup")
	}
}

func TestDisabledOnlyPluginWithoutDeclarationIsKept(t *testing.T) {
	c1 := NewDiConfig()
	c1.Plugins["Foo\\Child"] = []Plugin{{Name: "inherited", Disabled: true, HasDisabled: true}}
	merged := MergeConfigs([]*DiConfig{c1})
	ps := merged.Plugins["Foo\\Child"]
	if len(ps) != 1 || !ps[0].Disabled || ps[0].TypeName != "" {
		t.Fatalf("plugins = %+v", ps)
	}
}

func TestPluginSortOrderKeptWhenRedeclaredWithoutIt(t *testing.T) {
	c1 := NewDiConfig()
	c1.Plugins["Foo"] = []Plugin{{Name: "p", TypeName: "T", SortOrder: 10, HasSortOrder: true}}
	c2 := NewDiConfig()
	c2.Plugins["Foo"] = []Plugin{{Name: "p", TypeName: "T2"}}
	merged := MergeConfigs([]*DiConfig{c1, c2})
	if p := merged.Plugins["Foo"][0]; p.SortOrder != 10 || p.TypeName != "T2" {
		t.Fatalf("plugin = %+v", p)
	}
}
