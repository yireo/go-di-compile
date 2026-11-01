// TKT-011: Merge multiple DiConfig instances in Magento load order.
package dixml

import (
	"sort"
	"strings"
)

// MergeConfigs merges a list of partial DiConfig instances into one.
//
// Load order is assumed to be pre-sorted by caller (vendor/magento → vendor/* → app/etc → app/code).
// Later configs override earlier ones per Magento merge rules.
// The inputs are not modified.
func MergeConfigs(configs []*DiConfig) *DiConfig {
	result := NewDiConfig()
	for _, config := range configs {
		mergeIntoImpl(result, config)
	}
	return result
}

// MergeInto merges src into dst (dst is modified, src is not).
func MergeInto(dst *DiConfig, src *DiConfig) {
	mergeIntoImpl(dst, src)
}

func ensureMaps(c *DiConfig) {
	if c.Preferences == nil {
		c.Preferences = map[string]string{}
	}
	if c.Plugins == nil {
		c.Plugins = map[string][]Plugin{}
	}
	if c.VirtualTypes == nil {
		c.VirtualTypes = map[string]VirtualType{}
	}
	if c.TypeConfigs == nil {
		c.TypeConfigs = map[string]*TypeConfig{}
	}
	if c.PreferenceKeysLc == nil {
		c.PreferenceKeysLc = map[string]string{}
	}
	if c.TypeConfigKeysLc == nil {
		c.TypeConfigKeysLc = map[string]string{}
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// mergePreferences: last wins; incremental index update avoids full O(n) rebuild.
// Keys are visited in sorted order (Rust iterates FxHashMap order) so the
// first-seen canonical casing in the lowercase index is deterministic.
func mergePreferences(dst *DiConfig, src map[string]string) {
	for _, k := range sortedKeys(src) {
		dst.InsertPreference(k, src[k])
	}
}

// mergeVirtualTypes merges by name.
// If a later declaration omits `type`, keep the previously resolved base
// type and only let accompanying <arguments> overrides merge via TypeConfig.
func mergeVirtualTypes(dst *DiConfig, src map[string]VirtualType) {
	for k, v := range src {
		if existing, ok := dst.VirtualTypes[k]; ok {
			if strings.TrimSpace(v.TypeName) != "" {
				existing.TypeName = v.TypeName
				dst.VirtualTypes[k] = existing
			}
		} else {
			dst.VirtualTypes[k] = v
		}
	}
}

// mergePlugins merges by owner type, then by plugin name (last wins per name).
func mergePlugins(dst *DiConfig, src map[string][]Plugin) {
	for owner, srcPlugins := range src {
		dstPlugins, ok := dst.Plugins[owner]
		if !ok {
			dstPlugins = []Plugin{}
		}
		for _, srcPlugin := range srcPlugins {
			idx := -1
			for i := range dstPlugins {
				if dstPlugins[i].Name == srcPlugin.Name {
					idx = i
					break
				}
			}
			if idx >= 0 {
				existing := &dstPlugins[idx]
				if srcPlugin.TypeName == "" {
					// Disabled-only override (no type attribute): preserve original type_name.
					existing.Disabled = srcPlugin.Disabled
					if srcPlugin.SortOrder != 0 {
						existing.SortOrder = srcPlugin.SortOrder
					}
				} else {
					wasDisabled := existing.Disabled
					*existing = srcPlugin
					// PHP "sticky disabled": once disabled by an explicit override, the plugin
					// stays disabled even if a later module re-declares it as active.
					if wasDisabled {
						existing.Disabled = true
					}
				}
			} else if srcPlugin.TypeName != "" {
				// Only add a new plugin if it has a type; disabled-only entries with no prior
				// declaration are no-ops.
				dstPlugins = append(dstPlugins, srcPlugin)
			}
		}
		dst.Plugins[owner] = dstPlugins
	}
}

func mergeIntoImpl(dst *DiConfig, src *DiConfig) {
	if src == nil {
		return
	}
	ensureMaps(dst)

	mergePreferences(dst, src.Preferences)
	mergeVirtualTypes(dst, src.VirtualTypes)
	mergePlugins(dst, src.Plugins)

	// TypeConfigs: merge arguments by name, shared overrides; update index for new keys.
	// Sorted key order keeps the lowercase index deterministic.
	for _, typeName := range sortedKeys(src.TypeConfigs) {
		srcTc := src.TypeConfigs[typeName]
		dst.InsertTypeConfigKey(typeName)
		mergeTypeConfig(typeConfigEntry(dst, typeName), srcTc)
	}
}

// ApplyModuleConfigOnPrimary applies a merged module-level config on top of a
// primary (`app/etc/di.xml`) config.
//
// Preferences, virtual types, and plugins follow the same merge rules as MergeInto.
// For type configs, argument values are replaced **at the argument-name level** (shallow),
// replicating PHP's `Config::_mergeConfiguration` which uses `array_replace` at the
// arguments level — not a recursive item-level deep merge.
//
// This is the correct two-phase merge:
//
//	Phase 1: deep-merge all module di.xml files together (use MergeConfigs)
//	Phase 2: apply the merged module result onto `app/etc/di.xml` (use this fn)
//
// Rust takes `primary` by value; here primary is modified in place and returned.
func ApplyModuleConfigOnPrimary(primary, module *DiConfig) *DiConfig {
	if primary == nil {
		primary = NewDiConfig()
	}
	ensureMaps(primary)
	if module == nil {
		return primary
	}

	mergePreferences(primary, module.Preferences)
	mergeVirtualTypes(primary, module.VirtualTypes)
	mergePlugins(primary, module.Plugins)

	// TypeConfigs: SHALLOW replacement — module arg replaces primary arg by name.
	// PHP's array_replace($existing_args, $module_args) replaces the whole value
	// for matching argument names rather than merging array items recursively.
	for _, typeName := range sortedKeys(module.TypeConfigs) {
		srcTc := module.TypeConfigs[typeName]
		primary.InsertTypeConfigKey(typeName)
		applyTypeConfigShallow(typeConfigEntry(primary, typeName), srcTc)
	}

	return primary
}

func applyTypeConfigShallow(dst *TypeConfig, src *TypeConfig) {
	if src == nil {
		return
	}
	if src.Shared != nil {
		dst.Shared = BoolPtr(*src.Shared)
	}
	// Replace whole argument value by name (not item-level deep merge)
	for _, srcArg := range src.Arguments {
		name := srcArg.Name
		pos := -1
		for i := range dst.Arguments {
			if dst.Arguments[i].Name == name {
				pos = i
				break
			}
		}
		if pos >= 0 {
			dst.Arguments[pos] = srcArg.Clone() // REPLACE whole value
		} else {
			dst.Arguments = append(dst.Arguments, srcArg.Clone()) // NEW arg: append
		}
	}
}

func mergeTypeConfig(dst *TypeConfig, src *TypeConfig) {
	if src == nil {
		return
	}
	// shared: last wins
	if src.Shared != nil {
		dst.Shared = BoolPtr(*src.Shared)
	}
	// arguments: merge by name; Array arguments recursively merge items by key
	for _, srcArg := range src.Arguments {
		name := srcArg.Name
		idx := -1
		for i := range dst.Arguments {
			if dst.Arguments[i].Name == name {
				idx = i
				break
			}
		}
		if idx >= 0 {
			mergeArgument(&dst.Arguments[idx], srcArg)
		} else {
			dst.Arguments = append(dst.Arguments, srcArg.Clone())
		}
	}
}

// mergeArgument merges src into dst.
// For Array arguments both sides are merged recursively by item name.
// All other types: last-wins (src replaces dst).
func mergeArgument(dst *Argument, src Argument) {
	if dst.Kind == ArgArray && src.Kind == ArgArray {
		for _, srcItem := range src.Items {
			name := srcItem.Name
			idx := -1
			for i := range dst.Items {
				if dst.Items[i].Name == name {
					idx = i
					break
				}
			}
			if idx >= 0 {
				mergeArgument(&dst.Items[idx], srcItem)
			} else {
				dst.Items = append(dst.Items, srcItem.Clone())
			}
		}
		return
	}
	*dst = src.Clone()
}
