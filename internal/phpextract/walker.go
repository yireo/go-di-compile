package phpextract

import (
	"os"
	"sort"
	"strings"

	"github.com/yireo/go-di-compile/internal/par"
)

// ReadModulePaths discovers module root paths from registration.php files and
// known library paths. The result is sorted and deduplicated using Rust
// `PathBuf` ordering/equality (see ComparePaths).
func ReadModulePaths(magentoRoot string) []string {
	paths := []string{}

	// vendor/magento/*/registration.php
	vendorMagento := rustJoin(magentoRoot, "vendor/magento")
	if isDirPath(vendorMagento) {
		entries, _ := os.ReadDir(vendorMagento)
		for _, entry := range entries {
			p := rustJoin(vendorMagento, entry.Name())
			if isDirPath(p) && pathExists(rustJoin(p, "registration.php")) {
				paths = append(paths, p)
			}
		}
	}

	// app/code/*/*/registration.php
	appCode := rustJoin(magentoRoot, "app/code")
	if isDirPath(appCode) {
		vendors, _ := os.ReadDir(appCode)
		for _, vendor := range vendors {
			vendorPath := rustJoin(appCode, vendor.Name())
			modules, _ := os.ReadDir(vendorPath)
			for _, module := range modules {
				p := rustJoin(vendorPath, module.Name())
				if isDirPath(p) && pathExists(rustJoin(p, "registration.php")) {
					paths = append(paths, p)
				}
			}
		}
	}

	// vendor/magento/framework (library, no registration.php at root)
	framework := rustJoin(magentoRoot, "vendor/magento/framework")
	if isDirPath(framework) && !containsPath(paths, framework) {
		paths = append(paths, framework)
	}

	// root setup source (no registration.php)
	// NOTE: setup/src is included for class map / factory-candidate resolution only.
	// PHP treats setup as type SETUP (not MODULE) — interceptors for Setup classes
	// are suppressed post-detection in the CLI, not here.
	setup := rustJoin(magentoRoot, "setup")
	if isDirPath(setup) && !containsPath(paths, setup) {
		paths = append(paths, setup)
	}

	// Other third-party vendor modules: vendor/{vendor}/{package}/.../registration.php
	// Discover module roots from registration.php paths inside each package.
	vendorDir := rustJoin(magentoRoot, "vendor")
	vendors, _ := os.ReadDir(vendorDir)
	for _, vendor := range vendors {
		if vendor.Name() == "magento" {
			continue // already handled above
		}
		vpath := rustJoin(vendorDir, vendor.Name())
		if !isDirPath(vpath) {
			continue
		}
		modules, _ := os.ReadDir(vpath)
		for _, module := range modules {
			mpath := rustJoin(vpath, module.Name())
			if !isDirPath(mpath) {
				continue
			}
			paths = append(paths, discoverModuleRootsFromRegistration(mpath)...)
		}
	}

	return sortDedupPaths(paths)
}

func discoverModuleRootsFromRegistration(packageRoot string) []string {
	type item struct {
		dir   string
		depth int
	}
	const maxDepth = 6
	roots := []string{}
	stack := []item{{packageRoot, 0}}

	for len(stack) > 0 {
		it := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if it.depth > maxDepth {
			continue
		}
		entries, _ := os.ReadDir(it.dir)
		for _, entry := range entries {
			path := rustJoin(it.dir, entry.Name())
			ft := entry.Type()
			if ft.IsRegular() {
				if entry.Name() == "registration.php" {
					if parent, ok := rustParentRel(path); ok {
						roots = append(roots, parent)
					}
				}
				continue
			}
			if ft.IsDir() {
				if shouldSkipScanDir(entry.Name()) {
					continue
				}
				stack = append(stack, item{path, it.depth + 1})
			}
		}
	}

	return sortDedupPaths(roots)
}

func shouldSkipScanDir(name string) bool {
	switch name {
	case ".git", "node_modules", "Test", "Tests", "test", "tests", "dev", "TestFramework",
		"magento2-functional-testing-framework":
		return true
	}
	return false
}

