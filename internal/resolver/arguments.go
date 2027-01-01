// TKT-015: Arguments resolver.
//
// Resolves a class's constructor parameters to ResolvedArg values using
// di.xml configuration and the class map. Implements the same logic as
// Magento's `ArgumentsResolver.php`.
//
// Argument notation (used later by metadata serializer):
//
//	Shared instance   → `['_i_'   => 'FQN']`
//	Non-shared        → `['_ins_' => 'FQN']`
//	Scalar            → `['_v_'   => value]`
//	Null              → `['_vn_'  => true]`
//	Array             → `['_vac_' => [...]]`
//	Global arg ref    → `['_a_'   => 'name', '_d_' => default]`
package resolver

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yireo/go-di-compile/internal/dixml"
	"github.com/yireo/go-di-compile/internal/ojson"
	"github.com/yireo/go-di-compile/internal/par"
	"github.com/yireo/go-di-compile/internal/phpextract"
)

type dependencyPairs struct {
	h [][2]string
	p [][2]string
}

// BuildDependencyReverseIndex computes, for each type in typeNames, which di.xml
// config keys are consulted during argument resolution, then builds two reverse
// indexes:
//
//   - hierarchyRev[K] → type names that access K in type_configs or virtual_types
//   - prefRev[K]      → type names that have K as a constructor type hint or as an object argument value
//
// Used by OPT-DELTA to compute the per-area affected set without running the full
// resolver 25K × 7 times. Owner lists are in typeNames order.
func BuildDependencyReverseIndex(
	typeNames []string,
	classMap map[string]*phpextract.ClassInfo,
	diConfig *dixml.DiConfig,
) (map[string][]string, map[string][]string) {
	// Compute per-type (key → owner) pairs in parallel, then merge serially.
	pairs := par.Map(typeNames, func(typeName string) dependencyPairs {
		owner := normalize(typeName)
		hKeys, pKeys := configDependencyKeysForType(owner, classMap, diConfig)
		var out dependencyPairs
		for _, k := range sortedSetKeys(hKeys) {
			out.h = append(out.h, [2]string{k, owner})
		}
		for _, k := range sortedSetKeys(pKeys) {
			out.p = append(out.p, [2]string{k, owner})
		}
		return out
	})

	hierarchyRev := map[string][]string{}
	prefRev := map[string][]string{}
	for _, pr := range pairs {
		for _, kv := range pr.h {
			hierarchyRev[kv[0]] = append(hierarchyRev[kv[0]], kv[1])
		}
		for _, kv := range pr.p {
			prefRev[kv[0]] = append(prefRev[kv[0]], kv[1])
		}
	}
	return hierarchyRev, prefRev
}

