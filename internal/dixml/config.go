// TKT-012: DiConfig query methods replicating PHP ObjectManager/Config/Config.php behavior.
package dixml

import (
	"fmt"
	"hash/fnv"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/yireo/go-di-compile/internal/fsutil"
	"github.com/yireo/go-di-compile/internal/logx"
	"github.com/yireo/go-di-compile/internal/par"
)

// GetPreference resolves the concrete implementation for a given interface or abstract class.
//
// Follows the preference chain with cycle detection.
// Returns the input type if no preference is configured.
func (c *DiConfig) GetPreference(fqcn string) string {
	visited := map[string]struct{}{}
	current := normalize(fqcn)
	for {
		if _, ok := visited[current]; ok {
			// Cycle detected — return what we have
			logx.Warnf("Circular preference chain detected for: %s", current)
			return current
		}
		visited[current] = struct{}{}
		next, ok := preferenceValueCaseInsensitive(c, current)
		if !ok {
			return current
		}
		next = normalize(next)
		if next == current {
			return current
		}
		current = next
	}
}

// GetInstanceType resolves the concrete class for a virtual type (following the `type` attribute chain).
//
// If name is a virtualType, returns the concrete type_name.
// Otherwise returns name unchanged.
func (c *DiConfig) GetInstanceType(name string) string {
	visited := map[string]struct{}{}
	current := normalize(name)
	for {
		if _, ok := visited[current]; ok {
			logx.Warnf("Circular virtualType chain for: %s", current)
			return current
		}
		visited[current] = struct{}{}
		vt, ok := c.VirtualTypes[current]
		if !ok {
			return current
		}
		next := normalize(vt.TypeName)
		if next == "" || next == current {
			return current
		}
		current = next
	}
}

// GetArguments returns the configured `<argument>` list for a type
// (pointers into the TypeConfig's Arguments slice).
func (c *DiConfig) GetArguments(typeName string) []*Argument {
	name := normalize(typeName)
	tc := typeConfigCaseInsensitive(c, name)
	if tc == nil {
		return []*Argument{}
	}
	out := make([]*Argument, 0, len(tc.Arguments))
	for i := range tc.Arguments {
		out = append(out, &tc.Arguments[i])
	}
	return out
}

// IsShared reports whether the type is shared (singleton). Defaults to true.
func (c *DiConfig) IsShared(fqcn string) bool {
	name := normalize(fqcn)
	tc := typeConfigCaseInsensitive(c, name)
	if tc == nil || tc.Shared == nil {
		return true
	}
	return *tc.Shared
}

// GetActivePlugins returns active (non-disabled) plugins for a type, sorted by sort_order then name.
func (c *DiConfig) GetActivePlugins(fqcn string) []*Plugin {
	name := normalize(fqcn)
	plugins := []*Plugin{}
	if ps, ok := c.Plugins[name]; ok {
		for i := range ps {
			if !ps[i].Disabled {
				plugins = append(plugins, &ps[i])
			}
		}
	}
	sort.SliceStable(plugins, func(i, j int) bool {
		a, b := plugins[i], plugins[j]
		if a.SortOrder != b.SortOrder {
			return a.SortOrder < b.SortOrder
		}
		return a.Name < b.Name
	})
	return plugins
}

// ClassExistsInConfig reports whether any class or virtual type with this name exists in the config.
func (c *DiConfig) ClassExistsInConfig(fqcn string) bool {
	name := normalize(fqcn)
	if _, ok := c.TypeConfigs[name]; ok {
		return true
	}
	_, ok := c.VirtualTypes[name]
	return ok
}

