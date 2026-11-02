// TKT-032: plugin-list metadata generation.
//
// Generates Magento-style compiled plugin list metadata files:
// `primary|global|...|plugin-list.php`

package codegen

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/yireo/go-di-compile/internal/dixml"
	"github.com/yireo/go-di-compile/internal/phpextract"
)

const (
	listenerBefore uint8 = 1
	listenerAround uint8 = 2
	listenerAfter  uint8 = 4
)

// PluginConfig is one plugin entry as PluginListGenerator holds it: a PHP
// array with the keys sortOrder, disabled and instance. Keys records which
// keys are set, in PHP array order (array_replace_recursive appends new keys).
type PluginConfig struct {
	Name      string
	SortOrder int32
	Instance  string
	Disabled  bool
	Keys      []string
}

const (
	pluginKeySortOrder = "sortOrder"
	pluginKeyDisabled  = "disabled"
	pluginKeyInstance  = "instance"
)

func (p *PluginConfig) hasKey(k string) bool {
	for _, have := range p.Keys {
		if have == k {
			return true
		}
	}
	return false
}

// replaceFrom applies array_replace_recursive($p, $src) for one plugin.
func (p *PluginConfig) replaceFrom(src *PluginConfig) {
	keys := append([]string(nil), p.Keys...)
	for _, k := range src.Keys {
		switch k {
		case pluginKeySortOrder:
			p.SortOrder = src.SortOrder
		case pluginKeyDisabled:
			p.Disabled = src.Disabled
		case pluginKeyInstance:
			p.Instance = src.Instance
		}
		if !p.hasKey(k) {
			keys = append(keys, k)
		}
	}
	p.Keys = keys
}

type ProcessedMethod struct {
	order  []uint8
	Before []string
	// Around is nil when no around plugin is set (Rust Option<String>).
	Around *string
	After  []string
}

func (m *ProcessedMethod) markOrder(listener uint8) {
	for _, l := range m.order {
		if l == listener {
			return
		}
	}
	m.order = append(m.order, listener)
}

func (m *ProcessedMethod) pushBefore(code string) {
	m.markOrder(listenerBefore)
	m.Before = append(m.Before, code)
}

func (m *ProcessedMethod) setAround(code string) {
	m.markOrder(listenerAround)
	m.Around = &code
}

func (m *ProcessedMethod) pushAfter(code string) {
	m.markOrder(listenerAfter)
	m.After = append(m.After, code)
}

// Order returns the listener emission order (1 = before, 2 = around, 4 = after).
func (m *ProcessedMethod) Order() []uint8 {
	return m.order
}

// PluginListMetadata holds the three plugin-list sections. The Rust BTreeMaps
// are plain Go maps; serialization iterates sorted keys.
//
// Inherited values: nil pointer == Rust `None`; non-nil (possibly empty) == `Some(vec)`.
type PluginListMetadata struct {
	PluginData map[string][]PluginConfig
	Inherited  map[string]*[]PluginConfig
	Processed  map[string]*ProcessedMethod
}

