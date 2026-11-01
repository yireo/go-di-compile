package compiler

import (
	"sort"
	"strings"

	"github.com/yireo/go-di-compile/internal/dixml"
	"github.com/yireo/go-di-compile/internal/phpextract"
	"github.com/yireo/go-di-compile/internal/resolver"
)

func syntheticFactoryClassInfo(factoryFqcn string) *phpextract.ClassInfo {
	normalized := strings.TrimLeft(factoryFqcn, `\`)
	targetFqcn := strings.TrimSuffix(normalized, "Factory")
	escapedTarget := strings.ReplaceAll(targetFqcn, `\`, `\\`)
	namespace, name := specsSplitFqcn(normalized)

	return &phpextract.ClassInfo{
		Path:       "__generated__/factory.php",
		Namespace:  namespace,
		Name:       name,
		Fqcn:       normalized,
		Kind:       phpextract.KindClass,
		Extends:    nil,
		Implements: []string{},
		Constructor: &phpextract.Constructor{
			Params: []phpextract.ConstructorParam{
				{
					Name:         "objectManager",
					TypeHint:     phpextract.StrPtr(`Magento\Framework\ObjectManagerInterface`),
					IsOptional:   false,
					DefaultValue: nil,
				},
				{
					Name:         "instanceName",
					TypeHint:     nil,
					IsOptional:   true,
					DefaultValue: phpextract.StrPtr(`'\\` + escapedTarget + `'`),
				},
			},
		},
		IsAbstract: false,
		IsFinal:    false,
		PublicMethods: []phpextract.MethodSignature{{
			Name: "create",
			Params: []phpextract.MethodParam{{
				Name:         "data",
				TypeHint:     phpextract.StrPtr("array"),
				HasDefault:   true,
				DefaultValue: phpextract.StrPtr("[]"),
			}},
			ReturnType: nil,
		}},
	}
}

// specsSplitFqcn mirrors `rsplit_once('\\')` → (namespace, name), falling back
// to ("", fqcn) when there is no namespace separator.
func specsSplitFqcn(fqcn string) (string, string) {
	if pos := strings.LastIndex(fqcn, `\`); pos >= 0 {
		return fqcn[:pos], fqcn[pos+1:]
	}
	return "", fqcn
}

type SearchResultsSpec struct {
	ResultFqcn string
	SourceFqcn string
}

type ProxyDeferredSpec struct {
	ProxyFqcn  string
	TargetFqcn string
}

func detectSearchResultsSpecs(
	classMap map[string]*phpextract.ClassInfo,
	diConfig *dixml.DiConfig,
	factories []resolver.FactorySpec,
	composerIndex *ComposerAutoloadIndex,
) []SearchResultsSpec {
	specs := []SearchResultsSpec{}
	seen := map[string]struct{}{}

	emit := func(resultFqcn string) {
		normalized := strings.TrimLeft(strings.TrimSpace(resultFqcn), `\`)
		if !strings.HasSuffix(normalized, "SearchResults") {
			return
		}
		if _, ok := classMap[normalized]; ok {
			return
		}
		if _, dup := seen[normalized]; dup {
			return
		}
		seen[normalized] = struct{}{}
		sourceFqcn := strings.TrimSuffix(normalized, "SearchResults")
		if sourceFqcn == "" {
			return
		}
		if !classExistsInScanOrComposer(classMap, composerIndex, sourceFqcn) {
			return
		}
		specs = append(specs, SearchResultsSpec{ResultFqcn: normalized, SourceFqcn: sourceFqcn})
	}

	for i := range factories {
		emit(factories[i].TargetFqcn)
	}
	// Sorted for determinism (the result is sorted anyway; `seen` makes the
	// emitted set order-independent).
	forTypes := make([]string, 0, len(diConfig.Preferences))
	for forType := range diConfig.Preferences {
		forTypes = append(forTypes, forType)
	}
	sort.Strings(forTypes)
	for _, forType := range forTypes {
		if strings.HasSuffix(forType, "SearchResultsInterface") {
			emit(diConfig.Preferences[forType])
		}
	}

	sort.SliceStable(specs, func(i, j int) bool { return specs[i].ResultFqcn < specs[j].ResultFqcn })
	return specs
}

func detectProxyDeferredSpecs(
	classMap map[string]*phpextract.ClassInfo,
	factories []resolver.FactorySpec,
	composerIndex *ComposerAutoloadIndex,
) []ProxyDeferredSpec {
	specs := []ProxyDeferredSpec{}
	seen := map[string]struct{}{}

	for i := range factories {
		normalized := strings.TrimLeft(strings.TrimSpace(factories[i].TargetFqcn), `\`)
		if !strings.HasSuffix(normalized, `\ProxyDeferred`) {
			continue
		}
		targetFqcn := strings.TrimSuffix(normalized, `\ProxyDeferred`)
		if targetFqcn == "" {
			continue
		}
		if _, ok := classMap[normalized]; ok {
			continue
		}
		if _, dup := seen[normalized]; dup {
			continue
		}
		seen[normalized] = struct{}{}
		if !classExistsInScanOrComposer(classMap, composerIndex, targetFqcn) {
			continue
		}
		specs = append(specs, ProxyDeferredSpec{ProxyFqcn: normalized, TargetFqcn: targetFqcn})
	}

	sort.SliceStable(specs, func(i, j int) bool { return specs[i].ProxyFqcn < specs[j].ProxyFqcn })
	return specs
}

func classExistsInScanOrComposer(
	classMap map[string]*phpextract.ClassInfo,
	composerIndex *ComposerAutoloadIndex,
	fqcn string,
) bool {
	normalized := strings.TrimLeft(strings.TrimSpace(fqcn), `\`)
	if _, ok := classMap[normalized]; ok {
		return true
	}
	if composerIndex == nil {
		return false
	}
	_, ok := composerIndex.resolveClassPath(normalized)
	return ok
}

func mergePluginsForInterception(
	globalConfigs []*dixml.DiConfig,
	areaConfigs []*dixml.DiConfig,
) map[string][]dixml.Plugin {
	merged := map[string]map[string]*dixml.Plugin{}
	ownerEntry := func(owner string) map[string]*dixml.Plugin {
		m, ok := merged[owner]
		if !ok {
			m = map[string]*dixml.Plugin{}
			merged[owner] = m
		}
		return m
	}

	// Phase 1: global di.xml files — later wins (including disabled overrides).
	for _, cfg := range globalConfigs {
		for owner, plugins := range cfg.Plugins {
			ownerPlugins := ownerEntry(owner)
			for _, plugin := range plugins {
				existing, ok := ownerPlugins[plugin.Name]
				if !ok {
					p := plugin
					ownerPlugins[plugin.Name] = &p
					continue
				}
				if plugin.TypeName == "" {
					// Disabled-only override: preserve type_name, update disabled flag.
					existing.Disabled = plugin.Disabled
					if plugin.SortOrder != 0 {
						existing.SortOrder = plugin.SortOrder
					}
				} else {
					wasDisabled := existing.Disabled
					*existing = plugin
					// PHP sticky-disabled: once disabled, stays disabled.
					if wasDisabled {
						existing.Disabled = true
					}
				}
			}
		}
	}

	// Phase 2: area-specific di.xml files — active plugins can add/re-enable; disables ignored.
	for _, cfg := range areaConfigs {
		for owner, plugins := range cfg.Plugins {
			ownerPlugins := ownerEntry(owner)
			for _, plugin := range plugins {
				if plugin.Disabled {
					// Area-specific disables do not remove globally active plugins.
					continue
				}
				existing, ok := ownerPlugins[plugin.Name]
				if !ok {
					p := plugin
					ownerPlugins[plugin.Name] = &p
					continue
				}
				if existing.Disabled {
					// Plugin disabled globally but active in this area — re-enable.
					*existing = plugin
				}
			}
		}
	}

	out := make(map[string][]dixml.Plugin, len(merged))
	for owner, byName := range merged {
		plugins := make([]dixml.Plugin, 0, len(byName))
		for _, p := range byName {
			plugins = append(plugins, *p)
		}
		sort.SliceStable(plugins, func(i, j int) bool {
			if plugins[i].SortOrder != plugins[j].SortOrder {
				return plugins[i].SortOrder < plugins[j].SortOrder
			}
			return plugins[i].Name < plugins[j].Name
		})
		out[owner] = plugins
	}
	return out
}

func augmentWithComposerPluginOwnerClasses(
	classMap map[string]*phpextract.ClassInfo,
	diConfig *dixml.DiConfig,
	composerIndex *ComposerAutoloadIndex,
) {
	if composerIndex == nil {
		return
	}
	index := composerIndex

	candidates := map[string]struct{}{}
	for owner := range diConfig.Plugins {
		owner = strings.TrimLeft(owner, `\`)
		if _, ok := classMap[owner]; !ok {
			candidates[owner] = struct{}{}
		}
		resolved := diConfig.GetInstanceType(owner)
		if _, ok := classMap[resolved]; !ok {
			candidates[resolved] = struct{}{}
		}
	}
	for _, plugins := range diConfig.Plugins {
		for _, plugin := range plugins {
			pluginType := strings.TrimLeft(plugin.TypeName, `\`)
			if _, ok := classMap[pluginType]; !ok {
				candidates[pluginType] = struct{}{}
			}
			resolvedPluginType := diConfig.GetInstanceType(pluginType)
			if _, ok := classMap[resolvedPluginType]; !ok {
				candidates[resolvedPluginType] = struct{}{}
			}
		}
	}

	// Rust iterates an FxHashSet here; iterate sorted for determinism.
	sorted := make([]string, 0, len(candidates))
	for fqcn := range candidates {
		sorted = append(sorted, fqcn)
	}
	sort.Strings(sorted)

	for _, fqcn := range sorted {
		if _, ok := classMap[fqcn]; ok {
			continue
		}
		path, ok := index.resolveClassPath(fqcn)
		if !ok {
			continue
		}
		if res := phpextract.ExtractFile(path); res.Status == phpextract.ExtractOK && res.Info != nil {
			classMap[res.Info.Fqcn] = res.Info
		}
	}
}

func interceptorTargetInfoWithInheritedConstructor(
	fqcn string,
	classMap map[string]*phpextract.ClassInfo,
) (*phpextract.ClassInfo, bool) {
	normalized := strings.TrimLeft(fqcn, `\`)
	src, ok := classMap[normalized]
	if !ok || src == nil {
		return nil, false
	}
	info := specsCloneClassInfo(src)
	if info.Constructor != nil {
		return info, true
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
		if !ok || parentInfo == nil {
			break
		}
		if parentInfo.Constructor != nil {
			info.Constructor = specsCloneConstructor(parentInfo.Constructor)
			break
		}
		cursor = parentInfo.Extends
	}

	return info, true
}

func targetInfoWithInheritedPublicMethods(
	fqcn string,
	classMap map[string]*phpextract.ClassInfo,
) (*phpextract.ClassInfo, bool) {
	normalized := strings.TrimLeft(fqcn, `\`)
	src, ok := classMap[normalized]
	if !ok || src == nil {
		return nil, false
	}
	info := specsCloneClassInfo(src)
	info.PublicMethods = collectPublicMethodsWithInheritance(normalized, classMap)
	return info, true
}

func collectPublicMethodsWithInheritance(
	fqcn string,
	classMap map[string]*phpextract.ClassInfo,
) []phpextract.MethodSignature {
	methods := []phpextract.MethodSignature{}
	seenNames := map[string]struct{}{}
	seenTypes := map[string]struct{}{}
	stack := []string{fqcn}

	for len(stack) > 0 {
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if _, dup := seenTypes[current]; dup {
			continue
		}
		seenTypes[current] = struct{}{}
		info, ok := classMap[current]
		if !ok || info == nil {
			continue
		}

		for _, method := range info.PublicMethods {
			if _, dup := seenNames[method.Name]; !dup {
				seenNames[method.Name] = struct{}{}
				methods = append(methods, specsCloneMethod(method))
			}
		}

		if info.Extends != nil {
			stack = append(stack, *info.Extends)
		}
		stack = append(stack, info.Implements...)
	}

	return methods
}

// --- deep-copy helpers (Rust `.clone()`) ---

func specsCloneStrPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func specsCloneConstructor(c *phpextract.Constructor) *phpextract.Constructor {
	if c == nil {
		return nil
	}
	params := make([]phpextract.ConstructorParam, len(c.Params))
	for i, p := range c.Params {
		p.TypeHint = specsCloneStrPtr(p.TypeHint)
		p.DefaultValue = specsCloneStrPtr(p.DefaultValue)
		params[i] = p
	}
	return &phpextract.Constructor{Params: params}
}

func specsCloneMethod(m phpextract.MethodSignature) phpextract.MethodSignature {
	m.ReturnType = specsCloneStrPtr(m.ReturnType)
	if m.Params != nil {
		params := make([]phpextract.MethodParam, len(m.Params))
		for i, p := range m.Params {
			p.TypeHint = specsCloneStrPtr(p.TypeHint)
			p.DefaultValue = specsCloneStrPtr(p.DefaultValue)
			params[i] = p
		}
		m.Params = params
	}
	return m
}

func specsCloneClassInfo(info *phpextract.ClassInfo) *phpextract.ClassInfo {
	out := *info
	out.Extends = specsCloneStrPtr(info.Extends)
	if info.Implements != nil {
		out.Implements = append([]string{}, info.Implements...)
	}
	out.Constructor = specsCloneConstructor(info.Constructor)
	if info.PublicMethods != nil {
		out.PublicMethods = make([]phpextract.MethodSignature, len(info.PublicMethods))
		for i, m := range info.PublicMethods {
			out.PublicMethods[i] = specsCloneMethod(m)
		}
	}
	return &out
}
