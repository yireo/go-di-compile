package resolver

import (
	"strings"
	"testing"

	"github.com/yireo/go-di-compile/internal/dixml"
	"github.com/yireo/go-di-compile/internal/phpextract"
)

func argsSplitFqcn(fqcn string) (name, ns string) {
	if i := strings.LastIndex(fqcn, "\\"); i >= 0 {
		return fqcn[i+1:], fqcn[:i]
	}
	return fqcn, ""
}

type argsParamSpec struct {
	name string
	hint *string
}

func argsMakeClass(fqcn string, params []argsParamSpec) *phpextract.ClassInfo {
	ps := make([]phpextract.ConstructorParam, 0, len(params))
	for _, p := range params {
		prim := false
		if p.hint != nil {
			switch *p.hint {
			case "string", "int", "bool", "float":
				prim = true
			}
		}
		ps = append(ps, phpextract.ConstructorParam{
			Name:        p.name,
			TypeHint:    p.hint,
			IsPrimitive: prim,
		})
	}
	return argsMakeClassWithConstructor(fqcn, ps)
}

func argsMakeClassWithConstructor(fqcn string, params []phpextract.ConstructorParam) *phpextract.ClassInfo {
	name, ns := argsSplitFqcn(fqcn)
	return &phpextract.ClassInfo{
		Path:        "dummy.php",
		Namespace:   ns,
		Name:        name,
		Fqcn:        fqcn,
		Kind:        phpextract.KindClass,
		Constructor: &phpextract.Constructor{Params: params},
	}
}

func argsSp(s string) *string { return &s }

func argsPreprocessorPoolFixture() (map[string]*phpextract.ClassInfo, *dixml.DiConfig) {
	classMap := map[string]*phpextract.ClassInfo{}
	classMap["Magento\\Framework\\View\\Asset\\PreProcessor\\Pool"] = argsMakeClassWithConstructor(
		"Magento\\Framework\\View\\Asset\\PreProcessor\\Pool",
		[]phpextract.ConstructorParam{
			{Name: "objectManager", TypeHint: argsSp("Magento\\Framework\\ObjectManagerInterface")},
			{Name: "sorter", TypeHint: argsSp("Magento\\Framework\\View\\Asset\\PreProcessor\\Helper\\SortInterface")},
			{Name: "defaultPreprocessor"},
			{Name: "preprocessors", TypeHint: argsSp("array"), IsOptional: true, DefaultValue: argsSp("[]"), IsPrimitive: true},
		},
	)

	di := dixml.NewDiConfig()
	di.VirtualTypes["AssetPreProcessorPool"] = dixml.VirtualType{
		Name:     "AssetPreProcessorPool",
		TypeName: "Magento\\Framework\\View\\Asset\\PreProcessor\\Pool",
	}
	di.TypeConfigs["Magento\\Framework\\View\\Asset\\PreProcessor\\Pool"] = &dixml.TypeConfig{
		Arguments: []dixml.Argument{{
			Kind:  dixml.ArgString,
			Name:  "defaultPreprocessor",
			Value: "Magento\\Framework\\View\\Asset\\PreProcessor\\Passthrough",
		}},
	}
	di.TypeConfigs["AssetPreProcessorPool"] = &dixml.TypeConfig{
		Arguments: []dixml.Argument{{
			Kind: dixml.ArgArray,
			Name: "preprocessors",
			Items: []dixml.Argument{{
				Kind: dixml.ArgString, Name: "less", Value: "custom",
			}},
		}},
	}
	return classMap, di
}

func argsIsShared(v ResolvedArgValue, fqcn string) bool {
	return v.Kind == RSharedInstance && v.Instance == fqcn
}

func argsIsScalarString(v ResolvedArgValue, s string) bool {
	return v.Kind == RScalar && v.Scalar.Kind == ScalarString && v.Scalar.Str == s
}

func argsIsArrString(v ResolvedArrayValue, s string) bool {
	return v.Kind == RArrScalar && v.Scalar.Kind == ScalarString && v.Scalar.Str == s
}

