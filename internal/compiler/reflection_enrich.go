package compiler

import (
	"os"
	"sort"
	"strings"

	"github.com/yireo/go-di-compile/internal/dixml"
	"github.com/yireo/go-di-compile/internal/par"
	"github.com/yireo/go-di-compile/internal/phpextract"
)

// enrichAllConstructorsWithReflection is the merged single-pass replacement for
// the three formerly sequential reflection functions.
//
// Collects candidates from all three passes in one sequential scan, then
// dispatches a single parallel call over the unified list.
//
// Returns (ctorDefaultsReflected, inheritedReflected, vtTargetReflected).
//
// ClassInfo values are replaced copy-on-write (never mutated in place) because
// Go class maps share *ClassInfo pointers where Rust would have cloned.
func enrichAllConstructorsWithReflection(
	classMap map[string]*phpextract.ClassInfo,
	argumentTypeNames []string,
	diConfig *dixml.DiConfig,
	magentoRoot string,
	phpBin string,
) (int, int, int) {
	type candidate struct {
		fqcn string
		kind uint8
	}
	// kind: 0 = update ctor (allow empty), 1 = update ctor (skip empty), 2 = insert if missing
	candidates := []candidate{}

	// Pass 1: classes whose existing ctor has constant-reference defaults.
	// Sorted for determinism (Rust iterates FxHashMap order).
	fqcns := make([]string, 0, len(classMap))
	for fqcn := range classMap {
		fqcns = append(fqcns, fqcn)
	}
	sort.Strings(fqcns)
	for _, fqcn := range fqcns {
		info := classMap[fqcn]
		needs := info.Constructor != nil && constructorDefaultsNeedConstantReflection(info.Constructor.Params)
		if needs {
			candidates = append(candidates, candidate{fqcn, 0})
		}
	}

	// Pass 2: argument-universe classes with no ctor that inherit from something
	// outside our scan scope.
	for _, fqcn := range argumentTypeNames {
		if info, ok := classMap[fqcn]; ok {
			if info.Constructor == nil && !info.IsAbstract && info.Extends != nil {
				candidates = append(candidates, candidate{fqcn, 1})
			}
		}
	}

	// Pass 3: concrete targets of virtual types that are absent from class_map
	// (e.g. Monolog\Logger or other third-party classes).
	vtTargets := map[string]struct{}{}
	for _, name := range argumentTypeNames {
		vtName := strings.TrimLeft(name, "\\")
		if _, ok := diConfig.VirtualTypes[vtName]; !ok {
			continue
		}
		target := diConfig.GetInstanceType(vtName)
		if target == vtName {
			continue
		}
		if _, ok := classMap[target]; ok {
			continue
		}
		vtTargets[target] = struct{}{}
	}
	sortedTargets := make([]string, 0, len(vtTargets))
	for target := range vtTargets {
		sortedTargets = append(sortedTargets, target)
	}
	sort.Strings(sortedTargets)
	for _, target := range sortedTargets {
		candidates = append(candidates, candidate{target, 2})
	}

	if len(candidates) == 0 {
		return 0, 0, 0
	}

	type reflectedEntry struct {
		fqcn   string
		params []phpextract.ConstructorParam
		kind   uint8
	}
	reflected := par.FilterMap(candidates, func(c candidate) (reflectedEntry, bool) {
		params, ok := reflectConstructorParams(c.fqcn, magentoRoot, phpBin)
		if !ok {
			return reflectedEntry{}, false
		}
		if c.kind == 1 && len(params) == 0 {
			return reflectedEntry{}, false // inherited no-arg ctor is not useful
		}
		return reflectedEntry{c.fqcn, params, c.kind}, true
	})

	count0, count1, count2 := 0, 0, 0
	for _, r := range reflected {
		if r.kind == 2 {
			if _, ok := classMap[r.fqcn]; !ok {
				classMap[r.fqcn] = syntheticReflectedClassInfo(r.fqcn, r.params)
			}
			count2++
		} else if info, ok := classMap[r.fqcn]; ok {
			updated := *info
			updated.Constructor = &phpextract.Constructor{Params: r.params}
			classMap[r.fqcn] = &updated
			if r.kind == 0 {
				count0++
			} else {
				count1++
			}
		}
	}

	return count0, count1, count2
}

func syntheticReflectedClassInfo(fqcn string, params []phpextract.ConstructorParam) *phpextract.ClassInfo {
	normalized := strings.TrimLeft(fqcn, "\\")
	var namespace, name string
	if idx := strings.LastIndex(normalized, "\\"); idx >= 0 {
		namespace = normalized[:idx]
		name = normalized[idx+1:]
	} else {
		namespace = ""
		name = normalized
	}

	return &phpextract.ClassInfo{
		Path:          "__reflected__/constructor.php",
		Namespace:     namespace,
		Name:          name,
		Fqcn:          normalized,
		Kind:          phpextract.KindClass,
		Extends:       nil,
		Implements:    []string{},
		Constructor:   &phpextract.Constructor{Params: params},
		IsAbstract:    false,
		IsFinal:       false,
		PublicMethods: []phpextract.MethodSignature{},
	}
}

func constructorDefaultsNeedConstantReflection(params []phpextract.ConstructorParam) bool {
	for i := range params {
		if params[i].DefaultValue != nil && strings.Contains(*params[i].DefaultValue, "::") {
			return true
		}
	}
	return false
}

func extractGeneratedClassMap(codeRoot string) map[string]*phpextract.ClassInfo {
	if st, err := os.Stat(codeRoot); err != nil || !st.IsDir() {
		return map[string]*phpextract.ClassInfo{}
	}
	files := phpextract.WalkPhpFiles([]string{codeRoot})
	extracted := par.FilterMap(files, func(path string) (*phpextract.ClassInfo, bool) {
		res := phpextract.ExtractFile(path)
		if res.Status == phpextract.ExtractOK && res.Info != nil {
			return res.Info, true
		}
		return nil, false
	})

	m := make(map[string]*phpextract.ClassInfo, len(extracted))
	for _, info := range extracted {
		m[info.Fqcn] = info
	}
	return m
}

// mergedClassMap returns base overlaid with extra. The *ClassInfo values are
// shared (treated as immutable; see enrichAllConstructorsWithReflection).
func mergedClassMap(base, extra map[string]*phpextract.ClassInfo) map[string]*phpextract.ClassInfo {
	out := make(map[string]*phpextract.ClassInfo, len(base)+len(extra))
	for fqcn, info := range base {
		out[fqcn] = info
	}
	for fqcn, info := range extra {
		out[fqcn] = info
	}
	return out
}