// CompilePluginList builds the in-memory plugin list structures:
// section 0 => pluginData, section 1 => inherited, section 2 => processed.
//
// includeVirtualTypes: when false, skips the virtual-type inherit pass
// (correct for non-global scopes where virtual types are not applicable).
func CompilePluginList(
	diConfig *dixml.DiConfig,
	classMap map[string]*phpextract.ClassInfo,
	classDefinitions []string,
	includeVirtualTypes bool,
) *PluginListMetadata {
	pluginData := collectPluginData(diConfig)
	inherited := map[string]*[]PluginConfig{}
	processed := map[string]*ProcessedMethod{}
	pluginMethodsCache := map[string]map[string]uint8{}

	// 1) Virtual types from merged scope config (global scope only).
	if includeVirtualTypes {
		virtualTypes := make([]string, 0, len(diConfig.VirtualTypes))
		for k := range diConfig.VirtualTypes {
			virtualTypes = append(virtualTypes, k)
		}
		sort.Strings(virtualTypes)
		for _, vt := range virtualTypes {
			inheritPlugins(vt, pluginData, diConfig, classMap, inherited, processed, pluginMethodsCache)
		}
	}

	// 2) Explicit plugin owners.
	for _, owner := range plSortedKeys(pluginData) {
		inheritPlugins(owner, pluginData, diConfig, classMap, inherited, processed, pluginMethodsCache)
	}

	// 3) Class definitions passed from interception phase.
	classNames := make([]string, 0, len(classDefinitions))
	for _, c := range classDefinitions {
		classNames = append(classNames, normalize(c))
	}
	sort.Strings(classNames)
	classNames = plDedupSorted(classNames)
	for _, className := range classNames {
		// TKT-049: PHP excludes pure interfaces from Section 1 unless they are directly
		// in Section 0 (i.e., have plugins registered on them). Skip them here.
		isPureInterface := false
		if c, ok := classMap[strings.TrimLeft(className, "\\")]; ok {
			isPureInterface = c.Kind == phpextract.KindInterface
		}
		if _, has := pluginData[className]; isPureInterface && !has {
			continue
		}
		inheritPlugins(className, pluginData, diConfig, classMap, inherited, processed, pluginMethodsCache)
	}

	return &PluginListMetadata{
		PluginData: pluginData,
		Inherited:  inherited,
		Processed:  processed,
	}
}

// GeneratePluginListPhp generates final PHP metadata source for one plugin-list file.
func GeneratePluginListPhp(
	diConfig *dixml.DiConfig,
	classMap map[string]*phpextract.ClassInfo,
	classDefinitions []string,
) string {
	metadata := CompilePluginList(diConfig, classMap, classDefinitions, true)
	return SerializePluginListPhp(metadata)
}

// SerializePluginListPhp serializes plugin-list metadata into Magento-style PHP output.
func SerializePluginListPhp(metadata *PluginListMetadata) string {
	var out strings.Builder
	out.WriteString("<?php return array (\n")

	// Section 0: pluginData
	out.WriteString("  0 => \n  array (\n")
	for _, typeName := range plSortedKeys(metadata.PluginData) {
		fmt.Fprintf(&out, "    '%s' => \n    array (\n", EscapePhp(typeName))
		serializePluginMap(&out, metadata.PluginData[typeName], 6)
		out.WriteString("    ),\n")
	}
	out.WriteString("  ),\n")

	// Section 1: inherited
	out.WriteString("  1 => \n  array (\n")
	for _, typeName := range plSortedKeys(metadata.Inherited) {
		plugins := metadata.Inherited[typeName]
		if plugins == nil {
			fmt.Fprintf(&out, "    '%s' => NULL,\n", EscapePhp(typeName))
		} else {
			fmt.Fprintf(&out, "    '%s' => \n    array (\n", EscapePhp(typeName))
			serializePluginMap(&out, *plugins, 6)
			out.WriteString("    ),\n")
		}
	}
	out.WriteString("  ),\n")

	// Section 2: processed
	out.WriteString("  2 => \n  array (\n")
	for _, processedKey := range plSortedKeys(metadata.Processed) {
		entry := metadata.Processed[processedKey]
		fmt.Fprintf(&out, "    '%s' => \n    array (\n", EscapePhp(processedKey))
		for _, listener := range entry.Order() {
			switch listener {
			case listenerBefore:
				out.WriteString("      1 => \n      array (\n")
				for idx, pluginCode := range entry.Before {
					fmt.Fprintf(&out, "        %d => '%s',\n", idx, EscapePhp(pluginCode))
				}
				out.WriteString("      ),\n")
			case listenerAround:
				if entry.Around != nil {
					fmt.Fprintf(&out, "      2 => '%s',\n", EscapePhp(*entry.Around))
				}
			case listenerAfter:
				out.WriteString("      4 => \n      array (\n")
				for idx, pluginCode := range entry.After {
					fmt.Fprintf(&out, "        %d => '%s',\n", idx, EscapePhp(pluginCode))
				}
				out.WriteString("      ),\n")
			}
		}
		out.WriteString("    ),\n")
	}
	out.WriteString("  ),\n")

	out.WriteString(");\n")
	return out.String()
}