func argsByName(args []ResolvedArg) map[string]ResolvedArgValue {
	m := map[string]ResolvedArgValue{}
	for _, a := range args {
		m[a.Name] = a.Resolved
	}
	return m
}

func argsItemsByName(items []ResolvedArrayItem) map[string]ResolvedArrayValue {
	m := map[string]ResolvedArrayValue{}
	for _, i := range items {
		m[i.Name] = i.Value
	}
	return m
}

func argsFindArg(t *testing.T, args []ResolvedArg, name string) ResolvedArg {
	t.Helper()
	for _, a := range args {
		if a.Name == name {
			return a
		}
	}
	t.Fatalf("%s arg not found", name)
	return ResolvedArg{}
}

func argsSingleParamClass(hint *string) map[string]*phpextract.ClassInfo {
	return map[string]*phpextract.ClassInfo{
		"App\\Service": argsMakeClass("App\\Service", []argsParamSpec{{"dep", hint}}),
	}
}

func TestResolvesObjectParamAsSharedInstance(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{
		"App\\Service": argsMakeClass("App\\Service", []argsParamSpec{{"logger", argsSp("App\\Logger")}}),
	}
	m := ResolveAllArguments(classMap, dixml.NewDiConfig(), map[string]string{})
	args := m["App\\Service"]
	if len(args) != 1 {
		t.Fatalf("len = %d", len(args))
	}
	if !argsIsShared(args[0].Resolved, "App\\Logger") {
		t.Fatalf("got %+v", args[0].Resolved)
	}
}

func TestDiXmlStringOverride(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{
		"App\\Service": argsMakeClass("App\\Service", []argsParamSpec{{"label", argsSp("string")}}),
	}
	di := dixml.NewDiConfig()
	di.TypeConfigs["App\\Service"] = &dixml.TypeConfig{
		Arguments: []dixml.Argument{{Kind: dixml.ArgString, Name: "label", Value: "Hello World"}},
	}
	m := ResolveAllArguments(classMap, di, map[string]string{})
	if !argsIsScalarString(m["App\\Service"][0].Resolved, "Hello World") {
		t.Fatalf("got %+v", m["App\\Service"][0].Resolved)
	}
}

func TestNullForNoTypeHint(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{
		"App\\Service": argsMakeClass("App\\Service", []argsParamSpec{{"options", nil}}),
	}
	m := ResolveAllArguments(classMap, dixml.NewDiConfig(), map[string]string{})
	if m["App\\Service"][0].Resolved.Kind != RNull {
		t.Fatalf("got %+v", m["App\\Service"][0].Resolved)
	}
}

func TestTypeHintVariants(t *testing.T) {
	cases := []struct {
		name string
		hint string
		want string // "" means Null
	}{
		{"nullable_object_type_hint_normalized", "?App\\Dep", "App\\Dep"},
		{"union_with_primitive_uses_class_arm", "string|App\\Dep", "App\\Dep"},
		{"union_without_class_resolves_null", "string|null", ""},
		{"object_type_hint_matches_magento_namespace_resolution_limit", "object", "App\\object"},
		{"iterable_type_hint_matches_magento_namespace_resolution_limit", "iterable", "App\\iterable"},
		{"mixed_type_hint_stays_supported_scalar_limit", "mixed", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := ResolveAllArguments(argsSingleParamClass(argsSp(c.hint)), dixml.NewDiConfig(), map[string]string{})
			got := m["App\\Service"][0].Resolved
			if c.want == "" {
				if got.Kind != RNull {
					t.Fatalf("got %+v", got)
				}
			} else if !argsIsShared(got, c.want) {
				t.Fatalf("got %+v", got)
			}
		})
	}
}

func TestNonObjectParamWithObjectDiValueSerializesAsVInstanceShape(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{
		"App\\Method": argsMakeClass("App\\Method", []argsParamSpec{{"formBlockType", nil}}),
	}
	di := dixml.NewDiConfig()
	di.TypeConfigs["App\\Method"] = &dixml.TypeConfig{
		Arguments: []dixml.Argument{{Kind: dixml.ArgObject, Name: "formBlockType", Value: "Magento\\Payment\\Block\\Form"}},
	}
	m := ResolveAllArguments(classMap, di, map[string]string{})
	got := m["App\\Method"][0].Resolved
	if !(got.Kind == RPlainArray && len(got.PlainArray) == 1 && got.PlainArray[0].Name == "instance" &&
		argsIsArrString(got.PlainArray[0].Value, "Magento\\Payment\\Block\\Form")) {
		t.Fatalf("got %+v", got)
	}
}

