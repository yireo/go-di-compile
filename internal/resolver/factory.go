package resolver

// TKT-014: Factory + Proxy detection.
//
// Factory: generated when a constructor param type ends with `Factory` and that
// class does not already exist on disk (not in classMap).
//
// This file handles factory detection; proxy detection is in proxy.go.

import (
	"sort"
	"strings"

	"github.com/yireo/go-di-compile/internal/dixml"
	"github.com/yireo/go-di-compile/internal/phpextract"
)

// DetectFactories detects factory classes to generate.
//
// Scans constructor params of all extracted classes for type hints ending with `Factory`.
// If the factory class does not already exist in classMap, emit a FactorySpec.
func DetectFactories(classMap map[string]*phpextract.ClassInfo, diConfig *dixml.DiConfig) []FactorySpec {
	return DetectFactoriesFromConfigs(classMap, diConfig, []*dixml.DiConfig{diConfig}, diConfig)
}

// DetectFactoriesFromConfigs detects factory classes using merged DI for
// preference resolution and raw per-file DI configs for XmlScanner-style
// candidate coverage.
func DetectFactoriesFromConfigs(
	classMap map[string]*phpextract.ClassInfo,
	mergedDiConfig *dixml.DiConfig,
	scannerDiConfigs []*dixml.DiConfig,
	globalDiConfig *dixml.DiConfig,
) []FactorySpec {
	specs := make([]FactorySpec, 0)
	seen := map[string]struct{}{}
	virtualTypeNames := map[string]struct{}{}
	for _, cfg := range scannerDiConfigs {
		for k := range cfg.VirtualTypes {
			virtualTypeNames[k] = struct{}{}
		}
	}
	globalVirtualTypeNames := map[string]struct{}{}
	for k := range globalDiConfig.VirtualTypes {
		globalVirtualTypeNames[k] = struct{}{}
	}

	// PHP class lookups are case-insensitive: a type hint with different
	// casing still resolves to the existing class, so no factory is generated.
	classKeysLc := make(map[string]struct{}, len(classMap))
	simpleNames := make(map[string]struct{}, len(classMap))
	for k, info := range classMap {
		classKeysLc[dixml.AsciiLower(k)] = struct{}{}
		simpleNames[info.Name] = struct{}{}
	}

	emit := func(candidate string, fromXML bool) {
		factoryFqcn, ok := firstNonNullTypeHintArm(candidate)
		if !ok {
			return
		}
		if !strings.HasSuffix(factoryFqcn, "Factory") {
			return
		}
		// Magento XmlScanner excludes virtual type names from XML object
		// candidates. For archive/runtime parity, we still allow area-only
		// virtualType names (e.g. etc/adminhtml/di.xml).
		if fromXML {
			_, inScanner := virtualTypeNames[factoryFqcn]
			_, inGlobal := globalVirtualTypeNames[factoryFqcn]
			if inScanner && inGlobal {
				return
			}
		}
		if _, exists := classMap[factoryFqcn]; exists {
			return
		}
		if _, exists := classKeysLc[dixml.AsciiLower(factoryFqcn)]; exists {
			return
		}

		target := mergedDiConfig.GetPreference(factoryFqcn)
		var targetFqcn string
		if target != factoryFqcn {
			targetFqcn = target
		} else {
			targetFqcn = factoryFqcn[:len(factoryFqcn)-7]
		}

		// If the factory FQCN has no namespace separator it is root-namespace —
		// almost certainly a use-import resolution bug in our lexer. Suppress it
		// only when a class with the same simple name already exists somewhere in
		// the class map (meaning the type hint resolved to the wrong namespace).
		if !strings.Contains(factoryFqcn, "\\") {
			if _, ok := simpleNames[factoryFqcn]; ok {
				return
			}
		}

		if _, dup := seen[factoryFqcn]; !dup {
			seen[factoryFqcn] = struct{}{}
			specs = append(specs, FactorySpec{
				TargetFqcn:  targetFqcn,
				FactoryFqcn: factoryFqcn,
			})
		}
	}

	// Path 1: constructor type hints.
	// Iteration order does not affect the result (specs are keyed and sorted by
	// factory FQCN and the target depends only on the FQCN), but iterate sorted
	// keys anyway for determinism.
	for _, key := range detectSortedClassKeys(classMap) {
		info := classMap[key]
		if info.Constructor == nil {
			continue
		}
		for _, param := range info.Constructor.Params {
			if param.TypeHint == nil {
				continue
			}
			emit(*param.TypeHint, false)
		}
	}

	// Path 2: XML argument/item object values.
	for _, cfg := range scannerDiConfigs {
		for _, name := range detectSortedTypeConfigKeys(cfg) {
			tc := cfg.TypeConfigs[name]
			if tc == nil {
				continue
			}
			var candidates []string
			collectFactoryCandidatesFromArgs(tc.Arguments, &candidates)
			for _, candidate := range candidates {
				emit(candidate, true)
			}
		}
	}

	sort.SliceStable(specs, func(i, j int) bool { return specs[i].FactoryFqcn < specs[j].FactoryFqcn })
	return specs
}

// firstNonNullTypeHintArm normalizes a constructor type hint (which may
// preserve nullable/union notation) to its first class-like arm.
func firstNonNullTypeHintArm(typeHint string) (string, bool) {
	for _, arm := range strings.Split(typeHint, "|") {
		arm = strings.TrimSpace(arm)
		arm = strings.TrimLeft(arm, "?")
		arm = strings.TrimLeft(arm, "\\")
		if arm != "" && arm != "null" && arm != "false" && arm != "true" {
			return arm, true
		}
	}
	return "", false
}

func collectFactoryCandidatesFromArgs(args []dixml.Argument, out *[]string) {
	for i := range args {
		arg := &args[i]
		switch arg.Kind {
		case dixml.ArgObject:
			*out = append(*out, arg.Value)
		case dixml.ArgArray:
			collectFactoryCandidatesFromArgs(arg.Items, out)
		}
	}
}

func detectSortedClassKeys(classMap map[string]*phpextract.ClassInfo) []string {
	keys := make([]string, 0, len(classMap))
	for k := range classMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func detectSortedTypeConfigKeys(cfg *dixml.DiConfig) []string {
	keys := make([]string, 0, len(cfg.TypeConfigs))
	for k := range cfg.TypeConfigs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
