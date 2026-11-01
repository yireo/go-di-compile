package compiler

import (
	"sort"
	"strings"

	"github.com/yireo/go-di-compile/internal/codegen"
	"github.com/yireo/go-di-compile/internal/dixml"
	"github.com/yireo/go-di-compile/internal/phpextract"
	"github.com/yireo/go-di-compile/internal/resolver"
)

func buildArgumentTypeNames(
	baseClassMap map[string]*phpextract.ClassInfo,
	generatedClassMap map[string]*phpextract.ClassInfo,
	diConfig *dixml.DiConfig,
	interceptors []resolver.InterceptorSpec,
	factories []resolver.FactorySpec,
	proxies []resolver.ProxySpec,
	searchResults []SearchResultsSpec,
	proxyDeferred []ProxyDeferredSpec,
	extensionSpecs []codegen.ExtensionSpec,
) []string {
	_ = generatedClassMap
	names := map[string]struct{}{}

	// Include all scanned source classes (abstract and concrete). Intercepted classes
	// are included so class-level NULL owner entries can be emitted when appropriate.
	// PHP's DI compiler includes abstract classes in the arguments universe.
	// Pre-existing generated classes (interceptors, factories, proxies) are NOT
	// added here; only explicitly-detected generated classes (via spec lists below)
	// are included — adding all generated_class_map keys causes pre-existing
	// generated artifacts that PHP never re-processes to appear as extras.
	for k := range baseClassMap {
		names[k] = struct{}{}
	}
	// Virtual types are part of the argument metadata universe regardless of whether
	// their direct target type is intercepted.
	for k := range diConfig.VirtualTypes {
		names[k] = struct{}{}
	}
	// type_configs: include all configured names.
	for k := range diConfig.TypeConfigs {
		names[k] = struct{}{}
	}

	for _, spec := range interceptors {
		target := strings.TrimLeft(spec.Fqcn, "\\")
		// Only the Interceptor variant appears in arguments, not the concrete class itself.
		names[target+"\\Interceptor"] = struct{}{}
	}

	for _, spec := range factories {
		names[spec.TargetFqcn] = struct{}{}
		names[spec.FactoryFqcn] = struct{}{}
	}
	for _, spec := range proxies {
		names[spec.TargetFqcn] = struct{}{}
		names[spec.ProxyFqcn] = struct{}{}
	}
	for _, spec := range searchResults {
		names[spec.SourceFqcn] = struct{}{}
		names[spec.ResultFqcn] = struct{}{}
	}
	for _, spec := range proxyDeferred {
		names[spec.TargetFqcn] = struct{}{}
		names[spec.ProxyFqcn] = struct{}{}
	}
	for _, spec := range extensionSpecs {
		names[spec.SourceInterfaceFqcn] = struct{}{}
		names[spec.ExtensionInterfaceFqcn] = struct{}{}
		names[spec.ExtensionClassFqcn] = struct{}{}
	}

	return interceptionSortedSet(names)
}

func buildInterceptionTypeNames(
	baseClassMap map[string]*phpextract.ClassInfo,
	generatedClassMap map[string]*phpextract.ClassInfo,
	diConfig *dixml.DiConfig,
	interceptors []resolver.InterceptorSpec,
	factories []resolver.FactorySpec,
	proxies []resolver.ProxySpec,
	searchResults []SearchResultsSpec,
	proxyDeferred []ProxyDeferredSpec,
	extensionSpecs []codegen.ExtensionSpec,
) []string {
	isKnownType := func(name string) bool {
		if _, ok := baseClassMap[name]; ok {
			return true
		}
		if _, ok := generatedClassMap[name]; ok {
			return true
		}
		_, ok := diConfig.VirtualTypes[name]
		return ok
	}

	names := map[string]struct{}{}
	for _, n := range buildArgumentTypeNames(
		baseClassMap,
		generatedClassMap,
		diConfig,
		interceptors,
		factories,
		proxies,
		searchResults,
		proxyDeferred,
		extensionSpecs,
	) {
		names[n] = struct{}{}
	}

	for k := range diConfig.Plugins {
		names[k] = struct{}{}
	}
	for from, to := range diConfig.Preferences {
		if isKnownType(from) {
			names[from] = struct{}{}
		}
		if isKnownType(to) {
			names[to] = struct{}{}
		}
	}

	// PHP's interception.php includes the ORIGINAL (non-Interceptor) class name for every
	// intercepted class — marked true — in addition to ClassName\Interceptor.
	// build_argument_type_names excluded intercepted concretes (they only appear as
	// ClassName\Interceptor in arguments), but we must add them back here so that
	// interception.php has full key coverage of the real class universe.
	for _, spec := range interceptors {
		target := strings.TrimLeft(spec.Fqcn, "\\")
		names[target] = struct{}{}
	}

	return interceptionSortedSet(names)
}

