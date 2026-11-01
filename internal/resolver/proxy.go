package resolver

// TKT-014: Proxy detection.
//
// Proxy triggers mirror Magento XmlScanner paths:
//  1. di.xml `<preference type="...\Proxy" />`
//  2. di.xml `<argument|item xsi:type="object">...\Proxy</...>`
//  3. di.xml `<virtualType type="...\Proxy" />`
//
// A proxy is generated only when:
//   - proxy class does not already exist
//   - target class/interface (proxy minus `\Proxy`) exists

import (
	"sort"
	"strings"

	"github.com/yireo/go-di-compile/internal/dixml"
	"github.com/yireo/go-di-compile/internal/phpextract"
)

// DetectProxies detects proxy classes to generate.
func DetectProxies(classMap map[string]*phpextract.ClassInfo, diConfig *dixml.DiConfig) []ProxySpec {
	return DetectProxiesFromConfigs(classMap, []*dixml.DiConfig{diConfig})
}

// DetectProxiesFromConfigs detects proxy classes using raw per-file DI configs
// for XmlScanner-style candidate coverage (preserves candidates that are
// overridden during merge).
func DetectProxiesFromConfigs(classMap map[string]*phpextract.ClassInfo, scannerDiConfigs []*dixml.DiConfig) []ProxySpec {
	return DetectProxiesFromConfigsWithExisting(classMap, scannerDiConfigs, map[string]struct{}{})
}

// DetectProxiesFromConfigsWithExisting detects proxies with an explicit set of
// additional loadable class/interface names that are not present in classMap
// (e.g. Composer-only libraries). A nil extraExistingTypes is treated as empty.
func DetectProxiesFromConfigsWithExisting(
	classMap map[string]*phpextract.ClassInfo,
	scannerDiConfigs []*dixml.DiConfig,
	extraExistingTypes map[string]struct{},
) []ProxySpec {
	specs := make([]ProxySpec, 0)
	seen := map[string]struct{}{}
	virtualTypeNames := map[string]struct{}{}
	for _, cfg := range scannerDiConfigs {
		for k := range cfg.VirtualTypes {
			virtualTypeNames[k] = struct{}{}
		}
	}

	emit := func(proxyFqcn string) {
		if !strings.HasSuffix(proxyFqcn, "\\Proxy") {
			return
		}
		// Baseline parity: skip proxy FQCNs that are virtual type names.
		if _, ok := virtualTypeNames[proxyFqcn]; ok {
			return
		}
		if _, ok := classMap[proxyFqcn]; ok {
			return
		}
		targetFqcn := proxyFqcn[:len(proxyFqcn)-6]
		if !classOrInterfaceExists(classMap, extraExistingTypes, targetFqcn) {
			return
		}
		if _, dup := seen[proxyFqcn]; !dup {
			seen[proxyFqcn] = struct{}{}
			specs = append(specs, ProxySpec{
				TargetFqcn: targetFqcn,
				ProxyFqcn:  proxyFqcn,
			})
		}
	}

	// Iteration order does not affect the result (target depends only on the
	// proxy FQCN and the output is sorted), but iterate sorted keys anyway.

	// Path 1: preference @type
	for _, cfg := range scannerDiConfigs {
		keys := make([]string, 0, len(cfg.Preferences))
		for k := range cfg.Preferences {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			emit(cfg.Preferences[k])
		}
	}

	// Path 2: di.xml argument/item object values
	for _, cfg := range scannerDiConfigs {
		for _, name := range detectSortedTypeConfigKeys(cfg) {
			tc := cfg.TypeConfigs[name]
			if tc == nil {
				continue
			}
			var candidates []string
			collectProxyCandidatesFromArgs(tc.Arguments, &candidates)
			for _, candidate := range candidates {
				emit(candidate)
			}
		}
	}

	// Path 3: virtualType @type
	for _, cfg := range scannerDiConfigs {
		keys := make([]string, 0, len(cfg.VirtualTypes))
		for k := range cfg.VirtualTypes {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			emit(cfg.VirtualTypes[k].TypeName)
		}
	}

	sort.SliceStable(specs, func(i, j int) bool { return specs[i].ProxyFqcn < specs[j].ProxyFqcn })
	return specs
}

func collectProxyCandidatesFromArgs(args []dixml.Argument, out *[]string) {
	for i := range args {
		arg := &args[i]
		switch arg.Kind {
		case dixml.ArgObject:
			*out = append(*out, arg.Value)
		case dixml.ArgArray:
			collectProxyCandidatesFromArgs(arg.Items, out)
		}
	}
}

func classOrInterfaceExists(
	classMap map[string]*phpextract.ClassInfo,
	extraExistingTypes map[string]struct{},
	fqcn string,
) bool {
	if _, ok := extraExistingTypes[fqcn]; ok {
		return true
	}
	info, ok := classMap[fqcn]
	if !ok || info == nil {
		return false
	}
	switch info.Kind {
	case phpextract.KindClass, phpextract.KindAbstractClass, phpextract.KindInterface:
		return true
	}
	return false
}