func sortedSetKeys(set map[string]struct{}) []string {
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// extendsChainFor returns the PHP extends chain of concrete, root-ancestor first.
func extendsChainFor(concrete string, classMap map[string]*phpextract.ClassInfo) []string {
	var chain []string
	cursor := concrete
	seen := map[string]struct{}{}
	for cursor != "" {
		if _, ok := seen[cursor]; ok {
			break
		}
		seen[cursor] = struct{}{}
		chain = append(chain, cursor)
		info, ok := classMap[cursor]
		if !ok || info.Extends == nil {
			break
		}
		cursor = normalize(*info.Extends)
	}
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	return chain
}

// classHierarchyFor expands an extends chain with the interfaces "new" to each
// class level (inserted before the class), mirroring PHP ClassReader::getParents.
func classHierarchyFor(extendsChain []string, classMap map[string]*phpextract.ClassInfo) []string {
	var hierarchy []string
	parentImplements := map[string]struct{}{}
	for _, className := range extendsChain {
		if info, ok := classMap[className]; ok {
			classImplements := make(map[string]struct{}, len(info.Implements))
			for _, i := range info.Implements {
				classImplements[normalize(i)] = struct{}{}
			}
			var newIfaces []string
			for i := range classImplements {
				if _, inParent := parentImplements[i]; !inParent {
					newIfaces = append(newIfaces, i)
				}
			}
			sort.Strings(newIfaces) // stable ordering
			hierarchy = append(hierarchy, newIfaces...)
			parentImplements = classImplements
		}
		hierarchy = append(hierarchy, className)
	}
	return hierarchy
}

// configDependencyKeysForType computes the set of di.xml config keys a type
// accesses during argument resolution. Mirrors the hierarchy walk in
// mergedDiArgumentsForTypeName but collects keys instead of building args.
// Also collects constructor type hints for preference deps.
func configDependencyKeysForType(
	typeName string,
	classMap map[string]*phpextract.ClassInfo,
	diConfig *dixml.DiConfig,
) (map[string]struct{}, map[string]struct{}) {
	hierarchyKeys := map[string]struct{}{}
	prefKeys := map[string]struct{}{}

	// Walk the VT chain; every step accesses virtual_types[entry].
	vchain := virtualTypeChain(typeName, diConfig)
	for _, entry := range vchain {
		hierarchyKeys[entry] = struct{}{}
	}
	last := typeName
	if len(vchain) > 0 {
		last = vchain[len(vchain)-1]
	}
	concrete := normalize(last)

	extendsChain := extendsChainFor(concrete, classMap)
	classHierarchy := classHierarchyFor(extendsChain, classMap)
	if normalize(typeName) != concrete {
		classHierarchy = append(classHierarchy, normalize(typeName))
	}

	// For each hierarchy entry, walk its VT chain and record all entries as dependency keys.
	// Object values of configured arguments resolve through preferences as well (e.g. the
	// adminhtml preference CsrfRequestValidator -> BackendValidator used by RequestValidator).
	for _, ancestor := range classHierarchy {
		for _, entry := range virtualTypeChain(ancestor, diConfig) {
			hierarchyKeys[entry] = struct{}{}
			for _, arg := range diConfig.GetArguments(entry) {
				collectObjectArgumentKeys(arg, prefKeys)
			}
		}
	}

	// Collect preference keys: constructor type hints (conservatively includes optional params).
	if info := classInfoWithInheritedConstructor(concrete, classMap); info != nil {
		if info.Constructor != nil {
			for _, param := range info.Constructor.Params {
				if param.TypeHint == nil {
					continue
				}
				if th, ok := firstNonNullClassTypeHintArm(*param.TypeHint, info.Namespace); ok {
					prefKeys[th] = struct{}{}
				}
			}
		}
	}

	return hierarchyKeys, prefKeys
}

func collectObjectArgumentKeys(arg *dixml.Argument, keys map[string]struct{}) {
	switch arg.Kind {
	case dixml.ArgObject:
		if name := normalize(arg.Value); name != "" {
			keys[name] = struct{}{}
		}
	case dixml.ArgArray:
		for i := range arg.Items {
			collectObjectArgumentKeys(&arg.Items[i], keys)
		}
	}
}

// ResolveAllArguments resolves constructor arguments for all classes.
//
// Returns a map of FQCN → []ResolvedArg (classes with no resolved args are omitted).
func ResolveAllArguments(
	classMap map[string]*phpextract.ClassInfo,
	diConfig *dixml.DiConfig,
	constMap map[string]string,
) map[string][]ResolvedArg {
	result := map[string][]ResolvedArg{}
	for fqcn, info := range classMap {
		resolved := ResolveForClass(fqcn, info, classMap, diConfig, constMap)
		if len(resolved) > 0 {
			result[fqcn] = resolved
		}
	}
	return result
}

type namedResolved struct {
	name string
	args []ResolvedArg
}

// ResolveAllArgumentsForNamedTypes resolves constructor arguments for an explicit
// set of type names.
//
// Unlike ResolveAllArguments, this supports names that are not present in
// classMap (for example virtual types and generated artifacts) by falling
// back to their resolved instance type when possible.
// baseClassFqcns is the set of FQCNs from the source PHP scan (not generated artifacts).
// PHP emits NULL only for source concrete classes with empty resolved args, not for
// generated classes (interceptors, factories, proxies) or types missing from the scan.
func ResolveAllArgumentsForNamedTypes(
	typeNames []string,
	classMap map[string]*phpextract.ClassInfo,
	baseClassFqcns map[string]struct{},
	diConfig *dixml.DiConfig,
	constMap map[string]string,
) map[string][]ResolvedArg {
	results := par.FilterMap(typeNames, func(typeName string) (namedResolved, bool) {
		name := strings.TrimLeft(typeName, "\\")
		cls, inMap := classMap[name]
		// PHP never emits argument entries for pure interfaces or abstract classes.
		if inMap && (cls.Kind == phpextract.KindInterface || cls.Kind == phpextract.KindAbstractClass) {
			return namedResolved{}, false
		}

		// For unscanned preference keys PHP emits NULL (empty args). Other unscanned
		// <type> entries, like library classes, get no entry, so that Magento resolves
		// their constructor at runtime.
		// Virtual types are not in class_map but have their own resolution path below.
		_, isVT := diConfig.VirtualTypes[name]
		if !inMap && !isVT {
			looksLikeInterface := strings.HasSuffix(name, "Interface")
			isGenerated := strings.HasSuffix(name, "Interceptor") ||
				strings.HasSuffix(name, "Factory") ||
				strings.HasSuffix(name, "Proxy")
			_, hasTC := diConfig.TypeConfigs[name]
			_, isPreference := diConfig.Preferences[name]
			if !looksLikeInterface && !isGenerated && hasTC && isPreference {
				return namedResolved{typeName, []ResolvedArg{}}, true
			}
			return namedResolved{}, false
		}

		resolved := resolveForTypeName(typeName, classMap, diConfig, constMap)
		if len(resolved) == 0 {
			// PHP emits NULL for source concrete classes, traits, AND virtual types with
			// no resolved constructor args. It does NOT emit NULL for generated artifacts
			// (interceptors, factories, proxies) or unknown non-VT types.
			isSourceClasslike := false
			if inMap && (cls.Kind == phpextract.KindClass || cls.Kind == phpextract.KindTrait) {
				_, isSourceClasslike = baseClassFqcns[name]
			}
			if !isSourceClasslike && !isVT {
				return namedResolved{}, false
			}
		}
		return namedResolved{typeName, resolved}, true
	})

	out := make(map[string][]ResolvedArg, len(results))
	for _, r := range results {
		out[r.name] = r.args
	}
	return out
}

// ResolveForClass resolves constructor args for a single class.
func ResolveForClass(
	fqcn string,
	info *phpextract.ClassInfo,
	classMap map[string]*phpextract.ClassInfo,
	diConfig *dixml.DiConfig,
	constMap map[string]string,
) []ResolvedArg {
	diArgs := mergedDiArgumentsForTypeName(fqcn, classMap, diConfig)
	diArgMap := make(map[string]*dixml.Argument, len(diArgs))
	for i := range diArgs {
		diArgMap[argumentName(&diArgs[i])] = &diArgs[i]
	}
	if info.Constructor == nil {
		return []ResolvedArg{}
	}
	ctor := info.Constructor

	resolved := make([]ResolvedArg, 0, len(ctor.Params))

	for _, param := range ctor.Params {
		typeHint, hasTypeHint := "", false
		if param.TypeHint != nil {
			typeHint, hasTypeHint = firstNonNullClassTypeHintArm(*param.TypeHint, info.Namespace)
		}

		// Check if di.xml overrides this param
		if diArg, ok := diArgMap[param.Name]; ok {
			var value ResolvedArgValue
			if hasTypeHint {
				value = resolveConfiguredInstanceArgument(diArg, diConfig, constMap)
			} else {
				value = resolveConfiguredNonObjectArgument(diArg, param.DefaultValue, diConfig, constMap)
			}
			resolved = append(resolved, ResolvedArg{Name: param.Name, Resolved: value})
			continue
		}

		// Magento precedence:
		// 1) non-required param => default value (non-object argument)
		// 2) required typed param => instance argument
		// 3) fallback => null
		var value ResolvedArgValue
		switch {
		case param.IsVariadic:
			value = ResolvedArgValue{Kind: RNull}
		case param.IsOptional:
			value = resolveNonObjectDefault(param.DefaultValue, constMap)
		case hasTypeHint:
			concrete := diConfig.GetPreference(typeHint)
			// PHP's ArgumentsResolver.getInstanceArgument() calls isShared() on the
			// TYPE HINT as-is (not the resolved concrete). So TransactionManagerInterface
			// with no shared=false entry → _i_, even if the concrete TransactionManager
			// has shared=false. Only the hint's own shared config matters on this path.
			if diConfig.IsShared(typeHint) {
				value = ResolvedArgValue{Kind: RSharedInstance, Instance: concrete}
			} else {
				value = ResolvedArgValue{Kind: RNonSharedInstance, Instance: concrete}
			}
		default:
			value = ResolvedArgValue{Kind: RNull}
		}

		resolved = append(resolved, ResolvedArg{Name: param.Name, Resolved: value})
	}

	return resolved
}

func resolveDiArgsList(diArgs []dixml.Argument, diConfig *dixml.DiConfig, constMap map[string]string) []ResolvedArg {
	out := make([]ResolvedArg, 0, len(diArgs))
	for i := range diArgs {
		out = append(out, ResolvedArg{
			Name:     argumentName(&diArgs[i]),
			Resolved: resolveDiArgument(&diArgs[i], diConfig, constMap),
		})
	}
	return out
}

func resolveForTypeName(
	typeName string,
	classMap map[string]*phpextract.ClassInfo,
	diConfig *dixml.DiConfig,
	constMap map[string]string,
) []ResolvedArg {
	normalized := normalize(typeName)
	_, isVirtual := diConfig.VirtualTypes[normalized]

	// Interceptor alias collision handling:
	// When `Foo\Bar\Interceptor` is the interception alias for `Foo\Bar`,
	// resolve constructor shape from `Foo\Bar` rather than from any real class
	// named `Foo\Bar\Interceptor` (for example setup code generator classes).
	if baseType, ok := strings.CutSuffix(normalized, "\\Interceptor"); ok {
		isInterceptionAlias := false
		if to, ok := diConfig.Preferences[baseType]; ok {
			isInterceptionAlias = normalize(to) == normalized
		}
		if isInterceptionAlias {
			if info := classInfoWithInheritedConstructor(baseType, classMap); info != nil {
				return ResolveForClass(baseType, info, classMap, diConfig, constMap)
			}
		}
	}

	if info := classInfoWithInheritedConstructor(normalized, classMap); info != nil {
		if info.Constructor == nil && isVirtual {
			diArgs := mergedDiArgumentsForTypeName(normalized, classMap, diConfig)
			if len(diArgs) > 0 {
				return resolveDiArgsList(diArgs, diConfig, constMap)
			}
		}
		return ResolveForClass(normalized, info, classMap, diConfig, constMap)
	}

	instanceType := normalize(diConfig.GetInstanceType(normalized))
	if instanceType != normalized {
		if info := classInfoWithInheritedConstructor(instanceType, classMap); info != nil {
			// Keep constructor shape from resolved concrete type, but resolve
			// DI overrides against the requested logical type name.
			info.Fqcn = normalized
			if info.Constructor == nil && isVirtual {
				diArgs := mergedDiArgumentsForTypeName(normalized, classMap, diConfig)
				if len(diArgs) > 0 {
					return resolveDiArgsList(diArgs, diConfig, constMap)
				}
			}
			return ResolveForClass(normalized, info, classMap, diConfig, constMap)
		}
	}

	if !isVirtual {
		return []ResolvedArg{}
	}

	diArgs := mergedDiArgumentsForTypeName(normalized, classMap, diConfig)
	if len(diArgs) == 0 {
		return []ResolvedArg{}
	}
	return resolveDiArgsList(diArgs, diConfig, constMap)
}

// classInfoWithInheritedConstructor returns a (shallow) copy of the class info
// for fqcn, with the constructor inherited from the nearest ancestor that has
// one when the class itself declares none. Returns nil if fqcn is unknown.
func classInfoWithInheritedConstructor(fqcn string, classMap map[string]*phpextract.ClassInfo) *phpextract.ClassInfo {
	src, ok := classMap[fqcn]
	if !ok {
		return nil
	}
	info := *src
	if info.Constructor != nil {
		return &info
	}
	seen := map[string]struct{}{}
	cursor := info.Extends
	for cursor != nil {
		parent := *cursor
		if _, dup := seen[parent]; dup {
			break
		}
		seen[parent] = struct{}{}
		parentInfo, ok := classMap[parent]
		if !ok {
			break
		}
		if parentInfo.Constructor != nil {
			info.Constructor = parentInfo.Constructor
			break
		}
		cursor = parentInfo.Extends
	}
	return &info
}

func mergedDiArgumentsForTypeName(
	typeName string,
	classMap map[string]*phpextract.ClassInfo,
	diConfig *dixml.DiConfig,
) []dixml.Argument {
	// Build the full type chain: PHP class hierarchy (root→leaf) followed by
	// the virtual-type chain for each entry.  More-specific types override
	// less-specific ones, so we process from least specific to most specific.
	//
	// PHP's ArgumentsResolver walks the class hierarchy the same way: a
	// <type name="Parent"> di.xml override is inherited by all subclasses
	// unless the subclass declares its own override for that argument name.
	//
	// Additionally, PHP's Config::_collectConfiguration also recurses into
	// implemented interfaces (via ClassReader::getParents which returns
	// [parentClass, ...new_interfaces] or [null, ...interfaces]).  This means
	// arguments registered on an interface (e.g. CommandListInterface) flow
	// into the concrete preference class (e.g. CommandList).  We mirror this
	// by inserting each class's "new" interfaces (not already in parent) just
	// before the class in the hierarchy, giving interfaces lower priority than
	// the class's own arguments.

	// 1. Collect the PHP extends chain for the concrete class that `typeName`
	//    resolves to.  The chain is ordered root-ancestor-first.
	vchain := virtualTypeChain(typeName, diConfig)
	last := typeName
	if len(vchain) > 0 {
		last = vchain[len(vchain)-1]
	}
	concrete := normalize(last)

	extendsChain := extendsChainFor(concrete, classMap)

	// 1b. Expand extends_chain to include interfaces "new" to each class level.
	classHierarchy := classHierarchyFor(extendsChain, classMap)

	// 2. If `typeName` is a virtual type or differs from `concrete`, append it
	//    at the end so its own virtual-type chain has the highest priority.
	if normalize(typeName) != concrete {
		classHierarchy = append(classHierarchy, normalize(typeName))
	}

	// 3. For each entry in the hierarchy, walk its virtual-type chain and merge
	//    arguments (later entries / more-specific names override earlier ones).
	//    For Array arguments, recursively merge items (matching PHP's array_replace_recursive
	//    semantics) rather than replacing — this is critical for arguments like `commands`
	//    that are contributed by many di.xml files across many modules.
	var merged []dixml.Argument
	byName := map[string]int{}

	for _, ancestor := range classHierarchy {
		chain := virtualTypeChain(ancestor, diConfig)
		for ci := len(chain) - 1; ci >= 0; ci-- {
			for _, arg := range diConfig.GetArguments(chain[ci]) {
				name := argumentName(arg)
				if idx, ok := byName[name]; ok {
					mergeArgumentInto(&merged[idx], arg)
				} else {
					byName[name] = len(merged)
					merged = append(merged, arg.Clone())
				}
			}
		}
	}

	return merged
}

// mergeArgumentInto merges src into dst.
// For Array arguments both sides are merged recursively by item name (same-name item wins src).
// All other types: src replaces dst.
func mergeArgumentInto(dst *dixml.Argument, src *dixml.Argument) {
	if dst.Kind == dixml.ArgArray && src.Kind == dixml.ArgArray {
		for si := range src.Items {
			srcItem := &src.Items[si]
			name := argumentName(srcItem)
			found := -1
			for di := range dst.Items {
				if argumentName(&dst.Items[di]) == name {
					found = di
					break
				}
			}
			if found >= 0 {
				mergeArgumentInto(&dst.Items[found], srcItem)
			} else {
				dst.Items = append(dst.Items, srcItem.Clone())
			}
		}
		return
	}
	*dst = src.Clone()
}

func virtualTypeChain(typeName string, diConfig *dixml.DiConfig) []string {
	var chain []string
	seen := map[string]struct{}{}
	current := normalize(typeName)
	for {
		if _, ok := seen[current]; ok {
			break
		}
		seen[current] = struct{}{}
		chain = append(chain, current)
		vt, ok := diConfig.VirtualTypes[current]
		if !ok {
			break
		}
		next := normalize(vt.TypeName)
		if next == "" || next == current {
			break
		}
		current = next
	}
	return chain
}

func normalize(s string) string {
	return strings.TrimLeft(strings.TrimSpace(s), "\\")
}

var nonClassTypes = map[string]struct{}{
	"null": {}, "false": {}, "true": {}, "int": {}, "float": {}, "string": {}, "bool": {},
	"array": {}, "callable": {}, "mixed": {}, "void": {}, "never": {}, "self": {},
	"parent": {}, "static": {},
}

func firstNonNullClassTypeHintArm(typeHint, namespace string) (string, bool) {
	for _, raw := range strings.Split(typeHint, "|") {
		arm := strings.TrimLeft(strings.TrimLeft(strings.TrimSpace(raw), "?"), "\\")
		if arm == "" {
			continue
		}
		if _, ok := nonClassTypes[arm]; ok {
			continue
		}
		// Magento's ScalarTypesProvider does not include PHP's object/iterable
		// pseudo-types. ArgumentsReader therefore namespace-resolves them.
		if (arm == "object" || arm == "iterable") && namespace != "" {
			return namespace + "\\" + arm, true
		}
		return arm, true
	}
	return "", false
}

func resolveDiArgument(arg *dixml.Argument, diConfig *dixml.DiConfig, constMap map[string]string) ResolvedArgValue {
	switch arg.Kind {
	case dixml.ArgObject:
		name := normalize(arg.Value)
		// Virtual types are usually kept as their VT alias in arguments.
		// However, if DI config declares an explicit preference for that alias
		// (e.g. adminhtml CsrfRequestValidator -> BackendValidator), PHP resolves
		// to the preferred concrete type.
		_, isVirtualType := diConfig.VirtualTypes[name]
		_, hasExplicitPreference := diConfig.Preferences[name]
		if !hasExplicitPreference {
			_, hasExplicitPreference = diConfig.PreferenceKeysLc[asciiLower(name)]
		}
		// For real class / interface references, apply the full preference chain
		// (including interception preferences so intercepted concretes become \Interceptor).
		var concrete string
		if isVirtualType && !hasExplicitPreference {
			concrete = name
		} else {
			concrete = diConfig.GetPreference(arg.Value)
		}
		var isShared bool
		if arg.Shared != nil {
			isShared = *arg.Shared
		} else {
			isShared = diConfig.IsShared(concrete)
		}
		if isShared {
			return ResolvedArgValue{Kind: RSharedInstance, Instance: concrete}
		}
		return ResolvedArgValue{Kind: RNonSharedInstance, Instance: concrete}
	case dixml.ArgString:
		return scalarValue(ResolvedScalar{Kind: ScalarString, Str: arg.Value})
	case dixml.ArgBoolean:
		return scalarValue(ResolvedScalar{Kind: ScalarBool, Bool: arg.BoolValue})
	case dixml.ArgNumber:
		return scalarValue(ResolvedScalar{Kind: ScalarNumber, Str: arg.Value})
	case dixml.ArgNull:
		return ResolvedArgValue{Kind: RNull}
	case dixml.ArgArray:
		items := arg.Items
		// Sort items by sortOrder (stable: items with equal sortOrder keep their
		// di.xml merge order). This mirrors PHP's SortItems::sortItems() which is
		// called after each _collectConfiguration merge step.
		hasAnySortOrder := false
		for i := range items {
			if items[i].SortOrder != 0 {
				hasAnySortOrder = true
				break
			}
		}
		sortedItems := make([]*dixml.Argument, len(items))
		for i := range items {
			sortedItems[i] = &items[i]
		}
		if hasAnySortOrder {
			sort.SliceStable(sortedItems, func(a, b int) bool {
				return sortedItems[a].SortOrder < sortedItems[b].SortOrder
			})
		}
		if isConfiguredArgumentArray(items) {
			resolvedItems := make([]ResolvedArg, 0, len(sortedItems))
			for _, item := range sortedItems {
				resolvedItems = append(resolvedItems, ResolvedArg{
					Name:     argumentName(item),
					Resolved: resolveDiArgument(item, diConfig, constMap),
				})
			}
			return ResolvedArgValue{Kind: RArray, Array: resolvedItems}
		}
		values := make([]ResolvedArrayItem, 0, len(sortedItems))
		for _, item := range sortedItems {
			values = append(values, ResolvedArrayItem{
				Name:  argumentName(item),
				Value: resolvePlainArrayValue(item),
			})
		}
		return ResolvedArgValue{Kind: RPlainArray, PlainArray: values}
	case dixml.ArgInit:
		return ResolvedArgValue{
			Kind:    RGlobalArgRef,
			ArgName: resolvePhpConstantExpr(arg.Value, constMap),
			Default: nil,
		}
	case dixml.ArgConst:
		return scalarValue(ResolvedScalar{Kind: ScalarString, Str: arg.Value})
	}
	return ResolvedArgValue{Kind: RNull}
}

func scalarValue(s ResolvedScalar) ResolvedArgValue {
	return ResolvedArgValue{Kind: RScalar, Scalar: s}
}

func arrScalar(s ResolvedScalar) ResolvedArrayValue {
	return ResolvedArrayValue{Kind: RArrScalar, Scalar: s}
}

func resolveConfiguredInstanceArgument(arg *dixml.Argument, diConfig *dixml.DiConfig, constMap map[string]string) ResolvedArgValue {
	return resolveDiArgument(arg, diConfig, constMap)
}

func resolveConfiguredNonObjectArgument(
	arg *dixml.Argument,
	constructorDefault *string,
	diConfig *dixml.DiConfig,
	constMap map[string]string,
) ResolvedArgValue {
	switch arg.Kind {
	case dixml.ArgObject:
		// When constructor param is non-object but di.xml provides xsi:type="object",
		// PHP serializes it as scalar payload: ['_v_' => ['instance' => 'FQCN']].
		return ResolvedArgValue{Kind: RPlainArray, PlainArray: []ResolvedArrayItem{{
			Name:  "instance",
			Value: arrScalar(ResolvedScalar{Kind: ScalarString, Str: normalize(arg.Value)}),
		}}}
	case dixml.ArgInit:
		var def *string
		if constructorDefault != nil {
			// _d_: constructor default is raw PHP source (e.g. `'default'`) — unquote it
			trimmed := strings.TrimSpace(*constructorDefault)
			if trimmed == "" || asciiEqualFold(trimmed, "null") {
				def = nil
			} else if s, ok := parseQuotedPhpString(trimmed); ok {
				def = &s
			} else {
				t := trimmed
				def = &t
			}
		}
		return ResolvedArgValue{
			Kind: RGlobalArgRef,
			// _a_: resolve PHP class constant expressions (e.g. ClassName::CONST_NAME → "MAGE_MODE")
			ArgName: resolvePhpConstantExpr(arg.Value, constMap),
			Default: def,
		}
	}
	return resolveDiArgument(arg, diConfig, constMap)
}

// resolvePhpConstantExpr resolves a PHP constant expression of the form
// `ClassName::CONST_NAME` to its actual value using the pre-built constMap.
// If the expression is not in that form (or has no match), the raw string is
// returned unchanged.
func resolvePhpConstantExpr(expr string, constMap map[string]string) string {
	normalized := strings.TrimLeft(strings.TrimSpace(expr), "\\")
	if resolved, ok := constMap[normalized]; ok {
		return resolved
	}
	return normalized
}

func resolveNonObjectDefault(defaultValue *string, constMap map[string]string) ResolvedArgValue {
	if defaultValue == nil {
		return ResolvedArgValue{Kind: RNull}
	}
	trimmed := strings.TrimSpace(*defaultValue)
	if trimmed == "" || asciiEqualFold(trimmed, "null") {
		return ResolvedArgValue{Kind: RNull}
	}
	if asciiEqualFold(trimmed, "true") {
		return scalarValue(ResolvedScalar{Kind: ScalarBool, Bool: true})
	}
	if asciiEqualFold(trimmed, "false") {
		return scalarValue(ResolvedScalar{Kind: ScalarBool, Bool: false})
	}
	if trimmed == "[]" {
		return ResolvedArgValue{Kind: RPlainArray, PlainArray: []ResolvedArrayItem{}}
	}
	// PHP reflection worker emits `__json__:<json>` for array defaults so we
	// get the resolved values rather than constant expressions.
	if jsonStr, ok := strings.CutPrefix(trimmed, "__json__:"); ok {
		if v, err := ojson.ParseString(jsonStr); err == nil && jsonNumbersInRange(v) {
			return ResolvedArgValue{Kind: RPlainArray, PlainArray: jsonToPlainArrayItems(v)}
		}
	}
	if items, ok := parsePhpArrayDefault(trimmed); ok {
		return ResolvedArgValue{Kind: RPlainArray, PlainArray: items}
	}
	if s, ok := parseQuotedPhpString(trimmed); ok {
		return scalarValue(ResolvedScalar{Kind: ScalarString, Str: s})
	}
	if isNumericLiteral(trimmed) {
		return scalarValue(ResolvedScalar{Kind: ScalarNumber, Str: trimmed})
	}
	// Bare PHP constant (e.g. MCRYPT_BLOWFISH, SORT_REGULAR) — look up in const_map,
	// which is pre-seeded from PHP's get_defined_constants() at startup.
	normalized := strings.TrimLeft(trimmed, "\\")
	if resolved, ok := constMap[normalized]; ok {
		return scalarValue(ResolvedScalar{Kind: ScalarString, Str: resolved})
	}
	return scalarValue(ResolvedScalar{Kind: ScalarString, Str: trimmed})
}

func jsonToPlainArrayItems(v *ojson.Value) []ResolvedArrayItem {
	switch v.Kind {
	case ojson.Object:
		out := make([]ResolvedArrayItem, 0, len(v.Keys))
		for _, k := range v.Keys {
			out = append(out, ResolvedArrayItem{Name: k, Value: jsonToPlainArrayValue(v.Fields[k])})
		}
		return out
	case ojson.Array:
		out := make([]ResolvedArrayItem, 0, len(v.Arr))
		for i, e := range v.Arr {
			out = append(out, ResolvedArrayItem{Name: strconv.Itoa(i), Value: jsonToPlainArrayValue(e)})
		}
		return out
	}
	return []ResolvedArrayItem{}
}

func jsonToPlainArrayValue(v *ojson.Value) ResolvedArrayValue {
	switch v.Kind {
	case ojson.String:
		return arrScalar(ResolvedScalar{Kind: ScalarString, Str: v.Str})
	case ojson.Number:
		return arrScalar(ResolvedScalar{Kind: ScalarNumber, Str: serdeNumberString(v.Num)})
	case ojson.Bool:
		return arrScalar(ResolvedScalar{Kind: ScalarBool, Bool: v.Bool})
	case ojson.Null:
		return ResolvedArrayValue{Kind: RArrNull}
	}
	return ResolvedArrayValue{Kind: RArrArray, Items: jsonToPlainArrayItems(v)}
}

// jsonNumbersInRange reports whether every number in v is finite as f64.
// serde_json rejects documents containing out-of-range floats (e.g. 1e400).
func jsonNumbersInRange(v *ojson.Value) bool {
	switch v.Kind {
	case ojson.Number:
		if !serdeIsInteger(v.Num) {
			f, err := strconv.ParseFloat(v.Num, 64)
			if err != nil || math.IsInf(f, 0) {
				return false
			}
		}
	case ojson.Array:
		for _, e := range v.Arr {
			if !jsonNumbersInRange(e) {
				return false
			}
		}
	case ojson.Object:
		for _, k := range v.Keys {
			if !jsonNumbersInRange(v.Fields[k]) {
				return false
			}
		}
	}
	return true
}

func serdeIsInteger(lit string) bool {
	return !strings.ContainsAny(lit, ".eE")
}

// serdeNumberString reproduces serde_json's `Number::to_string()` (without the
// arbitrary_precision feature) for a JSON number literal: integers that fit in
// u64/i64 are printed as integers, everything else is an f64 printed by ryu.
func serdeNumberString(lit string) string {
	if serdeIsInteger(lit) {
		if strings.HasPrefix(lit, "-") {
			if n, err := strconv.ParseInt(lit, 10, 64); err == nil {
				if n == 0 {
					// serde_json parses `-0` as the float -0.0
					return ryuFormat(math.Copysign(0, -1))
				}
				return strconv.FormatInt(n, 10)
			}
		} else if n, err := strconv.ParseUint(lit, 10, 64); err == nil {
			return strconv.FormatUint(n, 10)
		}
	}
	f, err := strconv.ParseFloat(lit, 64)
	if err != nil && !math.IsInf(f, 0) {
		return lit
	}
	return ryuFormat(f)
}

// ryuFormat mirrors `ryu::Buffer::format_finite` for f64.
func ryuFormat(f float64) string {
	if f == 0 {
		if math.Signbit(f) {
			return "-0.0"
		}
		return "0.0"
	}
	var b strings.Builder
	if f < 0 {
		b.WriteByte('-')
		f = -f
	}
	e := strconv.FormatFloat(f, 'e', -1, 64) // d.ddde±XX
	mant, expStr, _ := strings.Cut(e, "e")
	digits := strings.Replace(mant, ".", "", 1)
	exp, _ := strconv.Atoi(expStr)
	length := len(digits)
	kk := exp + 1
	k := kk - length
	switch {
	case k >= 0 && kk <= 16:
		b.WriteString(digits)
		b.WriteString(strings.Repeat("0", kk-length))
		b.WriteString(".0")
	case kk > 0 && kk <= 16:
		b.WriteString(digits[:kk])
		b.WriteByte('.')
		b.WriteString(digits[kk:])
	case kk > -5 && kk <= 0:
		b.WriteString("0.")
		b.WriteString(strings.Repeat("0", -kk))
		b.WriteString(digits)
	case length == 1:
		b.WriteString(digits)
		b.WriteByte('e')
		b.WriteString(strconv.Itoa(kk - 1))
	default:
		b.WriteString(digits[:1])
		b.WriteByte('.')
		b.WriteString(digits[1:])
		b.WriteByte('e')
		b.WriteString(strconv.Itoa(kk - 1))
	}
	return b.String()
}

func parsePhpArrayDefault(input string) ([]ResolvedArrayItem, bool) {
	p := &phpArrayDefaultParser{src: []byte(input)}
	items, ok := p.parseArray()
	if !ok {
		return nil, false
	}
	p.skipWs()
	if !p.isEOF() {
		return nil, false
	}
	return items, true
}

type phpArrayDefaultParser struct {
	src []byte
	pos int
}

func (p *phpArrayDefaultParser) isEOF() bool { return p.pos >= len(p.src) }

func (p *phpArrayDefaultParser) peek() (byte, bool) {
	if p.pos < len(p.src) {
		return p.src[p.pos], true
	}
	return 0, false
}

func (p *phpArrayDefaultParser) peekIs(ch byte) bool {
	c, ok := p.peek()
	return ok && c == ch
}

func (p *phpArrayDefaultParser) skipWs() {
	for {
		c, ok := p.peek()
		if !ok || !isASCIIWhitespace(c) {
			return
		}
		p.pos++
	}
}

func (p *phpArrayDefaultParser) consumeChar(ch byte) bool {
	if p.peekIs(ch) {
		p.pos++
		return true
	}
	return false
}

func (p *phpArrayDefaultParser) consumeBytes(bs string) bool {
	end := p.pos + len(bs)
	if end > len(p.src) {
		return false
	}
	if string(p.src[p.pos:end]) == bs {
		p.pos = end
		return true
	}
	return false
}

func (p *phpArrayDefaultParser) consumeKeywordCI(kw string) bool {
	if !p.startsWithKeywordCI(kw) {
		return false
	}
	p.pos += len(kw)
	return true
}

func (p *phpArrayDefaultParser) startsWithKeywordCI(kw string) bool {
	end := p.pos + len(kw)
	if end > len(p.src) {
		return false
	}
	if !asciiEqualFold(string(p.src[p.pos:end]), kw) {
		return false
	}
	if end < len(p.src) {
		next := p.src[end]
		if isASCIIAlnum(next) || next == '_' {
			return false
		}
	}
	return true
}

func (p *phpArrayDefaultParser) parseArray() ([]ResolvedArrayItem, bool) {
	p.skipWs()
	var closeCh byte
	if p.consumeKeywordCI("array") {
		p.skipWs()
		if !p.consumeChar('(') {
			return nil, false
		}
		closeCh = ')'
	} else if p.consumeChar('[') {
		closeCh = ']'
	} else {
		return nil, false
	}

	items := []ResolvedArrayItem{}
	autoIndex := 0
	for {
		p.skipWs()
		if p.consumeChar(closeCh) {
			break
		}

		first, ok := p.parseValue()
		if !ok {
			return nil, false
		}
		p.skipWs()

		if p.consumeBytes("=>") {
			key, ok := valueToPhpArrayKey(&first)
			if !ok {
				return nil, false
			}
			value, ok := p.parseValue()
			if !ok {
				return nil, false
			}
			items = append(items, ResolvedArrayItem{Name: key, Value: value})
		} else {
			items = append(items, ResolvedArrayItem{Name: strconv.Itoa(autoIndex), Value: first})
			autoIndex++
		}

		p.skipWs()
		if p.consumeChar(',') {
			p.skipWs()
			if p.consumeChar(closeCh) {
				break
			}
			continue
		}
		if p.consumeChar(closeCh) {
			break
		}
		return nil, false
	}
	return items, true
}

func (p *phpArrayDefaultParser) parseValue() (ResolvedArrayValue, bool) {
	p.skipWs()

	if p.peekIs('[') {
		nested, ok := p.parseArray()
		if !ok {
			return ResolvedArrayValue{}, false
		}
		return ResolvedArrayValue{Kind: RArrArray, Items: nested}, true
	}

	if p.startsWithKeywordCI("array") {
		nested, ok := p.parseArray()
		if !ok {
			return ResolvedArrayValue{}, false
		}
		return ResolvedArrayValue{Kind: RArrArray, Items: nested}, true
	}

	if s, ok := p.parseStringLiteral(); ok {
		return arrScalar(ResolvedScalar{Kind: ScalarString, Str: s}), true
	}

	if n, ok := p.parseNumericLiteral(); ok {
		return arrScalar(ResolvedScalar{Kind: ScalarNumber, Str: n}), true
	}

	if p.consumeKeywordCI("true") {
		return arrScalar(ResolvedScalar{Kind: ScalarBool, Bool: true}), true
	}
	if p.consumeKeywordCI("false") {
		return arrScalar(ResolvedScalar{Kind: ScalarBool, Bool: false}), true
	}
	if p.consumeKeywordCI("null") {
		return ResolvedArrayValue{Kind: RArrNull}, true
	}

	if s, ok := p.parseBarewordString(); ok {
		return arrScalar(ResolvedScalar{Kind: ScalarString, Str: s}), true
	}
	return ResolvedArrayValue{}, false
}

func (p *phpArrayDefaultParser) parseStringLiteral() (string, bool) {
	quote, ok := p.peek()
	if !ok || (quote != '\'' && quote != '"') {
		return "", false
	}
	p.pos++ // opening quote

	// Each byte is pushed as a char (Latin-1 interpretation), matching the Rust
	// implementation's `c as char`.
	var out strings.Builder
	escaped := false
	for {
		c, ok := p.peek()
		if !ok {
			break
		}
		p.pos++
		if escaped {
			out.WriteRune(rune(c))
			escaped = false
			continue
		}
		if c == '\\' {
			escaped = true
			continue
		}
		if c == quote {
			return out.String(), true
		}
		out.WriteRune(rune(c))
	}
	return "", false
}

func (p *phpArrayDefaultParser) atTokenEnd(c byte) bool {
	return isASCIIWhitespace(c) || c == ',' || c == ')' || c == ']' ||
		(c == '=' && p.pos+1 < len(p.src) && p.src[p.pos+1] == '>')
}

func (p *phpArrayDefaultParser) parseNumericLiteral() (string, bool) {
	start := p.pos
	first, ok := p.peek()
	if !ok {
		return "", false
	}
	if !(isASCIIDigit(first) || first == '+' || first == '-') {
		return "", false
	}

	for {
		c, ok := p.peek()
		if !ok || p.atTokenEnd(c) {
			break
		}
		p.pos++
	}
	raw := p.src[start:p.pos]
	if !utf8.Valid(raw) {
		return "", false
	}
	token := strings.TrimSpace(string(raw))
	if rustParsesF64(token) {
		return token, true
	}
	p.pos = start
	return "", false
}

func (p *phpArrayDefaultParser) parseBarewordString() (string, bool) {
	start := p.pos
	for {
		c, ok := p.peek()
		if !ok || p.atTokenEnd(c) {
			break
		}
		p.pos++
	}
	if p.pos == start {
		return "", false
	}
	raw := p.src[start:p.pos]
	if !utf8.Valid(raw) {
		return "", false
	}
	token := strings.TrimSpace(string(raw))
	if token == "" {
		return "", false
	}
	return token, true
}

func valueToPhpArrayKey(value *ResolvedArrayValue) (string, bool) {
	switch value.Kind {
	case RArrScalar:
		switch value.Scalar.Kind {
		case ScalarString, ScalarNumber:
			return value.Scalar.Str, true
		case ScalarBool:
			if value.Scalar.Bool {
				return "1", true
			}
			return "0", true
		}
	case RArrNull:
		return "", true
	}
	return "", false
}

func parseQuotedPhpString(input string) (string, bool) {
	if len(input) < 2 {
		return "", false
	}
	if strings.HasPrefix(input, "'") && strings.HasSuffix(input, "'") {
		inner := input[1 : len(input)-1]
		inner = strings.ReplaceAll(inner, "\\\\", "\\")
		inner = strings.ReplaceAll(inner, "\\'", "'")
		return inner, true
	}
	if strings.HasPrefix(input, "\"") && strings.HasSuffix(input, "\"") {
		inner := input[1 : len(input)-1]
		inner = strings.ReplaceAll(inner, "\\\\", "\\")
		inner = strings.ReplaceAll(inner, "\\\"", "\"")
		return inner, true
	}
	return "", false
}

func isNumericLiteral(s string) bool {
	if s == "" {
		return false
	}
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "-") || strings.HasPrefix(s, "+") {
		rest := s[1:]
		if rest == "" {
			return false
		}
		return rustParsesF64(rest)
	}
	return rustParsesF64(s)
}