func argsCsrfFixture(withPreference bool) (map[string]*phpextract.ClassInfo, *dixml.DiConfig) {
	classMap := map[string]*phpextract.ClassInfo{
		"App\\RequestValidator": argsMakeClass("App\\RequestValidator", []argsParamSpec{{"validators", argsSp("array")}}),
	}
	di := dixml.NewDiConfig()
	di.VirtualTypes["CsrfRequestValidator"] = dixml.VirtualType{
		Name:     "CsrfRequestValidator",
		TypeName: "Magento\\Framework\\App\\Request\\CsrfValidator",
	}
	if withPreference {
		di.Preferences["CsrfRequestValidator"] = "Magento\\Backend\\App\\Request\\BackendValidator"
	}
	di.TypeConfigs["App\\RequestValidator"] = &dixml.TypeConfig{
		Arguments: []dixml.Argument{{
			Kind: dixml.ArgArray,
			Name: "validators",
			Items: []dixml.Argument{{
				Kind: dixml.ArgObject, Name: "csrf_validator", Value: "CsrfRequestValidator",
			}},
		}},
	}
	if withPreference {
		di.RefreshLookupIndexes()
	}
	return classMap, di
}

func TestVirtualTypeObjectItemHonorsExplicitPreference(t *testing.T) {
	classMap, di := argsCsrfFixture(true)
	m := ResolveAllArguments(classMap, di, map[string]string{})
	validators := argsFindArg(t, m["App\\RequestValidator"], "validators")
	if validators.Resolved.Kind != RArray {
		t.Fatalf("expected configured array, got %+v", validators.Resolved)
	}
	byName := argsByName(validators.Resolved.Array)
	if !argsIsShared(byName["csrf_validator"], "Magento\\Backend\\App\\Request\\BackendValidator") {
		t.Fatalf("got %+v", byName["csrf_validator"])
	}
}

func TestVirtualTypeObjectItemWithoutExplicitPreferenceKeepsAlias(t *testing.T) {
	classMap, di := argsCsrfFixture(false)
	m := ResolveAllArguments(classMap, di, map[string]string{})
	validators := argsFindArg(t, m["App\\RequestValidator"], "validators")
	if validators.Resolved.Kind != RArray {
		t.Fatalf("expected configured array, got %+v", validators.Resolved)
	}
	byName := argsByName(validators.Resolved.Array)
	if !argsIsShared(byName["csrf_validator"], "CsrfRequestValidator") {
		t.Fatalf("got %+v", byName["csrf_validator"])
	}
}

func TestNamedVirtualTypeInheritsBaseConstructorAndVirtualOverrides(t *testing.T) {
	classMap, di := argsPreprocessorPoolFixture()
	m := ResolveAllArgumentsForNamedTypes([]string{"AssetPreProcessorPool"}, classMap, map[string]struct{}{}, di, map[string]string{})
	byName := argsByName(m["AssetPreProcessorPool"])

	if !argsIsShared(byName["objectManager"], "Magento\\Framework\\ObjectManagerInterface") {
		t.Fatalf("objectManager: %+v", byName["objectManager"])
	}
	if !argsIsShared(byName["sorter"], "Magento\\Framework\\View\\Asset\\PreProcessor\\Helper\\SortInterface") {
		t.Fatalf("sorter: %+v", byName["sorter"])
	}
	if !argsIsScalarString(byName["defaultPreprocessor"], "Magento\\Framework\\View\\Asset\\PreProcessor\\Passthrough") {
		t.Fatalf("defaultPreprocessor: %+v", byName["defaultPreprocessor"])
	}
	pp := byName["preprocessors"]
	if !(pp.Kind == RPlainArray && len(pp.PlainArray) == 1 && pp.PlainArray[0].Name == "less" &&
		argsIsArrString(pp.PlainArray[0].Value, "custom")) {
		t.Fatalf("preprocessors: %+v", pp)
	}
}