func collectPluginData(diConfig *dixml.DiConfig) map[string][]PluginConfig {
	out := map[string][]PluginConfig{}
	owners := make([]string, 0, len(diConfig.Plugins))
	for k := range diConfig.Plugins {
		owners = append(owners, k)
	}
	sort.Strings(owners)
	for _, owner := range owners {
		ownerName := normalize(owner)
		sourcePlugins, ok := diConfig.Plugins[owner]
		if !ok {
			continue
		}
		if len(sourcePlugins) == 0 {
			continue
		}
		list := make([]PluginConfig, 0, len(sourcePlugins))
		for i := range sourcePlugins {
			list = append(list, fromDiPlugin(&sourcePlugins[i]))
		}
		out[ownerName] = list
	}
	return out
}

func clonePluginConfigs(src []PluginConfig) []PluginConfig {
	if src == nil {
		return nil
	}
	out := append([]PluginConfig(nil), src...)
	for i := range out {
		out[i].Keys = append([]string(nil), out[i].Keys...)
	}
	return out
}

// inheritPlugins returns (plugins, true) for Rust `Some(plugins)` and (nil, false) for `None`.
// Returned slices are always fresh copies.
func inheritPlugins(
	typeName string,
	pluginData map[string][]PluginConfig,
	diConfig *dixml.DiConfig,
	classMap map[string]*phpextract.ClassInfo,
	inherited map[string]*[]PluginConfig,
	processed map[string]*ProcessedMethod,
	pluginMethodsCache map[string]map[string]uint8,
) ([]PluginConfig, bool) {
	typeName = normalize(typeName)
	if existing, ok := inherited[typeName]; ok {
		if existing == nil {
			return nil, false
		}
		return clonePluginConfigs(*existing), true
	}

	realType := normalize(diConfig.GetInstanceType(typeName))
	var plugins []PluginConfig
	if realType != typeName {
		plugins, _ = inheritPlugins(realType, pluginData, diConfig, classMap, inherited, processed, pluginMethodsCache)
	} else {
		var inheritedFromRelations []PluginConfig
		for _, relation := range getParents(typeName, classMap) {
			if relation == "" {
				continue
			}
			if relationPlugins, ok := inheritPlugins(relation, pluginData, diConfig, classMap, inherited, processed, pluginMethodsCache); ok {
				if len(relationPlugins) > 0 {
					mergePluginLists(&inheritedFromRelations, relationPlugins)
				}
			}
		}
		plugins = inheritedFromRelations
	}

	if ownPlugins, ok := pluginData[typeName]; ok {
		if len(plugins) == 0 {
			plugins = clonePluginConfigs(ownPlugins)
		} else {
			mergePluginLists(&plugins, ownPlugins)
		}
	}

	inherited[typeName] = nil

	if len(plugins) > 0 {
		sortedPlugins := make([]PluginConfig, 0, len(plugins))
		for _, p := range plugins {
			if p.Instance != "" {
				sortedPlugins = append(sortedPlugins, p)
			}
		}
		// PluginListGenerator uses uasort on sortOrder only; PHP 8 sorting is
		// stable, so equal sortOrders keep their merge (insertion) order.
		sort.SliceStable(sortedPlugins, func(i, j int) bool {
			return sortedPlugins[i].SortOrder < sortedPlugins[j].SortOrder
		})
		for i := range sortedPlugins {
			sortedPlugins[i].Instance = normalize(sortedPlugins[i].Instance)
		}

		stored := clonePluginConfigs(sortedPlugins)
		inherited[typeName] = &stored

		lastPerMethod := map[string]string{}
		for i := range sortedPlugins {
			plugin := &sortedPlugins[i]
			if plugin.Disabled {
				continue
			}
			pluginType := normalize(diConfig.GetInstanceType(plugin.Instance))
			methodTypes := pluginMethodTypes(pluginType, classMap, pluginMethodsCache)
			if len(methodTypes) == 0 {
				continue
			}

			for _, pluginMethod := range plSortedKeys(methodTypes) {
				listenerFlags := methodTypes[pluginMethod]
				current, ok := lastPerMethod[pluginMethod]
				if !ok {
					current = "__self"
				}
				currentKey := fmt.Sprintf("%s_%s_%s", typeName, pluginMethod, current)
				entry, ok := processed[currentKey]
				if !ok {
					entry = &ProcessedMethod{}
					processed[currentKey] = entry
				}

				if listenerFlags&listenerAround != 0 {
					entry.setAround(plugin.Name)
					lastPerMethod[pluginMethod] = plugin.Name
				}
				if listenerFlags&listenerBefore != 0 {
					entry.pushBefore(plugin.Name)
				}
				if listenerFlags&listenerAfter != 0 {
					entry.pushAfter(plugin.Name)
				}
			}
		}
	}

	// PluginListGenerator::inheritPlugins returns its local $plugins, from
	// which disabled plugins were unset while building the processed map; only
	// later (cached) calls return the stored list that still contains them.
	if v := inherited[typeName]; v != nil {
		fresh := make([]PluginConfig, 0, len(*v))
		for _, p := range clonePluginConfigs(*v) {
			if !p.Disabled {
				fresh = append(fresh, p)
			}
		}
		return fresh, true
	}
	return nil, false
}