func interceptionSortedSet(set map[string]struct{}) []string {
	sorted := make([]string, 0, len(set))
	for k := range set {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	return sorted
}

func buildDirectInterceptionMap(interceptors []resolver.InterceptorSpec) map[string]string {
	m := make(map[string]string, len(interceptors)+3)
	for _, spec := range interceptors {
		fqcn := strings.TrimLeft(spec.Fqcn, "\\")
		m[fqcn] = fqcn + "\\Interceptor"
	}

	// setup:di:compile always emits these interception preferences. They are
	// required for setup/compiler metadata parity, including the naming
	// collision case where "...\Code\Generator\Interceptor" is both a real
	// class and the intercepted alias for "...\Code\Generator".
	for _, fqcn := range []string{
		"Magento\\Framework\\Interception",
		"Magento\\Framework\\Interception\\Code\\Generator",
		"Magento\\Setup\\Module\\Di\\Code\\Generator",
	} {
		m[fqcn] = fqcn + "\\Interceptor"
	}

	return m
}

func buildInterceptionPreferenceOverrides(diConfig *dixml.DiConfig, directInterceptors map[string]string) map[string]string {
	// Step 1 (PHP PreferencesResolving): recursively resolve each preference
	// value through the existing preference graph.
	// Iterate sorted keys so collisions after normalization are deterministic.
	resolvedPreferences := map[string]string{}
	prefKeys := make([]string, 0, len(diConfig.Preferences))
	for from := range diConfig.Preferences {
		prefKeys = append(prefKeys, from)
	}
	sort.Strings(prefKeys)
	for _, from := range prefKeys {
		to := diConfig.Preferences[from]
		fromNorm := normalizeFqcn(from)
		if _, ok := diConfig.VirtualTypes[fromNorm]; ok {
			continue
		}
		resolved := resolvePreferenceRecursive(to, diConfig.Preferences)
		substituted := resolved
		if v, ok := directInterceptors[resolved]; ok {
			substituted = v
		}
		resolvedPreferences[fromNorm] = substituted
	}

	// Step 2 (PHP InterceptorSubstitution): merge direct class->interceptor map,
	// then let resolved preferences override those entries.
	merged := make(map[string]string, len(directInterceptors)+len(resolvedPreferences))
	for k, v := range directInterceptors {
		merged[k] = v
	}
	for from, to := range resolvedPreferences {
		merged[from] = to
	}

	// Step 3 (PHP InterceptionPreferencesResolving): run recursive preference
	// resolution once more on the merged map.
	snapshot := make(map[string]string, len(merged))
	for k, v := range merged {
		snapshot[k] = v
	}
	for k, v := range merged {
		merged[k] = resolvePreferenceRecursive(v, snapshot)
	}

	// Only emit overrides that change/add values compared to raw di.xml prefs.
	overrides := map[string]string{}
	for from, to := range merged {
		if existing, ok := diConfig.Preferences[from]; ok && normalizeFqcn(existing) == normalizeFqcn(to) {
			continue
		}
		overrides[from] = to
	}

	return overrides
}

func resolvePreferenceRecursive(start string, prefs map[string]string) string {
	visited := map[string]struct{}{}
	current := normalizeFqcn(start)
	for {
		if _, seen := visited[current]; seen {
			return current
		}
		visited[current] = struct{}{}
		next, ok := prefs[current]
		if !ok {
			return current
		}
		nextNorm := normalizeFqcn(next)
		if nextNorm == current {
			return current
		}
		current = nextNorm
	}
}

func normalizeFqcn(value string) string {
	return strings.TrimLeft(strings.TrimSpace(value), "\\")
}

func buildInterceptionRegistry(
	typeNames []string,
	interceptors []resolver.InterceptorSpec,
	proxies []resolver.ProxySpec,
	proxyDeferred []ProxyDeferredSpec,
	diConfig *dixml.DiConfig,
	classMap map[string]*phpextract.ClassInfo,
) map[string]bool {
	interceptedTargets := map[string]struct{}{}
	for _, spec := range interceptors {
		interceptedTargets[strings.TrimLeft(spec.Fqcn, "\\")] = struct{}{}
	}

	// Active plugin owners are intercepted even when no InterceptorSpec file is emitted
	// (e.g. abstract classes/interfaces used only as plugin declaration owners).
	// Normalize the owner name to strip any leading backslash so it matches type_names.
	for owner, plugins := range diConfig.Plugins {
		for _, plugin := range plugins {
			if !plugin.Disabled {
				interceptedTargets[strings.TrimLeft(owner, "\\")] = struct{}{}
				break
			}
		}
	}

	// Virtual types whose target is intercepted are intercepted too. Resolve
	// transitively to cover virtual type chains.
	changed := true
	for changed {
		changed = false
		for vtName, vt := range diConfig.VirtualTypes {
			direct := strings.TrimLeft(vt.TypeName, "\\")
			if _, ok := interceptedTargets[direct]; ok {
				if _, already := interceptedTargets[vtName]; !already {
					interceptedTargets[vtName] = struct{}{}
					changed = true
				}
			}
		}
	}

	// Proxy classes of intercepted targets are also marked intercepted.
	// PHP marks SomeClass\Proxy as true when SomeClass is intercepted because
	// instantiating the proxy would invoke the interceptor chain.
	for _, spec := range proxies {
		target := strings.TrimLeft(spec.TargetFqcn, "\\")
		if _, ok := interceptedTargets[target]; ok {
			interceptedTargets[strings.TrimLeft(spec.ProxyFqcn, "\\")] = struct{}{}
		}
	}
	for _, spec := range proxyDeferred {
		target := strings.TrimLeft(spec.TargetFqcn, "\\")
		if _, ok := interceptedTargets[target]; ok {
			interceptedTargets[strings.TrimLeft(spec.ProxyFqcn, "\\")] = struct{}{}
		}
	}

	// Propagate intercepted status to all classes that implement an intercepted interface.
	// PHP marks a class as intercepted whenever any interface it implements (transitively)
	// has plugins — e.g. Magento\Framework\App\ActionInterface with CustomerNotification
	// propagates to Magento\Backend\App\Action (which implements ActionInterface).
	//
	// Build a reverse-index (interface → implementors) once, then BFS from each newly
	// intercepted seed.
	implementors := map[string][]string{}
	for fqcn, info := range classMap {
		for _, iface := range info.Implements {
			key := strings.TrimLeft(iface, "\\")
			implementors[key] = append(implementors[key], fqcn)
		}
	}
	queue := make([]string, 0, len(interceptedTargets))
	for t := range interceptedTargets {
		queue = append(queue, t)
	}
	sort.Strings(queue)
	for len(queue) > 0 {
		intercepted := queue[0]
		queue = queue[1:]
		for _, implementor := range implementors[intercepted] {
			if _, ok := interceptedTargets[implementor]; !ok {
				interceptedTargets[implementor] = struct{}{}
				queue = append(queue, implementor)
			}
		}
	}

	// Propagate intercepted status up the class inheritance chain.
	// PHP marks abstract/concrete ancestors as intercepted when a descendant
	// class is intercepted (e.g. Magento\Backend\App\Action).
	interceptedSnapshot := interceptionSortedSet(interceptedTargets)
	for _, fqcn := range interceptedSnapshot {
		var cursor *string
		if info, ok := classMap[fqcn]; ok && info.Extends != nil {
			s := strings.TrimLeft(*info.Extends, "\\")
			cursor = &s
		}
		for cursor != nil {
			parent := *cursor
			var next *string
			if info, ok := classMap[parent]; ok && info.Extends != nil {
				n := *info.Extends
				next = &n
			}
			interceptedTargets[parent] = struct{}{}
			cursor = next
		}
	}

	out := make(map[string]bool, len(typeNames))
	for _, name := range typeNames {
		_, intercepted := interceptedTargets[name]
		out[name] = intercepted
	}
	return out
}