func TestNamedVirtualTypeResolutionNormalizesLeadingBackslash(t *testing.T) {
	classMap, di := argsPreprocessorPoolFixture()
	m := ResolveAllArgumentsForNamedTypes([]string{"\\AssetPreProcessorPool"}, classMap, map[string]struct{}{}, di, map[string]string{})
	args, ok := m["\\AssetPreProcessorPool"]
	if !ok {
		t.Fatal("resolved args missing")
	}
	byName := argsByName(args)
	if _, ok := byName["objectManager"]; !ok {
		t.Fatal("objectManager missing")
	}
	if _, ok := byName["sorter"]; !ok {
		t.Fatal("sorter missing")
	}
}

func TestInitParameterWithoutConstructorDefaultSetsGlobalArgRefWithoutDefault(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{
		"App\\Service": argsMakeClass("App\\Service", []argsParamSpec{{"mode", nil}}),
	}
	di := dixml.NewDiConfig()
	di.TypeConfigs["App\\Service"] = &dixml.TypeConfig{
		Arguments: []dixml.Argument{{Kind: dixml.ArgInit, Name: "mode", Value: "App\\State::MODE"}},
	}
	constMap := map[string]string{"App\\State::MODE": "MAGE_MODE"}
	m := ResolveAllArguments(classMap, di, constMap)
	got := m["App\\Service"][0].Resolved
	if !(got.Kind == RGlobalArgRef && got.ArgName == "MAGE_MODE" && got.Default == nil) {
		t.Fatalf("got %+v", got)
	}
}

func TestInterfaceArgumentsMergeIntoConcreteWithRecursiveArrayMerge(t *testing.T) {
	commandList := argsMakeClass("Magento\\Framework\\Console\\CommandList", []argsParamSpec{{"commands", argsSp("array")}})
	commandList.Implements = []string{"Magento\\Framework\\Console\\CommandListInterface"}
	classMap := map[string]*phpextract.ClassInfo{commandList.Fqcn: commandList}

	obj := func(name, value string) dixml.Argument {
		return dixml.Argument{Kind: dixml.ArgObject, Name: name, Value: value}
	}
	di := dixml.NewDiConfig()
	di.TypeConfigs["Magento\\Framework\\Console\\CommandListInterface"] = &dixml.TypeConfig{
		Arguments: []dixml.Argument{{
			Kind: dixml.ArgArray, Name: "commands",
			Items: []dixml.Argument{obj("core", "Vendor\\Core\\Command"), obj("override_me", "Vendor\\Legacy\\Command")},
		}},
	}
	di.TypeConfigs["Magento\\Framework\\Console\\CommandList"] = &dixml.TypeConfig{
		Arguments: []dixml.Argument{{
			Kind: dixml.ArgArray, Name: "commands",
			Items: []dixml.Argument{obj("local", "Vendor\\Local\\Command"), obj("override_me", "Vendor\\New\\Command")},
		}},
	}

	resolved := ResolveAllArguments(classMap, di, map[string]string{})
	args, ok := resolved["Magento\\Framework\\Console\\CommandList"]
	if !ok {
		t.Fatal("resolved arguments missing")
	}
	commands := argsFindArg(t, args, "commands")
	if commands.Resolved.Kind != RArray {
		t.Fatalf("expected configured array for commands, got %+v", commands.Resolved)
	}
	byName := argsByName(commands.Resolved.Array)
	if len(byName) != 3 {
		t.Fatalf("len = %d", len(byName))
	}
	if !argsIsShared(byName["core"], "Vendor\\Core\\Command") {
		t.Fatalf("core: %+v", byName["core"])
	}
	if !argsIsShared(byName["local"], "Vendor\\Local\\Command") {
		t.Fatalf("local: %+v", byName["local"])
	}
	if !argsIsShared(byName["override_me"], "Vendor\\New\\Command") {
		t.Fatalf("override_me: %+v", byName["override_me"])
	}
	// The source TypeConfig must not be mutated by merging.
	if n := len(di.TypeConfigs["Magento\\Framework\\Console\\CommandListInterface"].Arguments[0].Items); n != 2 {
		t.Fatalf("source config mutated: %d items", n)
	}
}