// rustParsesF64 reports whether Rust's `str::parse::<f64>()` would succeed:
//
//	Sign? ( 'inf' | 'infinity' | 'nan' | Digits ['.' Digits?] | '.' Digits ) ([eE] Sign? Digits)?
//
// (special names case-insensitive; out-of-range values parse to ±inf/0).
func rustParsesF64(s string) bool {
	if s == "" {
		return false
	}
	i := 0
	if s[0] == '+' || s[0] == '-' {
		i = 1
	}
	rest := s[i:]
	if asciiEqualFold(rest, "inf") || asciiEqualFold(rest, "infinity") || asciiEqualFold(rest, "nan") {
		return true
	}
	intDigits := 0
	for i < len(s) && isASCIIDigit(s[i]) {
		i++
		intDigits++
	}
	fracDigits := 0
	if i < len(s) && s[i] == '.' {
		i++
		for i < len(s) && isASCIIDigit(s[i]) {
			i++
			fracDigits++
		}
	}
	if intDigits == 0 && fracDigits == 0 {
		return false
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}
		expDigits := 0
		for i < len(s) && isASCIIDigit(s[i]) {
			i++
			expDigits++
		}
		if expDigits == 0 {
			return false
		}
	}
	return i == len(s)
}

func isConfiguredArgumentArray(items []dixml.Argument) bool {
	for i := range items {
		switch items[i].Kind {
		case dixml.ArgObject, dixml.ArgInit:
			return true
		case dixml.ArgArray:
			if isConfiguredArgumentArray(items[i].Items) {
				return true
			}
		}
	}
	return false
}

