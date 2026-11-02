package compiler

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yireo/go-di-compile/internal/dixml"
	"github.com/yireo/go-di-compile/internal/logx"
	"github.com/yireo/go-di-compile/internal/ojson"
	"github.com/yireo/go-di-compile/internal/par"
	"github.com/yireo/go-di-compile/internal/phpextract"
	"github.com/yireo/go-di-compile/internal/phpworker"
	"github.com/yireo/go-di-compile/internal/resolver"
)

func enrichInterceptorSpecsWithReflection(
	specs []resolver.InterceptorSpec,
	classMap map[string]*phpextract.ClassInfo,
	diConfig *dixml.DiConfig,
	magentoRoot string,
	phpBin string,
) {
	// -----------------------------------------------------------------
	// Phase A: collect unique plugin class FQCNs not in class_map,
	// then reflect them all in parallel to build a plugin-method lookup
	// table.
	// -----------------------------------------------------------------
	pluginSet := map[string]struct{}{}
	for i := range specs {
		for _, p := range specs[i].Plugins {
			resolved := strings.TrimLeft(diConfig.GetInstanceType(p.TypeName), `\`)
			raw := strings.TrimLeft(p.TypeName, `\`)
			for _, fqcn := range [2]string{resolved, raw} {
				if fqcn == "" {
					continue
				}
				if _, ok := classMap[fqcn]; ok {
					continue
				}
				pluginSet[fqcn] = struct{}{}
			}
		}
	}
	pluginFqcnsToReflect := reflSortedKeys(pluginSet)

	type pluginMethods struct {
		fqcn  string
		names map[string]struct{}
	}
	pluginResults := par.FilterMap(pluginFqcnsToReflect, func(fqcn string) (pluginMethods, bool) {
		methods, ok := reflectInterceptableMethods(fqcn, magentoRoot, phpBin)
		if !ok {
			return pluginMethods{}, false
		}
		names := map[string]struct{}{}
		for _, m := range methods {
			if name, ok := pluginMethodToIntercepted(m.Name); ok {
				names[name] = struct{}{}
			}
		}
		if len(names) == 0 {
			return pluginMethods{}, false
		}
		return pluginMethods{fqcn: fqcn, names: names}, true
	})
	pluginMethodMap := make(map[string]map[string]struct{}, len(pluginResults))
	for _, r := range pluginResults {
		pluginMethodMap[r.fqcn] = r.names
	}

	// -----------------------------------------------------------------
	// Phase B: determine which spec FQCNs need their own reflection,
	// then reflect them all in parallel.
	// -----------------------------------------------------------------
	needSet := map[string]struct{}{}
	for i := range specs {
		if specNeedsReflection(&specs[i], classMap, diConfig, pluginMethodMap) {
			needSet[specs[i].Fqcn] = struct{}{}
		}
	}
	specsNeedingReflection := reflSortedKeys(needSet)

	type specMethods struct {
		fqcn    string
		methods []phpextract.MethodSignature
	}
	specResults := par.FilterMap(specsNeedingReflection, func(fqcn string) (specMethods, bool) {
		methods, ok := reflectInterceptableMethods(fqcn, magentoRoot, phpBin)
		if !ok {
			return specMethods{}, false
		}
		for i := range methods {
			normalizeReflectedMethodSignature(&methods[i], fqcn, classMap)
		}
		return specMethods{fqcn: fqcn, methods: methods}, true
	})
	specReflectionMap := make(map[string][]phpextract.MethodSignature, len(specResults))
	for _, r := range specResults {
		specReflectionMap[r.fqcn] = r.methods
	}

	logx.Debugf(
		"enrich_interceptor_specs: %d plugin FQCNs reflected, %d spec FQCNs reflected",
		len(pluginFqcnsToReflect),
		len(specsNeedingReflection),
	)

	// -----------------------------------------------------------------
	// Phase C: apply — sequential, pure computation, no I/O.
	// self/static/parent and union types are already normalised by
	// normalizeReflectedMethodSignature above; class-constant
	// defaults come through via PHP reflection in Phase B.
	// -----------------------------------------------------------------
	for si := range specs {
		spec := &specs[si]
		needsSig := interceptorMethodsNeedReflectionNormalization(spec.PublicMethods)
		var expected map[string]struct{}
		if len(spec.Plugins) == 0 {
			expected = map[string]struct{}{}
		} else {
			expected = computeExpectedMethodNames(spec.Plugins, classMap, diConfig, pluginMethodMap)
		}

		if len(spec.Plugins) == 0 && !needsSig {
			continue
		}
		if len(spec.Plugins) != 0 && len(expected) == 0 && !needsSig {
			continue
		}

		current := make(map[string]struct{}, len(spec.PublicMethods))
		for _, m := range spec.PublicMethods {
			current[m.Name] = struct{}{}
		}
		isSubset := true
		for e := range expected {
			if _, ok := current[e]; !ok {
				isSubset = false
				break
			}
		}
		missingExpected := len(spec.Plugins) != 0 && !isSubset
		if !missingExpected && !needsSig {
			continue
		}

		reflectedMethods, ok := specReflectionMap[spec.Fqcn]
		if !ok {
			continue
		}

		reflectedByName := make(map[string]*phpextract.MethodSignature, len(reflectedMethods))
		for i := range reflectedMethods {
			reflectedByName[reflectedMethods[i].Name] = &reflectedMethods[i]
		}

		if !missingExpected {
			// Keep resolver-selected method set/order; normalise signatures
			// from reflection (self→concrete, union order, defaults).
			out := make([]phpextract.MethodSignature, 0, len(spec.PublicMethods))
			for _, m := range spec.PublicMethods {
				if r, ok := reflectedByName[m.Name]; ok {
					out = append(out, specsCloneMethod(*r))
				} else {
					out = append(out, m)
				}
			}
			spec.PublicMethods = out
		} else {
			filtered := []phpextract.MethodSignature{}
			for _, m := range reflectedMethods {
				if _, ok := expected[m.Name]; ok {
					filtered = append(filtered, specsCloneMethod(m))
				}
			}
			if len(filtered) != 0 {
				spec.PublicMethods = filtered
			}
		}
	}
}

func reflSortedKeys(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// specNeedsReflection returns true when `spec` needs PHP reflection — either its method signatures
// contain types requiring normalisation (self/static/parent/union/constants) or
// it has plugin registrations whose expected intercepted methods are not present.
func specNeedsReflection(
	spec *resolver.InterceptorSpec,
	classMap map[string]*phpextract.ClassInfo,
	diConfig *dixml.DiConfig,
	pluginMethodMap map[string]map[string]struct{},
) bool {
	if interceptorMethodsNeedReflectionNormalization(spec.PublicMethods) {
		return true
	}
	if len(spec.Plugins) == 0 {
		return false
	}
	expected := computeExpectedMethodNames(spec.Plugins, classMap, diConfig, pluginMethodMap)
	if len(expected) == 0 {
		return false
	}
	current := make(map[string]struct{}, len(spec.PublicMethods))
	for _, m := range spec.PublicMethods {
		current[m.Name] = struct{}{}
	}
	for e := range expected {
		if _, ok := current[e]; !ok {
			return true
		}
	}
	return false
}

// computeExpectedMethodNames computes the set of intercepted method names expected from a plugin list,
// using class_map data and the precomputed plugin-method reflection map.
// Pure computation — no I/O.
func computeExpectedMethodNames(
	plugins []resolver.PluginRef,
	classMap map[string]*phpextract.ClassInfo,
	diConfig *dixml.DiConfig,
	pluginMethodMap map[string]map[string]struct{},
) map[string]struct{} {
	names := map[string]struct{}{}
	for _, plugin := range plugins {
		resolved := strings.TrimLeft(diConfig.GetInstanceType(plugin.TypeName), `\`)
		raw := strings.TrimLeft(plugin.TypeName, `\`)
		candidates := []string{resolved, raw}
		sort.Strings(candidates)
		if candidates[0] == candidates[1] {
			candidates = candidates[:1]
		}
		kept := candidates[:0]
		for _, c := range candidates {
			if c != "" {
				kept = append(kept, c)
			}
		}

		for _, candidate := range kept {
			if pluginInfo, ok := classMap[candidate]; ok && pluginInfo != nil {
				for _, method := range pluginInfo.PublicMethods {
					if name, ok := pluginMethodToIntercepted(method.Name); ok {
						names[name] = struct{}{}
					}
				}
			}
			if reflectedNames, ok := pluginMethodMap[candidate]; ok {
				for n := range reflectedNames {
					names[n] = struct{}{}
				}
			}
		}
	}
	return names
}

func reflIsSelfParentStatic(s string) bool {
	return s == "self" || s == "parent" || s == "static"
}

func reflDefaultNeedsReflection(dv string) bool {
	t := strings.TrimSpace(dv)
	return strings.Contains(t, "::") || reflAsciiEqualFold(t, "null") || strings.HasPrefix(t, "array (")
}

func interceptorMethodsNeedReflectionNormalization(methods []phpextract.MethodSignature) bool {
	for _, method := range methods {
		if rt := method.ReturnType; rt != nil && (reflIsSelfParentStatic(*rt) || strings.Contains(*rt, "|")) {
			return true
		}
		for _, param := range method.Params {
			if th := param.TypeHint; th != nil && (reflIsSelfParentStatic(*th) || strings.Contains(*th, "|")) {
				return true
			}
			if dv := param.DefaultValue; dv != nil && reflDefaultNeedsReflection(*dv) {
				return true
			}
		}
	}
	return false
}

func normalizeReflectedMethodSignature(
	method *phpextract.MethodSignature,
	targetFqcn string,
	classMap map[string]*phpextract.ClassInfo,
) {
	if method.ReturnType != nil {
		v := normalizeReflectedTypeHint(*method.ReturnType, targetFqcn, classMap)
		method.ReturnType = &v
	}
	for i := range method.Params {
		if th := method.Params[i].TypeHint; th != nil {
			v := normalizeReflectedTypeHint(*th, targetFqcn, classMap)
			method.Params[i].TypeHint = &v
		}
	}
}

func normalizeReflectedMethodSignatureForProxy(
	method *phpextract.MethodSignature,
	targetFqcn string,
	classMap map[string]*phpextract.ClassInfo,
) {
	if method.ReturnType != nil {
		v := normalizeReflectedTypeHintForProxy(*method.ReturnType, targetFqcn, classMap)
		method.ReturnType = &v
	}
	for i := range method.Params {
		if th := method.Params[i].TypeHint; th != nil {
			v := normalizeReflectedTypeHintForProxy(*th, targetFqcn, classMap)
			method.Params[i].TypeHint = &v
		}
	}
}

var reflBuiltinPrecedence = []struct {
	name string
	rank uint8
}{
	{"bool", 1},
	{"int", 2},
	{"float", 3},
	{"string", 4},
	{"array", 5},
	{"callable", 6},
	{"iterable", 7},
	{"object", 8},
	{"static", 9},
	{"mixed", 10},
	{"void", 11},
	{"false", 12},
	{"true", 13},
	{"null", 14},
	{"never", 15},
}

func reflPrecedenceOf(value string) uint8 {
	lower := dixml.AsciiLower(value)
	for _, e := range reflBuiltinPrecedence {
		if e.name == lower {
			return e.rank
		}
	}
	return 0
}

// reflNormalizeTypeHintWith is the shared body of normalizeReflectedTypeHint
// and its proxy variant. Like Magento, `self` resolves to the concrete target
// while `static` is kept as-is.
func reflNormalizeTypeHintWith(
	raw string,
	targetFqcn string,
	classMap map[string]*phpextract.ClassInfo,
) string {
	normalizedTarget := strings.TrimLeft(targetFqcn, `\`)
	currentInfo := classMap[normalizedTarget]

	nullable, core := "", raw
	if strings.HasPrefix(raw, "?") {
		nullable, core = "?", raw[1:]
	}

	normalizeSingle := func(part string) string {
		switch {
		case part == "self":
			return normalizedTarget
		case part == "parent":
			if currentInfo != nil && currentInfo.Extends != nil {
				return *currentInfo.Extends
			}
			return "parent"
		default:
			return strings.TrimLeft(part, `\`)
		}
	}

	if strings.Contains(core, "|") {
		parts := []string{}
		for _, p := range strings.Split(core, "|") {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			parts = append(parts, normalizeSingle(p))
		}
		sort.SliceStable(parts, func(i, j int) bool {
			pi, pj := reflPrecedenceOf(parts[i]), reflPrecedenceOf(parts[j])
			if pi != pj {
				return pi < pj
			}
			return parts[i] < parts[j]
		})
		return nullable + strings.Join(parts, "|")
	}

	return nullable + normalizeSingle(core)
}

func normalizeReflectedTypeHint(
	raw string,
	targetFqcn string,
	classMap map[string]*phpextract.ClassInfo,
) string {
	// Magento parity: `self` resolves to the class name, `static` stays
	// `static` — a concrete class name is not compatible with a parent
	// method declared as returning `static`.
	return reflNormalizeTypeHintWith(raw, targetFqcn, classMap)
}

func normalizeReflectedTypeHintForProxy(
	raw string,
	targetFqcn string,
	classMap map[string]*phpextract.ClassInfo,
) string {
	// Keep proxy parity with Magento: `self` resolves to concrete target
	// class name, while `static` remains `static`.
	return reflNormalizeTypeHintWith(raw, targetFqcn, classMap)
}

// buildCaseIndex builds a lowercase-key → canonical-case-FQCN index from the class map.
// Real source classes (path exists) win over synthetic entries; ties
// break lexicographically. Build once and reuse across all areas.
func buildCaseIndex(classMap map[string]*phpextract.ClassInfo) map[string]string {
	type entry struct {
		fqcn string
		rank uint8
	}
	caseIndex := make(map[string]entry, len(classMap))
	for fqcn, info := range classMap {
		key := dixml.AsciiLower(fqcn)
		// Prefer real source classes over synthetic/generated entries when
		// casing variants collide on the same lowercase FQCN.
		var rank uint8 = 1
		if info != nil {
			// Synthetic entries carry placeholder paths; everything else was
			// read from disk during the scan, so no stat is needed.
			if info.Path != "" && !strings.HasPrefix(info.Path, "__generated__/") && !strings.HasPrefix(info.Path, "__reflected__/") {
				rank = 0
			}
		}
		cur, ok := caseIndex[key]
		if !ok {
			caseIndex[key] = entry{fqcn, rank}
			continue
		}
		if rank < cur.rank || (rank == cur.rank && fqcn < cur.fqcn) {
			caseIndex[key] = entry{fqcn, rank}
		}
	}
	out := make(map[string]string, len(caseIndex))
	for k, v := range caseIndex {
		out[k] = v.fqcn
	}
	return out
}

// applyCaseIndex applies a pre-built case index to an args map (shared across all areas).
func applyCaseIndex(
	argsMap map[string][]resolver.ResolvedArg,
	caseIndex map[string]string,
) {
	for _, args := range argsMap {
		for i := range args {
			canonicalizeResolvedArgValueCase(&args[i].Resolved, caseIndex)
		}
	}
}

func canonicalizeResolvedArgValueCase(
	value *resolver.ResolvedArgValue,
	caseIndex map[string]string,
) {
	switch value.Kind {
	case resolver.RSharedInstance, resolver.RNonSharedInstance:
		canonicalizeFqcnCase(&value.Instance, caseIndex)
	case resolver.RArray:
		for i := range value.Array {
			canonicalizeResolvedArgValueCase(&value.Array[i].Resolved, caseIndex)
		}
	case resolver.RPlainArray:
		canonicalizePlainArrayCase(value.PlainArray, caseIndex)
	}
}

func canonicalizePlainArrayCase(
	items []resolver.ResolvedArrayItem,
	caseIndex map[string]string,
) {
	for i := range items {
		item := &items[i]
		if item.Name == "instance" &&
			item.Value.Kind == resolver.RArrScalar &&
			item.Value.Scalar.Kind == resolver.ScalarString {
			canonicalizeFqcnCase(&item.Value.Scalar.Str, caseIndex)
		}
		if item.Value.Kind == resolver.RArrArray {
			canonicalizePlainArrayCase(item.Value.Items, caseIndex)
		}
	}
}

func canonicalizeFqcnCase(value *string, caseIndex map[string]string) {
	lookup := dixml.AsciiLower(strings.TrimLeft(*value, `\`))
	if canonical, ok := caseIndex[lookup]; ok {
		*value = canonical
	}
}

func pluginMethodToIntercepted(method string) (string, bool) {
	if rest, ok := strings.CutPrefix(method, "before"); ok {
		return lcfirstNonempty(rest)
	}
	if rest, ok := strings.CutPrefix(method, "around"); ok {
		return lcfirstNonempty(rest)
	}
	if rest, ok := strings.CutPrefix(method, "after"); ok {
		return lcfirstNonempty(rest)
	}
	return "", false
}

func lcfirstNonempty(s string) (string, bool) {
	if s == "" {
		return "", false
	}
	first, size := utf8.DecodeRuneInString(s)
	// Rust `char::to_lowercase` (identical for ASCII method names).
	return string(unicode.ToLower(first)) + s[size:], true
}

// --- PHP reflection worker responses (serde-like decoding helpers) ---

// reflOptString decodes an `Option<String>` field with `#[serde(default)]`:
// missing/null → nil; string → value; any other type → decode failure.
func reflOptString(obj *ojson.Value, key string) (*string, bool) {
	v, present := obj.Fields[key]
	if !present || v.IsNull() {
		return nil, true
	}
	s, ok := v.AsString()
	if !ok {
		return nil, false
	}
	return &s, true
}

// reflDefaultBool decodes a `bool` field with `#[serde(default)]`:
// missing → false; bool → value; anything else (including null) → failure.
func reflDefaultBool(obj *ojson.Value, key string) (bool, bool) {
	v, present := obj.Fields[key]
	if !present {
		return false, true
	}
	return v.AsBool()
}

func reflRequiredString(obj *ojson.Value, key string) (string, bool) {
	v, present := obj.Fields[key]
	if !present {
		return "", false
	}
	return v.AsString()
}

// reflJsonArraySlice mirrors the Rust worker-response slicing: use the whole
// payload when it starts with '[', otherwise the substring between the first
// '[' and the last ']'.
func reflJsonArraySlice(jsonTrimmed string) (string, bool) {
	if strings.HasPrefix(jsonTrimmed, "[") {
		return jsonTrimmed, true
	}
	start := strings.Index(jsonTrimmed, "[")
	if start < 0 {
		return "", false
	}
	end := strings.LastIndex(jsonTrimmed, "]")
	if end < 0 {
		return "", false
	}
	if end < start {
		return "", false
	}
	return jsonTrimmed[start : end+1], true
}

type reflParam struct {
	name         string
	typeHint     *string
	hasDefault   bool
	defaultValue *string
	isVariadic   bool
	isByRef      bool
}

func reflDecodeParam(v *ojson.Value, withByRef bool) (reflParam, bool) {
	var p reflParam
	if v == nil || v.Kind != ojson.Object {
		return p, false
	}
	var ok bool
	if p.name, ok = reflRequiredString(v, "name"); !ok {
		return p, false
	}
	if p.typeHint, ok = reflOptString(v, "type_hint"); !ok {
		return p, false
	}
	if p.hasDefault, ok = reflDefaultBool(v, "has_default"); !ok {
		return p, false
	}
	if p.defaultValue, ok = reflOptString(v, "default_value"); !ok {
		return p, false
	}
	if p.isVariadic, ok = reflDefaultBool(v, "is_variadic"); !ok {
		return p, false
	}
	if withByRef {
		if p.isByRef, ok = reflDefaultBool(v, "is_by_ref"); !ok {
			return p, false
		}
	}
	return p, true
}

func reflTrimTypeHint(p *string) *string {
	if p == nil {
		return nil
	}
	v := strings.TrimLeft(*p, `\`)
	return &v
}

func reflNormalizeDefault(p *string) *string {
	if p == nil {
		return nil
	}
	v := normalizePhpDefaultValue(*p)
	return &v
}

func reflectInterceptableMethods(
	fqcn string,
	_magentoRoot string,
	_phpBin string,
) ([]phpextract.MethodSignature, bool) {
	pool := phpworker.Global()
	if pool == nil {
		return nil, false
	}
	request := "methods:" + strings.TrimLeft(fqcn, `\`)
	jsonRaw, ok := pool.Request(request)
	if !ok {
		return nil, false
	}
	jsonTrimmed := strings.TrimSpace(jsonRaw)
	if jsonTrimmed == "null" || jsonTrimmed == "" {
		return nil, false
	}
	jsonSlice, ok := reflJsonArraySlice(jsonTrimmed)
	if !ok {
		return nil, false
	}
	parsed, err := ojson.ParseString(jsonSlice)
	if err != nil || parsed.Kind != ojson.Array {
		return nil, false
	}

	out := make([]phpextract.MethodSignature, 0, len(parsed.Arr))
	for _, row := range parsed.Arr {
		if row == nil || row.Kind != ojson.Object {
			return nil, false
		}
		name, ok := reflRequiredString(row, "name")
		if !ok {
			return nil, false
		}
		var rawParams []*ojson.Value
		if pv, present := row.Fields["params"]; present {
			if pv == nil || pv.Kind != ojson.Array {
				return nil, false
			}
			rawParams = pv.Arr
		}
		returnType, ok := reflOptString(row, "return_type")
		if !ok {
			return nil, false
		}
		returnsReference, ok := reflDefaultBool(row, "returns_reference")
		if !ok {
			return nil, false
		}

		params := make([]phpextract.MethodParam, 0, len(rawParams))
		for _, rp := range rawParams {
			p, ok := reflDecodeParam(rp, true)
			if !ok {
				return nil, false
			}
			params = append(params, phpextract.MethodParam{
				Name:         p.name,
				TypeHint:     reflTrimTypeHint(p.typeHint),
				HasDefault:   p.hasDefault,
				DefaultValue: reflNormalizeDefault(p.defaultValue),
				IsVariadic:   p.isVariadic,
				IsByRef:      p.isByRef,
			})
		}
		out = append(out, phpextract.MethodSignature{
			Name:             name,
			Params:           params,
			ReturnType:       reflTrimTypeHint(returnType),
			IsStatic:         false,
			ReturnsReference: returnsReference,
		})
	}
	return out, true
}

func reflectClassKind(fqcn string, _magentoRoot string, _phpBin string) (phpextract.ClassKind, bool) {
	pool := phpworker.Global()
	if pool == nil {
		return 0, false
	}
	request := "kind:" + strings.TrimLeft(fqcn, `\`)
	jsonRaw, ok := pool.Request(request)
	if !ok {
		return 0, false
	}
	jsonTrimmed := strings.TrimSpace(jsonRaw)
	if jsonTrimmed == "null" || jsonTrimmed == "" {
		return 0, false
	}
	parsed, err := ojson.ParseString(jsonTrimmed)
	if err != nil {
		return 0, false
	}
	kind, ok := parsed.AsString()
	if !ok {
		return 0, false
	}
	switch kind {
	case "interface":
		return phpextract.KindInterface, true
	case "trait":
		return phpextract.KindTrait, true
	case "class":
		return phpextract.KindClass, true
	}
	return 0, false
}

// reflAsciiEqualFold mirrors Rust `str::eq_ignore_ascii_case`.
func reflAsciiEqualFold(a, b string) bool {
	return len(a) == len(b) && dixml.AsciiLower(a) == dixml.AsciiLower(b)
}

func normalizePhpDefaultValue(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if reflAsciiEqualFold(trimmed, "null") {
		return "null"
	}
	if strings.HasPrefix(trimmed, "array (") {
		v := trimmed[len("array ("):]
		if strings.HasSuffix(v, ")") {
			inner := v[:len(v)-1]
			if strings.TrimSpace(inner) == "" {
				return "[]"
			}
		}
	}
	return trimmed
}

func constructorParamsNeedReflection(params []phpextract.ConstructorParam) bool {
	for _, param := range params {
		if th := param.TypeHint; th != nil && reflIsSelfParentStatic(*th) {
			return true
		}
		if dv := param.DefaultValue; dv != nil && reflDefaultNeedsReflection(*dv) {
			return true
		}
	}
	return false
}

func reflectConstructorParams(
	fqcn string,
	_magentoRoot string,
	_phpBin string,
) ([]phpextract.ConstructorParam, bool) {
	pool := phpworker.Global()
	if pool == nil {
		return nil, false
	}
	request := "ctor:" + strings.TrimLeft(fqcn, `\`)
	jsonRaw, ok := pool.Request(request)
	if !ok {
		return nil, false
	}
	jsonTrimmed := strings.TrimSpace(jsonRaw)
	if jsonTrimmed == "null" || jsonTrimmed == "" {
		return nil, false
	}
	jsonSlice, ok := reflJsonArraySlice(jsonTrimmed)
	if !ok {
		return nil, false
	}

	parsed, err := ojson.ParseString(jsonSlice)
	if err != nil {
		return nil, false
	}
	// Rust decodes `Option<Vec<ReflectionParam>>`: null → None.
	if parsed.IsNull() || parsed.Kind != ojson.Array {
		return nil, false
	}
	out := make([]phpextract.ConstructorParam, 0, len(parsed.Arr))
	for _, rp := range parsed.Arr {
		p, ok := reflDecodeParam(rp, false)
		if !ok {
			return nil, false
		}
		out = append(out, phpextract.ConstructorParam{
			Name:         p.name,
			TypeHint:     reflTrimTypeHint(p.typeHint),
			IsOptional:   p.hasDefault,
			DefaultValue: reflNormalizeDefault(p.defaultValue),
			IsPrimitive:  false,
			IsVariadic:   p.isVariadic,
			IsPromoted:   false,
		})
	}
	return out, true
}

func syntheticSearchResultsClassInfo(spec *SearchResultsSpec) *phpextract.ClassInfo {
	normalized := strings.TrimLeft(spec.ResultFqcn, `\`)
	namespace, name := specsSplitFqcn(normalized)

	return &phpextract.ClassInfo{
		Path:        "__generated__/search_results.php",
		Namespace:   namespace,
		Name:        name,
		Fqcn:        normalized,
		Kind:        phpextract.KindClass,
		Extends:     phpextract.StrPtr(`Magento\Framework\Api\SearchResults`),
		Implements:  []string{},
		Constructor: nil,
		IsAbstract:  false,
		IsFinal:     false,
		PublicMethods: []phpextract.MethodSignature{{
			Name:   "getItems",
			Params: []phpextract.MethodParam{},
		}},
	}
}

func syntheticProxyDeferredClassInfo(spec *ProxyDeferredSpec) *phpextract.ClassInfo {
	normalized := strings.TrimLeft(spec.ProxyFqcn, `\`)
	namespace, name := specsSplitFqcn(normalized)

	return &phpextract.ClassInfo{
		Path:      "__generated__/proxy_deferred.php",
		Namespace: namespace,
		Name:      name,
		Fqcn:      normalized,
		Kind:      phpextract.KindClass,
		Extends:   phpextract.StrPtr(spec.TargetFqcn),
		Implements: []string{
			`Magento\Framework\ObjectManager\NoninterceptableInterface`,
		},
		Constructor:   nil,
		IsAbstract:    false,
		IsFinal:       false,
		PublicMethods: []phpextract.MethodSignature{},
	}
}

func syntheticProxyTargetInfo(targetFqcn string, kind phpextract.ClassKind) *phpextract.ClassInfo {
	normalized := strings.TrimLeft(targetFqcn, `\`)
	namespace, name := specsSplitFqcn(normalized)

	return &phpextract.ClassInfo{
		Path:          "__generated__/proxy_target.php",
		Namespace:     namespace,
		Name:          name,
		Fqcn:          normalized,
		Kind:          kind,
		Extends:       nil,
		Implements:    []string{},
		Constructor:   nil,
		IsAbstract:    false,
		IsFinal:       false,
		PublicMethods: []phpextract.MethodSignature{},
	}
}

func pluginListCacheId(scope string) string {
	if scope == "global" {
		return "primary|global|plugin-list"
	}
	return "primary|global|" + scope + "|plugin-list"
}