// LoadFromMagentoRoot walks all di.xml files for a Magento install in correct merge order.
//
// Order: app/etc (primary) → vendor/magento → vendor/* (non-magento) → app/code
func LoadFromMagentoRoot(magentoRoot string) (*DiConfig, error) {
	var configs []*DiConfig
	diXmlPaths := FindDiXmlFiles(magentoRoot, map[string]int{})
	for _, path := range diXmlPaths {
		c, err := ParseDiXmlImpl(path)
		if err != nil {
			logx.Warnf("Failed to parse %s: %v", path, err)
			continue
		}
		configs = append(configs, c)
	}
	return MergeConfigs(configs), nil
}

// LoadFromMagentoRoot is the method form of the package-level LoadFromMagentoRoot
// (Rust: associated function DiConfig::load_from_magento_root). The receiver is ignored.
func (*DiConfig) LoadFromMagentoRoot(magentoRoot string) (*DiConfig, error) {
	return LoadFromMagentoRoot(magentoRoot)
}

func preferenceValueCaseInsensitive(config *DiConfig, key string) (string, bool) {
	if v, ok := config.Preferences[key]; ok {
		return v, true
	}
	keyLower := AsciiLower(key)
	if canonical, ok := config.PreferenceKeysLc[keyLower]; ok {
		if v, ok := config.Preferences[canonical]; ok {
			return v, true
		}
	}
	return "", false
}

func typeConfigCaseInsensitive(config *DiConfig, key string) *TypeConfig {
	if tc, ok := config.TypeConfigs[key]; ok {
		return tc
	}
	keyLower := AsciiLower(key)
	if canonical, ok := config.TypeConfigKeysLc[keyLower]; ok {
		if tc, ok := config.TypeConfigs[canonical]; ok {
			return tc
		}
	}
	return nil
}

// FindDiXmlFiles collects **global-only** di.xml files in Magento merge order.
//
// Only includes `etc/di.xml` files (not area-specific `etc/{area}/di.xml`).
// Merge order: app/etc (primary) → vendor/magento/* → vendor/*/* → app/code/*/*
// Within each priority tier, files are ordered by Magento module load order
// from `app/etc/config.php` (the moduleOrder map), then by path.
func FindDiXmlFiles(magentoRoot string, moduleOrder map[string]int) []string {
	return collectDiXmlFiles(magentoRoot, nil, moduleOrder)
}

// FindDiXmlFilesForArea collects di.xml files for a specific area in Magento merge order.
//
// Returns the global `etc/di.xml` files **plus** `etc/{area}/di.xml` overlays.
// Area files are loaded after global files with the same source priority, so
// they override global settings for that area.
func FindDiXmlFilesForArea(magentoRoot string, area string, moduleOrder map[string]int) []string {
	return collectDiXmlFiles(magentoRoot, &area, moduleOrder)
}

// FindAllDiXmlFiles collects ALL di.xml files from all areas (global + every area).
//
// Used when detecting which classes need interceptors/factories/proxies.
// Magento determines interception requirements by considering plugin
// registrations across ALL areas, not just the global scope.
func FindAllDiXmlFiles(magentoRoot string, moduleOrder map[string]int) []string {
	areas := []string{
		"global",
		"frontend",
		"adminhtml",
		"crontab",
		"webapi_rest",
		"webapi_soap",
		"graphql",
	}
	seen := map[string]struct{}{}
	var result []string
	// Global first
	for _, p := range collectDiXmlFiles(magentoRoot, nil, moduleOrder) {
		if _, ok := seen[p]; !ok {
			seen[p] = struct{}{}
			result = append(result, p)
		}
	}
	// Then each area overlay
	for _, area := range areas {
		a := area
		for _, p := range collectDiXmlFiles(magentoRoot, &a, moduleOrder) {
			if _, ok := seen[p]; !ok {
				seen[p] = struct{}{}
				result = append(result, p)
			}
		}
	}
	return result
}

type diPathEntry struct {
	priority  uint8
	moduleIdx int
	path      string
}

