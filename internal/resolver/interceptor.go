package resolver

// TKT-013: Interceptor detection.
//
// A class needs an interceptor when ANY of the following hold:
//  1. It has at least one active (non-disabled) plugin registered in di.xml, OR
//  2. It is a non-abstract, non-final concrete class that inherits (directly or
//     transitively) from a class that needs an interceptor.
//
// Phase 2 (inheritance propagation) ensures that when a parent class is intercepted,
// all concrete subclasses are also intercepted so the plugin system fires correctly
// when those subclasses are instantiated via the DI container.

import (
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/yireo/go-di-compile/internal/dixml"
	"github.com/yireo/go-di-compile/internal/phpextract"
)

const noninterceptableInterface = "Magento\\Framework\\ObjectManager\\NoninterceptableInterface"

// DetectInterceptors builds the list of classes that need interceptors.
func DetectInterceptors(classMap map[string]*phpextract.ClassInfo, diConfig *dixml.DiConfig) []InterceptorSpec {
	// -----------------------------------------------------------------------
	// Phase 1: Classes with direct plugin registrations in di.xml
	// -----------------------------------------------------------------------
	specs := make([]InterceptorSpec, 0)
	directlyIntercepted := map[string]struct{}{}

	// Rust iterates the FxHashMap directly; the duplicate-spec check below
	// depends on insertion order into directlyIntercepted, so iterate sorted
	// owner names for determinism.
	ownerNames := make([]string, 0, len(diConfig.Plugins))
	for k := range diConfig.Plugins {
		ownerNames = append(ownerNames, k)
	}
	sort.Strings(ownerNames)

	for _, ownerName := range ownerNames {
		plugins := diConfig.Plugins[ownerName]
		active := make([]*dixml.Plugin, 0, len(plugins))
		for i := range plugins {
			if !plugins[i].Disabled {
				active = append(active, &plugins[i])
			}
		}
		if len(active) == 0 {
			continue
		}

		// Resolve the concrete type to check is_final
		concrete := diConfig.GetInstanceType(ownerName)
		info, ok := classMap[concrete]
		if !ok {
			info, ok = classMap[ownerName]
		}
		if !ok {
			info = nil
		}

		// Always record in directlyIntercepted so concrete subclasses can inherit
		// via Phase 2. However, only generate an interceptor spec for classes that
		// are "concrete" (non-abstract, non-final, non-interface, non-trait).
		// This matches the PHP compiler's `isConcrete()` check.
		directlyIntercepted[ownerName] = struct{}{}

		// Skip final classes entirely — they can't be subclassed.
		if info != nil && info.IsFinal {
			continue
		}

		// Skip non-concrete: abstract classes, interfaces, traits don't get spec files.
		// Also skip classes that don't exist in classMap (not in scanned PHP files).
		// Skip Proxy-suffix NoninterceptableInterface implementors (generated proxy wrappers);
		// other source classes that implement NoninterceptableInterface (e.g. StructureLazy)
		// still get interceptors per PHP truth.
		isConcrete := false
		if info != nil {
			short := lastNsSegment(ownerName)
			isProxyNoninterceptable := strings.HasSuffix(short, "Proxy") && implementsNoninterceptable(info)
			isConcrete = !info.IsAbstract &&
				info.Kind != phpextract.KindInterface && info.Kind != phpextract.KindTrait &&
				!isProxyNoninterceptable
		}
		if !isConcrete {
			continue
		}

		// When the plugin owner is a virtual type, PHP generates the interceptor for
		// the resolved concrete class, not for the VT name. The VT → Interceptor mapping
		// is handled via instanceTypes, not via area preferences. Using the concrete
		// class fqcn ensures we don't emit spurious VtName → VtName\Interceptor entries
		// in the area config preferences section.
		specFqcn := ownerName
		if _, isVT := diConfig.VirtualTypes[ownerName]; isVT {
			specFqcn = concrete
		}

		// If the concrete fqcn is already directly intercepted (perhaps it has its own
		// plugins registered separately), skip to avoid duplicate specs.
		if specFqcn != ownerName {
			if _, dup := directlyIntercepted[specFqcn]; dup {
				continue
			}
		}

		pluginRefs := make([]PluginRef, 0, len(active))
		for _, p := range active {
			pluginRefs = append(pluginRefs, PluginRef{
				Name:      p.Name,
				TypeName:  p.TypeName,
				SortOrder: p.SortOrder,
			})
		}
		sort.SliceStable(pluginRefs, func(i, j int) bool { return pluginRefs[i].SortOrder < pluginRefs[j].SortOrder })

		// Even for directly intercepted classes, runtime plugin resolution includes
		// plugins declared on ancestors in the extends chain. Use the inherited
		// plugin method surface to avoid dropping parent-plugin methods.
		interceptedMethodNames := deriveInterceptedMethodsFromAncestorPlugins(ownerName, classMap, diConfig)
		var publicMethods []phpextract.MethodSignature
		if len(interceptedMethodNames) == 0 {
			// When plugin class methods cannot be resolved, avoid emitting the full
			// inherited method surface. Fall back to target-declared methods only.
			publicMethods = selectInterceptorMethods(specFqcn, classMap, nil, false)
		} else {
			publicMethods = selectInterceptorMethods(specFqcn, classMap, interceptedMethodNames, true)
		}

		specs = append(specs, InterceptorSpec{
			Fqcn:          specFqcn,
			Plugins:       pluginRefs,
			PublicMethods: publicMethods,
		})
	}

	// -----------------------------------------------------------------------
	// Phase 2: Propagate through inheritance
	//
	// For every concrete (non-abstract, non-final) class in classMap that is
	// NOT already intercepted, walk its `extends` chain. If any ancestor is in
	// the intercepted set, this class also needs an interceptor.
	// -----------------------------------------------------------------------

	// Memoizes: fqcn → bool. The cycle guard makes results potentially
	// order-dependent, so iterate the class map in sorted order.
	ancestorCache := map[string]bool{}

	for _, fqcn := range detectSortedClassKeys(classMap) {
		info := classMap[fqcn]
		// Already directly intercepted — skip.
		if _, ok := directlyIntercepted[fqcn]; ok {
			continue
		}
		// Final classes can never be intercepted.
		if info.IsFinal {
			continue
		}
		// Abstract classes, interfaces, and traits are not instantiated directly; skip.
		if info.IsAbstract {
			continue
		}
		if info.Kind == phpextract.KindInterface || info.Kind == phpextract.KindTrait {
			continue
		}
		// Skip Proxy-suffix classes that implement NoninterceptableInterface — these
		// are generated Proxy wrappers (Layout\Proxy, Cache\Proxy, LoggerProxy, etc.).
		// Source classes like StructureLazy that happen to implement NoninterceptableInterface
		// are NOT skipped; PHP still generates their Interceptor and metadata args.
		shortName := lastNsSegment(fqcn)
		if strings.HasSuffix(shortName, "Proxy") && implementsNoninterceptable(info) {
			continue
		}
		// Check inheritance chain.
		if hasInterceptedAncestor(fqcn, classMap, directlyIntercepted, ancestorCache) {
			inheritedMethodNames := deriveInterceptedMethodsFromAncestorPlugins(fqcn, classMap, diConfig)
			var publicMethods []phpextract.MethodSignature
			if len(inheritedMethodNames) == 0 {
				publicMethods = selectInterceptorMethods(fqcn, classMap, nil, false)
			} else {
				publicMethods = selectInterceptorMethods(fqcn, classMap, inheritedMethodNames, true)
			}
			specs = append(specs, InterceptorSpec{
				Fqcn:          fqcn,
				Plugins:       []PluginRef{}, // resolved at runtime by plugin framework
				PublicMethods: publicMethods,
			})
		}
	}

	sort.SliceStable(specs, func(i, j int) bool { return specs[i].Fqcn < specs[j].Fqcn })
	return specs
}

