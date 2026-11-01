package compiler

import (
	"encoding/binary"
	"hash"
	"hash/fnv"
	"sort"

	"github.com/yireo/go-di-compile/internal/codegen"
	"github.com/yireo/go-di-compile/internal/dixml"
	"github.com/yireo/go-di-compile/internal/phpextract"
	"github.com/yireo/go-di-compile/internal/resolver"
)

// Little-endian helpers mirroring std::hash::Hasher write_* methods.

func fpWrite(h hash.Hash64, b []byte) { _, _ = h.Write(b) }

func fpWriteStr(h hash.Hash64, s string) { _, _ = h.Write([]byte(s)) }

func fpWriteU8(h hash.Hash64, v uint8) { _, _ = h.Write([]byte{v}) }

func fpWriteBool(h hash.Hash64, v bool) {
	if v {
		fpWriteU8(h, 1)
	} else {
		fpWriteU8(h, 0)
	}
}

func fpWriteI32(h hash.Hash64, v int32) {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], uint32(v))
	fpWrite(h, b[:])
}

func fpWriteU64(h hash.Hash64, v uint64) {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], v)
	fpWrite(h, b[:])
}

func fpWriteUsize(h hash.Hash64, v int) { fpWriteU64(h, uint64(v)) }

// fpWriteOptStr writes 1 + bytes + 0 for Some, 0 for None.
func fpWriteOptStr(h hash.Hash64, s *string) {
	if s != nil {
		fpWriteU8(h, 1)
		fpWriteStr(h, *s)
		fpWriteU8(h, 0)
	} else {
		fpWriteU8(h, 0)
	}
}

func fpOptBoolByte(b *bool) uint8 {
	if b == nil {
		return 0
	}
	if *b {
		return 2
	}
	return 1
}

func hashDiArgument(h hash.Hash64, arg *dixml.Argument) {
	switch arg.Kind {
	case dixml.ArgObject:
		fpWriteU8(h, 0)
		fpWriteStr(h, arg.Name)
		fpWriteU8(h, 0)
		fpWriteStr(h, arg.Value)
		fpWriteU8(h, 0)
		fpWriteU8(h, fpOptBoolByte(arg.Shared))
		fpWriteI32(h, arg.SortOrder)
	case dixml.ArgString:
		fpWriteU8(h, 1)
		fpWriteStr(h, arg.Name)
		fpWriteU8(h, 0)
		fpWriteStr(h, arg.Value)
		fpWriteU8(h, 0)
		fpWriteI32(h, arg.SortOrder)
	case dixml.ArgBoolean:
		fpWriteU8(h, 2)
		fpWriteStr(h, arg.Name)
		fpWriteU8(h, 0)
		fpWriteBool(h, arg.BoolValue)
		fpWriteI32(h, arg.SortOrder)
	case dixml.ArgNumber:
		fpWriteU8(h, 3)
		fpWriteStr(h, arg.Name)
		fpWriteU8(h, 0)
		fpWriteStr(h, arg.Value)
		fpWriteU8(h, 0)
		fpWriteI32(h, arg.SortOrder)
	case dixml.ArgNull:
		fpWriteU8(h, 4)
		fpWriteStr(h, arg.Name)
		fpWriteU8(h, 0)
		fpWriteI32(h, arg.SortOrder)
	case dixml.ArgArray:
		fpWriteU8(h, 5)
		fpWriteStr(h, arg.Name)
		fpWriteU8(h, 0)
		fpWriteUsize(h, len(arg.Items))
		for i := range arg.Items {
			hashDiArgument(h, &arg.Items[i])
		}
		fpWriteI32(h, arg.SortOrder)
	case dixml.ArgInit:
		fpWriteU8(h, 6)
		fpWriteStr(h, arg.Name)
		fpWriteU8(h, 0)
		fpWriteStr(h, arg.Value)
		fpWriteU8(h, 0)
		fpWriteI32(h, arg.SortOrder)
	case dixml.ArgConst:
		fpWriteU8(h, 7)
		fpWriteStr(h, arg.Name)
		fpWriteU8(h, 0)
		fpWriteStr(h, arg.Value)
		fpWriteU8(h, 0)
		fpWriteI32(h, arg.SortOrder)
	}
}