func TestVirtualTypeArrayArgumentMergesParentSourcesWithoutDroppingEntries(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{
		"Magento\\Framework\\App\\Config\\ConfigSourceAggregated": argsMakeClass(
			"Magento\\Framework\\App\\Config\\ConfigSourceAggregated",
			[]argsParamSpec{{"sources", argsSp("array")}},
		),
	}
	entry := func(name, source, order string) dixml.Argument {
		return dixml.Argument{Kind: dixml.ArgArray, Name: name, Items: []dixml.Argument{
			{Kind: dixml.ArgObject, Name: "source", Value: source},
			{Kind: dixml.ArgString, Name: "sortOrder", Value: order},
		}}
	}
	di := dixml.NewDiConfig()
	di.VirtualTypes["systemConfigSnapshotSourceAggregated"] = dixml.VirtualType{
		Name:     "systemConfigSnapshotSourceAggregated",
		TypeName: "Magento\\Framework\\App\\Config\\ConfigSourceAggregated",
	}
	di.TypeConfigs["Magento\\Framework\\App\\Config\\ConfigSourceAggregated"] = &dixml.TypeConfig{
		Arguments: []dixml.Argument{{Kind: dixml.ArgArray, Name: "sources", Items: []dixml.Argument{
			entry("modular", "Magento\\Config\\App\\Config\\Source\\ModularConfigSource", "10"),
			entry("dynamic", "Magento\\Config\\App\\Config\\Source\\RuntimeConfigSource", "100"),
		}}},
	}
	di.TypeConfigs["systemConfigSnapshotSourceAggregated"] = &dixml.TypeConfig{
		Arguments: []dixml.Argument{{Kind: dixml.ArgArray, Name: "sources", Items: []dixml.Argument{
			entry("initial", "Magento\\Config\\App\\Config\\Source\\InitialSnapshotConfigSource", "1000"),
		}}},
	}

	resolved := ResolveAllArgumentsForNamedTypes(
		[]string{"systemConfigSnapshotSourceAggregated"}, classMap, map[string]struct{}{}, di, map[string]string{})
	args, ok := resolved["systemConfigSnapshotSourceAggregated"]
	if !ok {
		t.Fatal("resolved virtual type arguments missing")
	}
	sources := argsFindArg(t, args, "sources")
	if sources.Resolved.Kind != RArray {
		t.Fatalf("expected configured array for sources, got %+v", sources.Resolved)
	}
	byName := argsByName(sources.Resolved.Array)
	if len(byName) != 3 {
		t.Fatalf("len = %d", len(byName))
	}
	for _, key := range []string{"modular", "dynamic", "initial"} {
		e, ok := byName[key]
		if !ok {
			t.Fatalf("source entry %s missing", key)
		}
		if e.Kind != RArray {
			t.Fatalf("expected nested configured array for %s, got %+v", key, e)
		}
		inner := argsByName(e.Array)
		if _, ok := inner["source"]; !ok {
			t.Fatalf("%s: source missing", key)
		}
		if _, ok := inner["sortOrder"]; !ok {
			t.Fatalf("%s: sortOrder missing", key)
		}
	}
}