// lastNsSegment mirrors `split('\\').next_back()`.
func lastNsSegment(fqcn string) string {
	if i := strings.LastIndex(fqcn, "\\"); i >= 0 {
		return fqcn[i+1:]
	}
	return fqcn
}

func implementsNoninterceptable(info *phpextract.ClassInfo) bool {
	for _, iface := range info.Implements {
		if strings.TrimLeft(iface, "\\") == noninterceptableInterface {
			return true
		}
	}
	return false
}

// selectInterceptorMethods: a nil interceptedMethodNames means "no filter".
func selectInterceptorMethods(
	fqcn string,
	classMap map[string]*phpextract.ClassInfo,
	interceptedMethodNames map[string]struct{},
	includeInherited bool,
) []phpextract.MethodSignature {
	var methods []phpextract.MethodSignature
	if includeInherited {
		methods = collectPublicMethodsWithInheritance(fqcn, classMap)
	} else {
		methods = collectPublicMethodsDeclaredOnly(fqcn, classMap)
	}
	out := make([]phpextract.MethodSignature, 0, len(methods))
	for _, m := range methods {
		if !isInterceptableMethod(&m) {
			continue
		}
		if interceptedMethodNames != nil {
			if _, ok := interceptedMethodNames[m.Name]; !ok {
				continue
			}
		}
		out = append(out, m)
	}
	return out
}