// isExcludedWalkDirName is the WalkBuilder filter_entry predicate: excludes
// test directories and test framework packages that PHP's DI compiler also skips.
func isExcludedWalkDirName(name string) bool {
	switch name {
	case "Test", "tests", "Tests", "test", "TestFramework", "magento2-functional-testing-framework":
		return true
	}
	return false
}

// WalkPhpFiles walks PHP files across the given module paths, excluding Test
// directories. Mirrors the Rust `ignore::WalkBuilder` behaviour (hidden
// directories skipped, .gitignore/.ignore honoured, symlinks not followed).
// The result is sorted and deduplicated using Rust `PathBuf` ordering.
func WalkPhpFiles(modulePaths []string) []string {
	w := newIgnoreWalker()
	filter := func(name string) bool { return !isExcludedWalkDirName(name) }
	perRoot := par.Map(modulePaths, func(modulePath string) []string {
		return w.walk(modulePath, filter)
	})
	files := []string{}
	for _, f := range perRoot {
		files = append(files, f...)
	}
	return sortDedupPaths(files)
}

// ---------------------------------------------------------------------------
// Rust PathBuf ordering / equality
// ---------------------------------------------------------------------------

type pathComponent struct {
	kind int // 0 RootDir, 1 CurDir, 2 ParentDir, 3 Normal (matches Rust enum order)
	name string
}

func pathComponents(p string) []pathComponent {
	var comps []pathComponent
	rest := p
	if strings.HasPrefix(p, "/") {
		comps = append(comps, pathComponent{kind: 0})
		rest = strings.TrimLeft(p, "/")
	} else if p == "." || strings.HasPrefix(p, "./") {
		comps = append(comps, pathComponent{kind: 1})
		rest = strings.TrimLeft(p[1:], "/")
	}
	for _, seg := range strings.Split(rest, "/") {
		switch seg {
		case "", ".":
			continue
		case "..":
			comps = append(comps, pathComponent{kind: 2})
		default:
			comps = append(comps, pathComponent{kind: 3, name: seg})
		}
	}
	return comps
}

// ComparePaths compares two paths the way Rust's `Path` `Ord` does
// (component-wise), returning -1, 0 or 1.
func ComparePaths(a, b string) int {
	if a == b {
		return 0
	}
	ca, cb := pathComponents(a), pathComponents(b)
	for i := 0; i < len(ca) && i < len(cb); i++ {
		x, y := ca[i], cb[i]
		if x.kind != y.kind {
			if x.kind < y.kind {
				return -1
			}
			return 1
		}
		if x.name != y.name {
			if x.name < y.name {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(ca) < len(cb):
		return -1
	case len(ca) > len(cb):
		return 1
	}
	return 0
}

func containsPath(paths []string, p string) bool {
	for _, q := range paths {
		if ComparePaths(q, p) == 0 {
			return true
		}
	}
	return false
}

// sortDedupPaths mirrors `paths.sort(); paths.dedup();` on a Vec<PathBuf>.
func sortDedupPaths(paths []string) []string {
	sort.SliceStable(paths, func(i, j int) bool { return ComparePaths(paths[i], paths[j]) < 0 })
	out := paths[:0]
	for i, p := range paths {
		if i > 0 && ComparePaths(out[len(out)-1], p) == 0 {
			continue
		}
		out = append(out, p)
	}
	return out
}

// rustParentRel mirrors Rust `Path::parent` for a path produced by joining a
// file name onto a directory.
func rustParentRel(p string) (string, bool) {
	trimmed := strings.TrimRight(p, "/")
	i := strings.LastIndexByte(trimmed, '/')
	if i < 0 {
		if trimmed == "" {
			return "", false
		}
		return "", true
	}
	parent := strings.TrimRight(trimmed[:i], "/")
	if parent == "" {
		return "/", true
	}
	return parent, true
}