func hashMethodSignature(h hash.Hash64, method *phpextract.MethodSignature) {
	fpWriteStr(h, method.Name)
	fpWriteU8(h, 0)
	fpWriteBool(h, method.IsStatic)
	fpWriteBool(h, method.ReturnsReference)
	fpWriteOptStr(h, method.ReturnType)

	fpWriteUsize(h, len(method.Params))
	for i := range method.Params {
		param := &method.Params[i]
		fpWriteStr(h, param.Name)
		fpWriteU8(h, 0)
		fpWriteOptStr(h, param.TypeHint)
		fpWriteBool(h, param.HasDefault)
		fpWriteOptStr(h, param.DefaultValue)
		fpWriteBool(h, param.IsVariadic)
		fpWriteBool(h, param.IsByRef)
	}
}

func fpSortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// computePhase7Fp fingerprints all Phase 7 inputs. The hasher is FNV-1a 64
// (Rust used FxHasher); fingerprints only need to be stable across runs of
// the Go binary.
func computePhase7Fp(
	classMap map[string]*phpextract.ClassInfo,
	fullDiConfig *dixml.DiConfig,
	interceptors []resolver.InterceptorSpec,
	factories []resolver.FactorySpec,
	proxies []resolver.ProxySpec,
	searchResults []SearchResultsSpec,
	proxyDeferred []ProxyDeferredSpec,
	extensionSpecs []codegen.ExtensionSpec,
	resolvedConstValues map[string]ResolvedConstValue,
	modulePaths []string,
) [8]byte {
	h := fnv.New64a()
	fpWriteU64(h, 4) // version — bump to force cache invalidation on codegen changes

	// --- class_map: FQCN + full ClassInfo content ---
	classKeys := fpSortedKeys(classMap)
	fpWriteUsize(h, len(classKeys))
	for _, fqcn := range classKeys {
		fpWriteStr(h, fqcn)
		fpWriteU8(h, 0)
		info := classMap[fqcn]
		switch info.Kind {
		case phpextract.KindClass:
			fpWriteU8(h, 0)
		case phpextract.KindAbstractClass:
			fpWriteU8(h, 1)
		case phpextract.KindInterface:
			fpWriteU8(h, 2)
		case phpextract.KindTrait:
			fpWriteU8(h, 3)
		case phpextract.KindEnum:
			fpWriteU8(h, 4)
		}
		fpWriteBool(h, info.IsAbstract)
		fpWriteBool(h, info.IsFinal)
		fpWriteOptStr(h, info.Extends)
		fpWriteUsize(h, len(info.Implements))
		for _, iface := range info.Implements {
			fpWriteStr(h, iface)
			fpWriteU8(h, 0)
		}
		if ctor := info.Constructor; ctor != nil {
			fpWriteU8(h, 1)
			fpWriteUsize(h, len(ctor.Params))
			for i := range ctor.Params {
				p := &ctor.Params[i]
				fpWriteStr(h, p.Name)
				fpWriteU8(h, 0)
				fpWriteOptStr(h, p.TypeHint)
				fpWriteBool(h, p.IsOptional)
				fpWriteBool(h, p.IsPrimitive)
				fpWriteBool(h, p.IsVariadic)
				fpWriteOptStr(h, p.DefaultValue)
			}
		} else {
			fpWriteU8(h, 0)
		}

		// Plugin-list metadata is derived from plugin class public methods
		// (`before*`, `around*`, `after*`). Include the full method surface so
		// warm fingerprint hits cannot skip after a plugin method change.
		methods := make([]*phpextract.MethodSignature, 0, len(info.PublicMethods))
		for i := range info.PublicMethods {
			methods = append(methods, &info.PublicMethods[i])
		}
		sort.SliceStable(methods, func(a, b int) bool { return methods[a].Name < methods[b].Name })
		fpWriteUsize(h, len(methods))
		for _, m := range methods {
			hashMethodSignature(h, m)
		}
	}

	// --- preferences: key + value ---
	prefKeys := fpSortedKeys(fullDiConfig.Preferences)
	fpWriteUsize(h, len(prefKeys))
	for _, k := range prefKeys {
		fpWriteStr(h, k)
		fpWriteU8(h, 1)
		fpWriteStr(h, fullDiConfig.Preferences[k])
		fpWriteU8(h, 0)
	}

	// --- virtual_types: key + type_name ---
	vtKeys := fpSortedKeys(fullDiConfig.VirtualTypes)
	fpWriteUsize(h, len(vtKeys))
	for _, k := range vtKeys {
		fpWriteStr(h, k)
		fpWriteU8(h, 1)
		fpWriteStr(h, fullDiConfig.VirtualTypes[k].TypeName)
		fpWriteU8(h, 0)
	}

	// --- type_configs: key + shared flag + full argument tree ---
	tcKeys := fpSortedKeys(fullDiConfig.TypeConfigs)
	fpWriteUsize(h, len(tcKeys))
	for _, k := range tcKeys {
		fpWriteStr(h, k)
		fpWriteU8(h, 0)
		tc := fullDiConfig.TypeConfigs[k]
		if tc == nil {
			tc = &dixml.TypeConfig{}
		}
		fpWriteU8(h, fpOptBoolByte(tc.Shared))
		fpWriteUsize(h, len(tc.Arguments))
		for i := range tc.Arguments {
			hashDiArgument(h, &tc.Arguments[i])
		}
	}

	// --- plugins: owner key + per-plugin name/type/sort/disabled ---
	pluginKeys := fpSortedKeys(fullDiConfig.Plugins)
	fpWriteUsize(h, len(pluginKeys))
	for _, k := range pluginKeys {
		fpWriteStr(h, k)
		fpWriteU8(h, 0)
		ps := fullDiConfig.Plugins[k]
		sortedPs := make([]*dixml.Plugin, 0, len(ps))
		for i := range ps {
			sortedPs = append(sortedPs, &ps[i])
		}
		sort.SliceStable(sortedPs, func(a, b int) bool { return sortedPs[a].Name < sortedPs[b].Name })
		fpWriteUsize(h, len(sortedPs))
		for _, p := range sortedPs {
			fpWriteStr(h, p.Name)
			fpWriteU8(h, 0)
			fpWriteStr(h, p.TypeName)
			fpWriteU8(h, 0)
			fpWriteI32(h, p.SortOrder)
			fpWriteBool(h, p.Disabled)
		}
	}

	// --- interceptors: fqcn + plugin refs + public method names ---
	intIdx := fpIndexes(len(interceptors), func(i int) string { return interceptors[i].Fqcn })
	fpWriteUsize(h, len(intIdx))
	for _, i := range intIdx {
		spec := &interceptors[i]
		fpWriteStr(h, spec.Fqcn)
		fpWriteU8(h, 0)
		ps := make([]*resolver.PluginRef, 0, len(spec.Plugins))
		for j := range spec.Plugins {
			ps = append(ps, &spec.Plugins[j])
		}
		sort.SliceStable(ps, func(a, b int) bool { return ps[a].Name < ps[b].Name })
		fpWriteUsize(h, len(ps))
		for _, p := range ps {
			fpWriteStr(h, p.Name)
			fpWriteU8(h, 0)
			fpWriteStr(h, p.TypeName)
			fpWriteU8(h, 0)
			fpWriteI32(h, p.SortOrder)
		}
		fpWriteUsize(h, len(spec.PublicMethods))
		for j := range spec.PublicMethods {
			m := &spec.PublicMethods[j]
			fpWriteStr(h, m.Name)
			fpWriteU8(h, 0)
			fpWriteBool(h, m.IsStatic)
		}
	}

	// --- factories: target + factory fqcns ---
	fIdx := fpIndexes(len(factories), func(i int) string { return factories[i].FactoryFqcn })
	fpWriteUsize(h, len(fIdx))
	for _, i := range fIdx {
		fpWriteStr(h, factories[i].TargetFqcn)
		fpWriteU8(h, 0)
		fpWriteStr(h, factories[i].FactoryFqcn)
		fpWriteU8(h, 0)
	}

	// --- proxies: target + proxy fqcns ---
	pIdx := fpIndexes(len(proxies), func(i int) string { return proxies[i].ProxyFqcn })
	fpWriteUsize(h, len(pIdx))
	for _, i := range pIdx {
		fpWriteStr(h, proxies[i].TargetFqcn)
		fpWriteU8(h, 0)
		fpWriteStr(h, proxies[i].ProxyFqcn)
		fpWriteU8(h, 0)
	}

	// --- search_results ---
	srIdx := fpIndexes(len(searchResults), func(i int) string { return searchResults[i].ResultFqcn })
	fpWriteUsize(h, len(srIdx))
	for _, i := range srIdx {
		fpWriteStr(h, searchResults[i].ResultFqcn)
		fpWriteU8(h, 0)
		fpWriteStr(h, searchResults[i].SourceFqcn)
		fpWriteU8(h, 0)
	}

	// --- proxy_deferred ---
	pdIdx := fpIndexes(len(proxyDeferred), func(i int) string { return proxyDeferred[i].ProxyFqcn })
	fpWriteUsize(h, len(pdIdx))
	for _, i := range pdIdx {
		fpWriteStr(h, proxyDeferred[i].ProxyFqcn)
		fpWriteU8(h, 0)
		fpWriteStr(h, proxyDeferred[i].TargetFqcn)
		fpWriteU8(h, 0)
	}

	// --- extension_specs ---
	esIdx := fpIndexes(len(extensionSpecs), func(i int) string { return extensionSpecs[i].ExtensionInterfaceFqcn })
	fpWriteUsize(h, len(esIdx))
	for _, i := range esIdx {
		spec := &extensionSpecs[i]
		fpWriteStr(h, spec.SourceInterfaceFqcn)
		fpWriteU8(h, 0)
		fpWriteStr(h, spec.ExtensionInterfaceFqcn)
		fpWriteU8(h, 0)
		fpWriteStr(h, spec.ExtensionClassFqcn)
		fpWriteU8(h, 0)
		fpWriteUsize(h, len(spec.Attributes))
		for _, attr := range spec.Attributes {
			fpWriteStr(h, attr.Code)
			fpWriteU8(h, 0)
			fpWriteStr(h, attr.PhpType)
			fpWriteU8(h, 0)
		}
	}

	// --- resolved PHP constants (values from PHP runtime, not source-scanned) ---
	constKeys := fpSortedKeys(resolvedConstValues)
	fpWriteUsize(h, len(constKeys))
	for _, k := range constKeys {
		tag, s := resolvedConstFpTag(resolvedConstValues[k])
		fpWriteStr(h, k)
		fpWriteU8(h, 0)
		fpWriteU8(h, tag)
		fpWriteStr(h, s)
		fpWriteU8(h, 0)
	}

	// --- module_paths (setup runtime override inputs) ---
	mpaths := append([]string(nil), modulePaths...)
	sort.Strings(mpaths)
	fpWriteUsize(h, len(mpaths))
	for _, p := range mpaths {
		fpWriteStr(h, p)
		fpWriteU8(h, 0)
	}

	var out [8]byte
	binary.LittleEndian.PutUint64(out[:], h.Sum64())
	return out
}

// fpIndexes returns 0..n sorted (stably) by key(i).
func fpIndexes(n int, key func(i int) string) []int {
	idx := make([]int, n)
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return key(idx[a]) < key(idx[b]) })
	return idx
}

func resolvedConstFpTag(v ResolvedConstValue) (uint8, string) {
	switch v.Kind {
	case ResolvedConstString:
		return 0, v.Value
	case ResolvedConstNumber:
		return 1, v.Value
	case ResolvedConstBool:
		if v.Bool {
			return 2, "true"
		}
		return 3, "false"
	default:
		return 4, ""
	}
}