func collectPublicMethodsDeclaredOnly(fqcn string, classMap map[string]*phpextract.ClassInfo) []phpextract.MethodSignature {
	info, ok := classMap[fqcn]
	if !ok {
		return nil
	}
	return append([]phpextract.MethodSignature(nil), info.PublicMethods...)
}

func collectPublicMethodsWithInheritance(fqcn string, classMap map[string]*phpextract.ClassInfo) []phpextract.MethodSignature {
	var result []phpextract.MethodSignature
	seen := map[string]struct{}{}
	cursor := &fqcn

	for cursor != nil {
		info, ok := classMap[*cursor]
		if !ok {
			break
		}
		for _, method := range info.PublicMethods {
			if _, dup := seen[method.Name]; !dup {
				seen[method.Name] = struct{}{}
				result = append(result, method)
			}
		}
		cursor = info.Extends
	}

	return result
}

func deriveInterceptedMethodsFromPlugins(
	plugins []PluginRef,
	classMap map[string]*phpextract.ClassInfo,
	diConfig *dixml.DiConfig,
) map[string]struct{} {
	methods := map[string]struct{}{}

	for _, plugin := range plugins {
		resolvedPluginType := diConfig.GetInstanceType(plugin.TypeName)
		pluginInfo, ok := classMap[resolvedPluginType]
		if !ok {
			pluginInfo, ok = classMap[plugin.TypeName]
		}
		if !ok {
			continue
		}

		for _, method := range pluginInfo.PublicMethods {
			if intercepted, ok := pluginMethodToIntercepted(method.Name); ok {
				methods[intercepted] = struct{}{}
			}
		}
	}

	return methods
}

func deriveInterceptedMethodsFromAncestorPlugins(
	fqcn string,
	classMap map[string]*phpextract.ClassInfo,
	diConfig *dixml.DiConfig,
) map[string]struct{} {
	methods := map[string]struct{}{}
	seen := map[string]struct{}{}
	stack := []string{fqcn}

	for len(stack) > 0 {
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if _, dup := seen[current]; dup {
			continue
		}
		seen[current] = struct{}{}

		if plugins, ok := diConfig.Plugins[current]; ok {
			pluginRefs := make([]PluginRef, 0, len(plugins))
			for _, p := range plugins {
				if p.Disabled {
					continue
				}
				pluginRefs = append(pluginRefs, PluginRef{
					Name:      p.Name,
					TypeName:  p.TypeName,
					SortOrder: p.SortOrder,
				})
			}
			if len(pluginRefs) > 0 {
				for m := range deriveInterceptedMethodsFromPlugins(pluginRefs, classMap, diConfig) {
					methods[m] = struct{}{}
				}
			}
		}

		if info, ok := classMap[current]; ok {
			if info.Extends != nil {
				stack = append(stack, *info.Extends)
			}
			stack = append(stack, info.Implements...)
		}
	}

	return methods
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
	return strings.ToLower(string(first)) + s[size:], true
}

func isInterceptableMethod(method *phpextract.MethodSignature) bool {
	if method.IsStatic {
		return false
	}
	switch method.Name {
	case "__construct", "__destruct", "__sleep", "__wakeup", "__clone", "_resetState":
		return false
	}
	return true
}

// hasInterceptedAncestor walks the `extends` chain AND all `implements`
// interfaces of fqcn, returning true if any ancestor / interface is in
// interceptedSet. Mirrors Magento's `Relations::getParents()` which includes
// both extends and implements. Uses cache to memoize results.
func hasInterceptedAncestor(
	fqcn string,
	classMap map[string]*phpextract.ClassInfo,
	interceptedSet map[string]struct{},
	cache map[string]bool,
) bool {
	if cached, ok := cache[fqcn]; ok {
		return cached
	}
	// Guard against cycles (insert false first; overwrite on true).
	cache[fqcn] = false

	result := false
	if info, ok := classMap[fqcn]; ok {
		// Collect all parents: extends + implements.
		parents := make([]string, 0, 1+len(info.Implements))
		if info.Extends != nil {
			parents = append(parents, *info.Extends)
		}
		parents = append(parents, info.Implements...)

		for _, parent := range parents {
			if _, ok := interceptedSet[parent]; ok {
				result = true
				break
			}
			if hasInterceptedAncestor(parent, classMap, interceptedSet, cache) {
				result = true
				break
			}
		}
	}
	// Overwrite the guard entry.
	cache[fqcn] = result
	return result
}