func TestOptionalConstructorVarExportArrayDefaultIsParsedAsPlainArray(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{
		"Magento\\Store\\Model\\StoreResolver\\ReaderList": argsMakeClassWithConstructor(
			"Magento\\Store\\Model\\StoreResolver\\ReaderList",
			[]phpextract.ConstructorParam{{
				Name:       "resolverMap",
				IsOptional: true,
				DefaultValue: argsSp("array (\n  'website' => 'Magento\\\\Store\\\\Model\\\\StoreResolver\\\\Website',\n" +
					"  'group' => 'Magento\\\\Store\\\\Model\\\\StoreResolver\\\\Group',\n" +
					"  'store' => 'Magento\\\\Store\\\\Model\\\\StoreResolver\\\\Store',\n)"),
			}},
		),
	}
	m := ResolveAllArguments(classMap, dixml.NewDiConfig(), map[string]string{})
	rm := argsFindArg(t, m["Magento\\Store\\Model\\StoreResolver\\ReaderList"], "resolverMap")
	if rm.Resolved.Kind != RPlainArray {
		t.Fatalf("expected plain array default, got %+v", rm.Resolved)
	}
	byKey := argsItemsByName(rm.Resolved.PlainArray)
	if len(byKey) != 3 {
		t.Fatalf("len = %d", len(byKey))
	}
	if !argsIsArrString(byKey["website"], "Magento\\Store\\Model\\StoreResolver\\Website") {
		t.Fatalf("website: %+v", byKey["website"])
	}
	if !argsIsArrString(byKey["group"], "Magento\\Store\\Model\\StoreResolver\\Group") {
		t.Fatalf("group: %+v", byKey["group"])
	}
	if !argsIsArrString(byKey["store"], "Magento\\Store\\Model\\StoreResolver\\Store") {
		t.Fatalf("store: %+v", byKey["store"])
	}
}

func TestOptionalConstructorShortArrayDefaultIsParsedAsPlainArray(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{
		"App\\ArrayDefaults": argsMakeClassWithConstructor("App\\ArrayDefaults", []phpextract.ConstructorParam{{
			Name:         "payload",
			IsOptional:   true,
			DefaultValue: argsSp("['a' => 'alpha', 'b' => 2, 'c' => ['d' => false], 'e' => null]"),
		}}),
	}
	m := ResolveAllArguments(classMap, dixml.NewDiConfig(), map[string]string{})
	payload := argsFindArg(t, m["App\\ArrayDefaults"], "payload")
	if payload.Resolved.Kind != RPlainArray {
		t.Fatalf("expected plain array default, got %+v", payload.Resolved)
	}
	byKey := argsItemsByName(payload.Resolved.PlainArray)
	if !argsIsArrString(byKey["a"], "alpha") {
		t.Fatalf("a: %+v", byKey["a"])
	}
	if b := byKey["b"]; !(b.Kind == RArrScalar && b.Scalar.Kind == ScalarNumber && b.Scalar.Str == "2") {
		t.Fatalf("b: %+v", b)
	}
	if e, ok := byKey["e"]; !ok || e.Kind != RArrNull {
		t.Fatalf("e: %+v", e)
	}
	c, ok := byKey["c"]
	if !ok || c.Kind != RArrArray {
		t.Fatalf("expected nested array, got %+v", c)
	}
	d, ok := argsItemsByName(c.Items)["d"]
	if !ok || !(d.Kind == RArrScalar && d.Scalar.Kind == ScalarBool && !d.Scalar.Bool) {
		t.Fatalf("d: %+v", d)
	}
}

// Additional Go-side checks for helpers with subtle Rust semantics.

