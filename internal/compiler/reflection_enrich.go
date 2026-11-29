package compiler

import (
	"encoding/binary"
	"hash/fnv"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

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

// generatedFiles records the content of every file produced in Phase 6, keyed
// by output path, so Phase 7 can parse it without reading it back from disk.
type generatedFiles struct {
	files sync.Map
}

func (g *generatedFiles) add(path, content string) {
	if g != nil {
		g.files.Store(path, content)
	}
}

func (g *generatedFiles) get(path string) (string, bool) {
	if g == nil {
		return "", false
	}
	v, ok := g.files.Load(path)
	if !ok {
		return "", false
	}
	return v.(string), true
}

// extractGeneratedClassMap scans generated/code like Magento's
// "generated_helpers" compile path: every PHP file counts, including files in
// Test directories and files this run did not produce. Files written in this
// run are parsed from memory.
// files is the WalkMagentoPhpFiles listing of codeRoot.
func extractGeneratedClassMap(codeRoot string, files []string, generated *generatedFiles) map[string]*phpextract.ClassInfo {
	// The walk returns real paths; generated files are keyed by output path.
	realRoot := codeRoot
	if r, err := filepath.EvalSymlinks(codeRoot); err == nil {
		if abs, err := filepath.Abs(r); err == nil {
			realRoot = abs
		}
	}
	extracted := par.FilterMap(files, func(path string) (*phpextract.ClassInfo, bool) {
		key := path
		if strings.HasPrefix(path, realRoot+"/") {
			key = codeRoot + path[len(realRoot):]
		}
		if content, ok := generated.get(key); ok {
			info, err := phpextract.LexerExtractBytes(path, []byte(content))
			if err == nil && info != nil {
				return info, true
			}
		}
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

// pruneGeneratedCode deletes PHP files under codeRoot that this run did not
// generate (left over from removed modules or plugins, or generated on the fly
// by Magento at runtime) and removes directories left empty. It returns the
// number of deleted files.
func pruneGeneratedCode(codeRoot string, generated *generatedFiles) int {
	removed := 0
	var dirs []string
	_ = filepath.WalkDir(codeRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != codeRoot {
				dirs = append(dirs, path)
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".php") {
			return nil
		}
		if _, ok := generated.get(path); ok {
			return nil
		}
		if os.Remove(path) == nil {
			removed++
		}
		return nil
	})
	// Deepest first, so parents empty out after their children.
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	for _, d := range dirs {
		_ = os.Remove(d) // only succeeds when empty
	}
	return removed
}

// mixForeignGeneratedFiles folds the paths of PHP files under generated/code
// that this run did not generate into a Phase 7 fingerprint.
// files is the WalkMagentoPhpFiles listing of codeRoot.
func mixForeignGeneratedFiles(fp [8]byte, files []string, generated *generatedFiles) [8]byte {
	h := fnv.New64a()
	h.Write(fp[:])
	for _, path := range files {
		if _, ok := generated.get(path); ok {
			continue
		}
		h.Write([]byte(path))
		h.Write([]byte{0})
	}
	var out [8]byte
	binary.LittleEndian.PutUint64(out[:], h.Sum64())
	return out
}

// mixAppActionList folds the action list into the Phase 7 fingerprint, since
// controllers in excluded paths are not part of the scanned class map.
func mixAppActionList(fp [8]byte, appActionList string) [8]byte {
	h := fnv.New64a()
	h.Write(fp[:])
	h.Write([]byte(appActionList))
	var out [8]byte
	binary.LittleEndian.PutUint64(out[:], h.Sum64())
	return out
}