// getParents mirrors Relations\Runtime::getParents + ClassReader::getParents:
// interfaces and traits have no parents (class_exists() is false for them);
// a class yields its parent class followed by the interfaces it implements
// that the parent does not, in class_implements() order. A class without a
// parent yields a leading "" (PHP null) before its interfaces.
func getParents(typeName string, classMap map[string]*phpextract.ClassInfo) []string {
	info, ok := classMap[typeName]
	if !ok || info.Kind == phpextract.KindInterface || info.Kind == phpextract.KindTrait {
		return nil
	}
	all := classImplements(typeName, classMap, map[string]struct{}{})
	if info.Extends != nil && normalize(*info.Extends) != "" {
		parent := normalize(*info.Extends)
		parentAll := classImplements(parent, classMap, map[string]struct{}{})
		inParent := make(map[string]struct{}, len(parentAll))
		for _, i := range parentAll {
			inParent[i] = struct{}{}
		}
		relations := []string{parent}
		for _, i := range all {
			if _, ok := inParent[i]; !ok {
				relations = append(relations, i)
			}
		}
		return relations
	}
	if len(all) == 0 {
		return nil
	}
	return append([]string{""}, all...)
}

// classImplements approximates PHP's class_implements() order: the parent's
// interface table, then the declared interfaces, then each declared
// interface's own table, without duplicates. Types missing from classMap
// contribute only themselves.
func classImplements(typeName string, classMap map[string]*phpextract.ClassInfo, visiting map[string]struct{}) []string {
	info, ok := classMap[typeName]
	if !ok {
		return nil
	}
	if _, loop := visiting[typeName]; loop {
		return nil
	}
	visiting[typeName] = struct{}{}
	defer delete(visiting, typeName)

	var out []string
	seen := map[string]struct{}{}
	add := func(name string) {
		if name == "" {
			return
		}
		if _, dup := seen[name]; !dup {
			seen[name] = struct{}{}
			out = append(out, name)
		}
	}
	var declared []string
	if info.Kind == phpextract.KindInterface {
		if info.Extends != nil {
			declared = append(declared, normalize(*info.Extends))
		}
	} else if info.Extends != nil {
		for _, i := range classImplements(normalize(*info.Extends), classMap, visiting) {
			add(i)
		}
	}
	for _, i := range info.Implements {
		declared = append(declared, normalize(i))
	}
	for _, i := range declared {
		add(i)
	}
	for _, i := range declared {
		for _, j := range classImplements(i, classMap, visiting) {
			add(j)
		}
	}
	return out
}

// mergePluginLists is array_replace_recursive($dst, $src) on plugin maps.
func mergePluginLists(dst *[]PluginConfig, src []PluginConfig) {
	for _, srcPlugin := range src {
		found := false
		for i := range *dst {
			if (*dst)[i].Name == srcPlugin.Name {
				(*dst)[i].replaceFrom(&srcPlugin)
				found = true
				break
			}
		}
		if !found {
			cp := srcPlugin
			cp.Keys = append([]string(nil), srcPlugin.Keys...)
			*dst = append(*dst, cp)
		}
	}
}