func TestSerdeNumberString(t *testing.T) {
	cases := map[string]string{
		"1": "1", "-5": "-5", "1.0": "1.0", "1.5": "1.5", "1e2": "100.0", "-0": "-0.0",
		"1e21": "1e21", "1.5e-7": "1.5e-7", "0.001": "0.001", "123456789012345678901": "1.2345678901234568e20",
	}
	for in, want := range cases {
		if got := serdeNumberString(in); got != want {
			t.Errorf("serdeNumberString(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestJSONDefaultPreservesOrder(t *testing.T) {
	v := resolveNonObjectDefault(argsSp(`__json__:{"z":1,"a":[true,null,"x"]}`), nil)
	if v.Kind != RPlainArray || len(v.PlainArray) != 2 || v.PlainArray[0].Name != "z" || v.PlainArray[1].Name != "a" {
		t.Fatalf("got %+v", v)
	}
	inner := v.PlainArray[1].Value
	if inner.Kind != RArrArray || len(inner.Items) != 3 || inner.Items[2].Name != "2" || !argsIsArrString(inner.Items[2].Value, "x") {
		t.Fatalf("got %+v", inner)
	}
}

func TestIsNumericLiteral(t *testing.T) {
	for s, want := range map[string]bool{
		"1": true, "-1.5": true, "+3": true, "-": false, "1.": true, ".5": true, "1e5": true,
		"inf": true, "abc": false, "0x10": false, "1_000": false, "--1": true, "": false,
	} {
		if got := isNumericLiteral(s); got != want {
			t.Errorf("isNumericLiteral(%q) = %v, want %v", s, got, want)
		}
	}
}

func TestBuildDependencyReverseIndex(t *testing.T) {
	classMap, di := argsPreprocessorPoolFixture()
	h, p := BuildDependencyReverseIndex([]string{"AssetPreProcessorPool"}, classMap, di)
	if got := h["AssetPreProcessorPool"]; len(got) != 1 || got[0] != "AssetPreProcessorPool" {
		t.Fatalf("hierarchy AssetPreProcessorPool: %v", got)
	}
	if got := h["Magento\\Framework\\View\\Asset\\PreProcessor\\Pool"]; len(got) != 1 {
		t.Fatalf("hierarchy Pool: %v", got)
	}
	if got := p["Magento\\Framework\\ObjectManagerInterface"]; len(got) != 1 {
		t.Fatalf("pref ObjectManagerInterface: %v", got)
	}
	if _, ok := p["array"]; ok {
		t.Fatal("array must not be a preference key")
	}
}

func TestBuildDependencyReverseIndexTracksObjectArgumentValues(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{}
	classMap["Magento\\Framework\\App\\Request\\CompositeValidator"] = argsMakeClassWithConstructor(
		"Magento\\Framework\\App\\Request\\CompositeValidator",
		[]phpextract.ConstructorParam{
			{Name: "validators", TypeHint: argsSp("array"), IsPrimitive: true},
		},
	)

	di := dixml.NewDiConfig()
	di.VirtualTypes["CsrfRequestValidator"] = dixml.VirtualType{
		Name:     "CsrfRequestValidator",
		TypeName: "Magento\\Framework\\App\\Request\\CsrfValidator",
	}
	di.VirtualTypes["RequestValidator"] = dixml.VirtualType{
		Name:     "RequestValidator",
		TypeName: "Magento\\Framework\\App\\Request\\CompositeValidator",
	}
	di.TypeConfigs["RequestValidator"] = &dixml.TypeConfig{
		Arguments: []dixml.Argument{{
			Kind: dixml.ArgArray,
			Name: "validators",
			Items: []dixml.Argument{
				{Kind: dixml.ArgObject, Name: "csrf_validator", Value: "CsrfRequestValidator"},
				{Kind: dixml.ArgObject, Name: "http_method_validator", Value: "\\Magento\\Framework\\App\\Request\\HttpMethodValidator"},
			},
		}},
	}

	_, p := BuildDependencyReverseIndex([]string{"RequestValidator"}, classMap, di)
	for _, key := range []string{"CsrfRequestValidator", "Magento\\Framework\\App\\Request\\HttpMethodValidator"} {
		if got := p[key]; len(got) != 1 || got[0] != "RequestValidator" {
			t.Fatalf("pref %s: %v", key, got)
		}
	}
}

func TestNamedUnscannedTypeOnlyGetsEmptyArgumentsWhenPreferenceKey(t *testing.T) {
	di := dixml.NewDiConfig()
	di.TypeConfigs["Vendor\\Library\\Service"] = &dixml.TypeConfig{}
	di.TypeConfigs["Vendor\\Library\\Preferred"] = &dixml.TypeConfig{}
	di.InsertPreference("Vendor\\Library\\Preferred", "Vendor\\Library\\Implementation")

	m := ResolveAllArgumentsForNamedTypes(
		[]string{"Vendor\\Library\\Service", "Vendor\\Library\\Preferred"},
		map[string]*phpextract.ClassInfo{},
		map[string]struct{}{},
		di,
		map[string]string{},
	)

	if _, ok := m["Vendor\\Library\\Service"]; ok {
		t.Fatal("unscanned <type> entry must be left to runtime resolution")
	}
	if args, ok := m["Vendor\\Library\\Preferred"]; !ok || len(args) != 0 {
		t.Fatalf("unscanned preference key must get empty arguments, got %+v (%v)", args, ok)
	}
}