// noModuleIdx mirrors Rust's usize::MAX for modules missing from the module order.
const noModuleIdx = math.MaxInt

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// comparePaths compares paths component-wise like Rust's Path Ord.
func comparePaths(a, b string) int {
	ca := pathComponents(a)
	cb := pathComponents(b)
	for i := 0; i < len(ca) && i < len(cb); i++ {
		if c := strings.Compare(ca[i], cb[i]); c != 0 {
			return c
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

func pathComponents(p string) []string {
	var out []string
	if strings.HasPrefix(p, "/") {
		out = append(out, "/")
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." {
			continue
		}
		out = append(out, part)
	}
	return out
}

func moduleIdxFor(moduleRoot string, moduleOrder map[string]int) int {
	if n, ok := cachedModuleName(moduleRoot); ok {
		if idx, ok := moduleOrder[n]; ok {
			return idx
		}
	}
	return noModuleIdx
}

func shouldSkipScanDir(name string) bool {
	switch name {
	case ".git", "node_modules", "Test", "Tests", "test", "tests", "dev":
		return true
	}
	return false
}

func discoverModuleRootsFromRegistration(packageRoot string) []string {
	type item struct {
		dir   string
		depth int
	}
	var roots []string
	stack := []item{{packageRoot, 0}}
	const maxDepth = 6

	for len(stack) > 0 {
		it := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if it.depth > maxDepth {
			continue
		}
		entries, err := os.ReadDir(it.dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			path := filepath.Join(it.dir, entry.Name())
			mode := entry.Type()
			if mode.IsRegular() {
				if entry.Name() == "registration.php" {
					roots = append(roots, filepath.Dir(path))
				}
				continue
			}
			if mode.IsDir() {
				if shouldSkipScanDir(entry.Name()) {
					continue
				}
				stack = append(stack, item{path, it.depth + 1})
			}
		}
	}

	sort.Slice(roots, func(i, j int) bool { return comparePaths(roots[i], roots[j]) < 0 })
	// dedup consecutive
	out := roots[:0]
	for i, r := range roots {
		if i == 0 || comparePaths(r, out[len(out)-1]) != 0 {
			out = append(out, r)
		}
	}
	return out
}

var (
	moduleRootsCacheMu sync.Mutex
	moduleRootsCache   = map[string][]string{}
	moduleNameCacheMu  sync.Mutex
	moduleNameCache    = map[string]*string{}
)

// cachedDiscoverModuleRoots is a cached wrapper around discoverModuleRootsFromRegistration.
//
// collectDiXmlFiles is called many times per process run for the same package roots;
// the cache reduces DFS traversals to one per unique package root.
func cachedDiscoverModuleRoots(packageRoot string) []string {
	moduleRootsCacheMu.Lock()
	if cached, ok := moduleRootsCache[packageRoot]; ok {
		moduleRootsCacheMu.Unlock()
		return append([]string(nil), cached...)
	}
	moduleRootsCacheMu.Unlock()
	roots := discoverModuleRootsFromRegistration(packageRoot)
	moduleRootsCacheMu.Lock()
	moduleRootsCache[packageRoot] = append([]string(nil), roots...)
	moduleRootsCacheMu.Unlock()
	return roots
}

// diModuleRoot is a directory that may hold etc/di.xml files, with its merge
// priority tier and module load-order index.
type diModuleRoot struct {
	priority  uint8
	moduleIdx int
	dir       string
	// etc lists the etc/ entries; nil when etc/ is missing.
	etcFiles map[string]struct{}
	etcDirs  map[string]map[string]struct{}
}

func (r *diModuleRoot) has(area *string) bool {
	if r.etcFiles == nil {
		return false
	}
	if area == nil {
		_, ok := r.etcFiles["di.xml"]
		return ok
	}
	files, ok := r.etcDirs[*area]
	if !ok {
		return false
	}
	_, ok = files["di.xml"]
	return ok
}

func newDiModuleRoot(priority uint8, moduleIdx int, dir string) diModuleRoot {
	r := diModuleRoot{priority: priority, moduleIdx: moduleIdx, dir: dir}
	etc := filepath.Join(dir, "etc")
	entries, err := os.ReadDir(etc)
	if err != nil {
		return r
	}
	r.etcFiles = map[string]struct{}{}
	r.etcDirs = map[string]map[string]struct{}{}
	for _, e := range entries {
		entryIsDir := e.IsDir()
		if e.Type()&os.ModeSymlink != 0 {
			entryIsDir = isDir(filepath.Join(etc, e.Name()))
		}
		if !entryIsDir {
			r.etcFiles[e.Name()] = struct{}{}
			continue
		}
		if !pathExists(filepath.Join(etc, e.Name(), "di.xml")) {
			continue
		}
		r.etcDirs[e.Name()] = map[string]struct{}{"di.xml": {}}
	}
	return r
}

// discoverDiModuleRoots lists every directory that can contribute di.xml
// files: vendor/magento/*, other vendor packages (including nested module
// roots found via registration.php) and app/code/*/*. app/etc is handled by
// the caller.
func discoverDiModuleRoots(magentoRoot string, moduleOrder map[string]int) []diModuleRoot {
	type candidate struct {
		priority uint8
		dir      string
		nested   bool
	}
	var candidates []candidate
	vendorDirs := func(base string, priority uint8, nested bool) {
		if !isDir(base) {
			return
		}
		entries, err := os.ReadDir(base)
		if err != nil {
			return
		}
		for _, entry := range entries {
			p := filepath.Join(base, entry.Name())
			if isDir(p) {
				candidates = append(candidates, candidate{priority, p, nested})
			}
		}
	}

	// Priority 1: vendor/magento/*
	vendorDirs(filepath.Join(magentoRoot, "vendor/magento"), 1, false)

	// Priority 2: other vendor/vendor/* (non-magento); nested module roots,
	// e.g. package/src/<module>/registration.php, are honoured too.
	if vendors, err := os.ReadDir(filepath.Join(magentoRoot, "vendor")); err == nil {
		for _, vendor := range vendors {
			if vendor.Name() == "magento" {
				continue
			}
			vendorDirs(filepath.Join(magentoRoot, "vendor", vendor.Name()), 2, true)
		}
	}

	// Priority 3: app/code/*/*
	if vendors, err := os.ReadDir(filepath.Join(magentoRoot, "app/code")); err == nil {
		for _, vendor := range vendors {
			vendorPath := filepath.Join(magentoRoot, "app/code", vendor.Name())
			modules, err := os.ReadDir(vendorPath)
			if err != nil {
				continue
			}
			for _, module := range modules {
				candidates = append(candidates, candidate{3, filepath.Join(vendorPath, module.Name()), false})
			}
		}
	}

	perCandidate := par.Map(candidates, func(c candidate) []diModuleRoot {
		out := []diModuleRoot{newDiModuleRoot(c.priority, moduleIdxFor(c.dir, moduleOrder), c.dir)}
		if c.nested {
			for _, moduleRoot := range cachedDiscoverModuleRoots(c.dir) {
				out = append(out, newDiModuleRoot(c.priority, moduleIdxFor(moduleRoot, moduleOrder), moduleRoot))
			}
		}
		return out
	})
	var roots []diModuleRoot
	for _, r := range perCandidate {
		roots = append(roots, r...)
	}
	return roots
}

type diRootsCacheKey struct {
	root  string
	order string
}

func moduleOrderKey(moduleOrder map[string]int) string {
	keys := make([]string, 0, len(moduleOrder))
	for k := range moduleOrder {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	h := fnv.New64a()
	for _, k := range keys {
		fmt.Fprintf(h, "%s=%d;", k, moduleOrder[k])
	}
	return fmt.Sprintf("%d:%x", len(keys), h.Sum64())
}

var (
	diRootsCacheMu sync.Mutex
	diRootsCache   = map[diRootsCacheKey][]diModuleRoot{}
)

// cachedDiModuleRoots memoizes discoverDiModuleRoots per Magento root and
// module-order map: the global, all-areas and per-area lookups of one compile
// share a single filesystem scan.
func cachedDiModuleRoots(magentoRoot string, moduleOrder map[string]int) []diModuleRoot {
	key := diRootsCacheKey{root: magentoRoot, order: moduleOrderKey(moduleOrder)}
	diRootsCacheMu.Lock()
	defer diRootsCacheMu.Unlock()
	if roots, ok := diRootsCache[key]; ok {
		return roots
	}
	roots := discoverDiModuleRoots(magentoRoot, moduleOrder)
	diRootsCache[key] = roots
	return roots
}

// collectDiXmlFiles collects di.xml files with optional area overlay.
//
// Each entry is (priority, moduleIdx, path) where priority controls the
// broad merge tier and moduleIdx is the Magento module load order index from
// `app/etc/config.php`, providing deterministic tie-breaking within each tier.
func collectDiXmlFiles(magentoRoot string, area *string, moduleOrder map[string]int) []string {
	var paths []diPathEntry

	// Priority 0: app/etc/di.xml (primary scope)
	appEtcDi := filepath.Join(magentoRoot, "app/etc/di.xml")
	if pathExists(appEtcDi) {
		paths = append(paths, diPathEntry{0, 0, appEtcDi})
	}

	roots := cachedDiModuleRoots(magentoRoot, moduleOrder)
	for i := range roots {
		r := &roots[i]
		if r.has(nil) {
			paths = append(paths, diPathEntry{r.priority, r.moduleIdx, filepath.Join(r.dir, "etc/di.xml")})
		}
		if area != nil && r.has(area) {
			paths = append(paths, diPathEntry{r.priority, r.moduleIdx, filepath.Join(r.dir, "etc", *area, "di.xml")})
		}
	}

	// Sort by (priority, moduleIdx, path) for deterministic Magento-order merging
	sort.SliceStable(paths, func(i, j int) bool {
		a, b := paths[i], paths[j]
		if a.priority != b.priority {
			return a.priority < b.priority
		}
		if a.moduleIdx != b.moduleIdx {
			return a.moduleIdx < b.moduleIdx
		}
		return comparePaths(a.path, b.path) < 0
	})
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		out = append(out, p.path)
	}
	return out
}

func normalize(s string) string {
	return strings.TrimLeft(strings.TrimSpace(s), "\\")
}

// moduleNameFromModuleXml reads the module name from `etc/module.xml` using a simple string search.
//
// Returns false if the file doesn't exist or has no `name="..."` attribute.
func moduleNameFromModuleXml(moduleRoot string) (string, bool) {
	data, err := fsutil.ReadFile(filepath.Join(moduleRoot, "etc/module.xml"))
	if err != nil || !utf8.Valid(data) {
		return "", false
	}
	content := string(data)
	namePos := strings.Index(content, "name=\"")
	if namePos < 0 {
		return "", false
	}
	rest := content[namePos+6:]
	endPos := strings.IndexByte(rest, '"')
	if endPos < 0 {
		return "", false
	}
	name := rest[:endPos]
	if name == "" {
		return "", false
	}
	return name, true
}

// cachedModuleName is a cached wrapper around moduleNameFromModuleXml.
func cachedModuleName(moduleRoot string) (string, bool) {
	moduleNameCacheMu.Lock()
	if cached, ok := moduleNameCache[moduleRoot]; ok {
		moduleNameCacheMu.Unlock()
		if cached == nil {
			return "", false
		}
		return *cached, true
	}
	moduleNameCacheMu.Unlock()
	name, ok := moduleNameFromModuleXml(moduleRoot)
	var entry *string
	if ok {
		entry = &name
	}
	moduleNameCacheMu.Lock()
	moduleNameCache[moduleRoot] = entry
	moduleNameCacheMu.Unlock()
	return name, ok
}