func resolvePlainArrayValue(arg *dixml.Argument) ResolvedArrayValue {
	switch arg.Kind {
	case dixml.ArgString:
		return arrScalar(ResolvedScalar{Kind: ScalarString, Str: arg.Value})
	case dixml.ArgBoolean:
		return arrScalar(ResolvedScalar{Kind: ScalarBool, Bool: arg.BoolValue})
	case dixml.ArgNumber:
		return arrScalar(ResolvedScalar{Kind: ScalarNumber, Str: arg.Value})
	case dixml.ArgNull:
		return ResolvedArrayValue{Kind: RArrNull}
	case dixml.ArgConst:
		return arrScalar(ResolvedScalar{Kind: ScalarString, Str: arg.Value})
	case dixml.ArgArray:
		items := make([]ResolvedArrayItem, 0, len(arg.Items))
		for i := range arg.Items {
			items = append(items, ResolvedArrayItem{
				Name:  argumentName(&arg.Items[i]),
				Value: resolvePlainArrayValue(&arg.Items[i]),
			})
		}
		return ResolvedArrayValue{Kind: RArrArray, Items: items}
	// Fallbacks: treat configured-only forms as scalar strings when they
	// unexpectedly appear in a non-configured array branch.
	case dixml.ArgObject, dixml.ArgInit:
		return arrScalar(ResolvedScalar{Kind: ScalarString, Str: arg.Value})
	}
	return ResolvedArrayValue{Kind: RArrNull}
}

func argumentName(arg *dixml.Argument) string { return arg.Name }

func isASCIIWhitespace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\x0C' || c == '\r'
}

func isASCIIDigit(c byte) bool { return c >= '0' && c <= '9' }

func isASCIIAlnum(c byte) bool {
	return isASCIIDigit(c) || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func asciiLowerByte(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + ('a' - 'A')
	}
	return c
}

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		b[i] = asciiLowerByte(c)
	}
	return string(b)
}

func asciiEqualFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		if asciiLowerByte(a[i]) != asciiLowerByte(b[i]) {
			return false
		}
	}
	return true
}