// fromDiPlugin mirrors ObjectManager\Config\Mapper\Dom: sortOrder is always
// set, disabled and instance only when the merged node has the attribute.
// The instance is kept verbatim; inheritPlugins trims it.
func fromDiPlugin(plugin *dixml.Plugin) PluginConfig {
	pc := PluginConfig{
		Name:      plugin.Name,
		SortOrder: plugin.SortOrder,
		Disabled:  plugin.Disabled,
		Keys:      []string{pluginKeySortOrder},
	}
	if plugin.HasDisabled || plugin.Disabled {
		pc.Keys = append(pc.Keys, pluginKeyDisabled)
	}
	if plugin.TypeName != "" {
		pc.Instance = plugin.RawTypeName
		if pc.Instance == "" {
			pc.Instance = plugin.TypeName
		}
		pc.Keys = append(pc.Keys, pluginKeyInstance)
	}
	return pc
}

func pluginMethodTypes(
	pluginType string,
	classMap map[string]*phpextract.ClassInfo,
	cache map[string]map[string]uint8,
) map[string]uint8 {
	if cached, ok := cache[pluginType]; ok {
		return cached
	}

	methods := collectPublicMethodsWithInheritance(pluginType, classMap)
	result := map[string]uint8{}
	for _, method := range methods {
		if intercepted, listener, ok := parsePluginListener(method); ok {
			result[intercepted] |= listener
		}
	}

	// The cached map is never mutated by callers, so sharing it is safe.
	cache[pluginType] = result
	return result
}

func collectPublicMethodsWithInheritance(fqcn string, classMap map[string]*phpextract.ClassInfo) []string {
	var methods []string
	seenMethods := map[string]struct{}{}
	visitedTypes := map[string]struct{}{}
	current := normalize(fqcn)
	hasCurrent := true

	for hasCurrent {
		typeName := current
		if _, seen := visitedTypes[typeName]; seen {
			break
		}
		visitedTypes[typeName] = struct{}{}
		info, ok := classMap[typeName]
		if !ok {
			break
		}
		for _, method := range info.PublicMethods {
			if _, seen := seenMethods[method.Name]; !seen {
				seenMethods[method.Name] = struct{}{}
				methods = append(methods, method.Name)
			}
		}
		if info.Extends != nil {
			current = normalize(*info.Extends)
		} else {
			hasCurrent = false
		}
	}

	return methods
}

func parsePluginListener(methodName string) (string, uint8, bool) {
	if rest, ok := strings.CutPrefix(methodName, "before"); ok {
		return lcfirst(rest), listenerBefore, true
	}
	if rest, ok := strings.CutPrefix(methodName, "around"); ok {
		return lcfirst(rest), listenerAround, true
	}
	if rest, ok := strings.CutPrefix(methodName, "after"); ok {
		return lcfirst(rest), listenerAfter, true
	}
	return "", 0, false
}

func lcfirst(input string) string {
	if input == "" {
		return ""
	}
	first, size := utf8.DecodeRuneInString(input)
	return strings.ToLower(string(first)) + input[size:]
}

func serializePluginMap(out *strings.Builder, plugins []PluginConfig, indent int) {
	pad := strings.Repeat(" ", indent)
	for i := range plugins {
		plugin := &plugins[i]
		fmt.Fprintf(out, "%s'%s' => \n%sarray (\n", pad, EscapePhp(plugin.Name), pad)
		for _, k := range plugin.Keys {
			switch k {
			case pluginKeySortOrder:
				fmt.Fprintf(out, "%s  'sortOrder' => %d,\n", pad, plugin.SortOrder)
			case pluginKeyDisabled:
				fmt.Fprintf(out, "%s  'disabled' => %t,\n", pad, plugin.Disabled)
			case pluginKeyInstance:
				fmt.Fprintf(out, "%s  'instance' => '%s',\n", pad, EscapePhp(plugin.Instance))
			}
		}
		fmt.Fprintf(out, "%s),\n", pad)
	}
}

func normalize(s string) string {
	return strings.TrimLeft(strings.TrimSpace(s), "\\")
}

func plSortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func plDedupSorted(s []string) []string {
	if len(s) == 0 {
		return s
	}
	out := s[:1]
	for _, v := range s[1:] {
		if v != out[len(out)-1] {
			out = append(out, v)
		}
	}
	return out
}
