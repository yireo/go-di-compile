package compiler

import (
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yireo/go-di-compile/internal/dixml"
	"github.com/yireo/go-di-compile/internal/ojson"
)

func applySetupDiCompileRuntimeOverrides(diConfig *dixml.DiConfig, magentoRoot string, modulePaths []string, phpBin string) {
	// configureObjectManager(): ClassesScanner.excludePatterns
	applySetupClassesScannerExcludePatterns(diConfig, magentoRoot, modulePaths, phpBin)
	// configureObjectManager(): ModificationChain.modificationsList
	applySetupModificationChainOverride(diConfig)
	// configureObjectManager(): PluginList.cache -> CompiledConfig (no Proxy)
	applySetupPluginListCacheOverride(diConfig)
	diConfig.RefreshLookupIndexes()
}

func applySetupClassesScannerExcludePatterns(diConfig *dixml.DiConfig, magentoRoot string, modulePaths []string, phpBin string) {
	// Prefer PHP runtime registrar paths to mirror setup:di:compile exactly.
	// Fallback to local discovery if bootstrap lookup fails.
	var moduleRoots, libraryPaths []string
	var setupRoot string
	if paths, ok := loadSetupComponentPathsFromPhp(magentoRoot, phpBin); ok {
		moduleRoots = paths.ModulePaths
		libraryPaths = paths.LibraryPaths
		setupRoot = paths.SetupPath
	} else {
		setupRoot = setupPathJoin(magentoRoot, "setup")
		libraryPaths = discoverFrameworkLibraryPaths(magentoRoot)
		moduleRoots = []string{}
		for _, p := range modulePaths {
			if setupPathStartsWith(p, setupRoot) {
				continue
			}
			isLib := false
			for _, lib := range libraryPaths {
				if setupPathEqual(p, lib) {
					isLib = true
					break
				}
			}
			if isLib {
				continue
			}
			moduleRoots = append(moduleRoots, p)
		}
	}

	applicationPatterns := buildSetupExcludedModulePatterns(moduleRoots)
	frameworkPatterns := buildSetupExcludedLibraryPatterns(libraryPaths)
	setupPatterns := []string{fmt.Sprintf(
		"#^(?:%s)(/[\\w]+)*/Test#",
		regexQuoteForHash(strings.ToValidUTF8(setupRoot, "\uFFFD")),
	)}

	excludePatterns := dixml.Argument{
		Kind: dixml.ArgArray,
		Name: "excludePatterns",
		Items: []dixml.Argument{
			stringListArrayArg("application", applicationPatterns),
			stringListArrayArg("framework", frameworkPatterns),
			stringListArrayArg("setup", setupPatterns),
		},
		SortOrder: 0,
	}

	upsertTypeArgument(
		diConfig,
		"Magento\\Setup\\Module\\Di\\Code\\Reader\\ClassesScanner",
		excludePatterns,
	)
}

func applySetupModificationChainOverride(diConfig *dixml.DiConfig) {
	modificationsList := dixml.Argument{
		Kind: dixml.ArgArray,
		Name: "modificationsList",
		Items: []dixml.Argument{
			objectItemArg(
				"BackslashTrim",
				"Magento\\Setup\\Module\\Di\\Compiler\\Config\\Chain\\BackslashTrim",
			),
			objectItemArg(
				"PreferencesResolving",
				"Magento\\Setup\\Module\\Di\\Compiler\\Config\\Chain\\PreferencesResolving",
			),
			objectItemArg(
				"InterceptorSubstitution",
				"Magento\\Setup\\Module\\Di\\Compiler\\Config\\Chain\\InterceptorSubstitution",
			),
			objectItemArg(
				"InterceptionPreferencesResolving",
				"Magento\\Setup\\Module\\Di\\Compiler\\Config\\Chain\\PreferencesResolving",
			),
		},
		SortOrder: 0,
	}

	upsertTypeArgument(
		diConfig,
		"Magento\\Setup\\Module\\Di\\Compiler\\Config\\ModificationChain",
		modificationsList,
	)
}

func applySetupPluginListCacheOverride(diConfig *dixml.DiConfig) {
	upsertTypeArgument(
		diConfig,
		"Magento\\Setup\\Module\\Di\\Code\\Generator\\PluginList",
		dixml.Argument{
			Kind:      dixml.ArgObject,
			Name:      "cache",
			Value:     "Magento\\Framework\\App\\Interception\\Cache\\CompiledConfig",
			Shared:    nil,
			SortOrder: 0,
		},
	)
}

func upsertTypeArgument(diConfig *dixml.DiConfig, typeName string, argument dixml.Argument) {
	tc, ok := diConfig.TypeConfigs[typeName]
	if !ok || tc == nil {
		tc = &dixml.TypeConfig{}
		diConfig.TypeConfigs[typeName] = tc
	}
	argName := argument.Name

	for i := range tc.Arguments {
		if tc.Arguments[i].Name == argName {
			tc.Arguments[i] = argument
			return
		}
	}
	tc.Arguments = append(tc.Arguments, argument)
}

func objectItemArg(name, fqcn string) dixml.Argument {
	return dixml.Argument{
		Kind:      dixml.ArgObject,
		Name:      name,
		Value:     fqcn,
		Shared:    nil,
		SortOrder: 0,
	}
}

func stringListArrayArg(name string, values []string) dixml.Argument {
	items := make([]dixml.Argument, 0, len(values))
	for idx, value := range values {
		items = append(items, dixml.Argument{
			Kind:      dixml.ArgString,
			Name:      strconv.Itoa(idx),
			Value:     value,
			SortOrder: 0,
		})
	}
	return dixml.Argument{
		Kind:      dixml.ArgArray,
		Name:      name,
		Items:     items,
		SortOrder: 0,
	}
}

// ModulesByBase is (base path, [(vendor dir, [module dirs])]).
type ModulesByBase struct {
	Base    string
	Vendors []modulesByVendor
}

type modulesByVendor struct {
	Vendor  string
	Modules []string
}

func buildSetupExcludedModulePatterns(moduleRoots []string) []string {
	modulesByBase := []ModulesByBase{}

	for _, moduleRoot := range moduleRoots {
		moduleDir, ok := setupPathFileName(moduleRoot)
		if !ok {
			continue
		}
		vendorPath, ok := setupPathParent(moduleRoot)
		if !ok {
			continue
		}
		vendorDir, ok := setupPathFileName(vendorPath)
		if !ok {
			continue
		}
		basePath, ok := setupPathParent(vendorPath)
		if !ok {
			continue
		}

		baseKey := strings.ToValidUTF8(basePath, "\uFFFD")
		baseIdx := -1
		for i := range modulesByBase {
			if modulesByBase[i].Base == baseKey {
				baseIdx = i
				break
			}
		}
		if baseIdx < 0 {
			modulesByBase = append(modulesByBase, ModulesByBase{Base: baseKey})
			baseIdx = len(modulesByBase) - 1
		}

		vendors := &modulesByBase[baseIdx].Vendors
		vendorIdx := -1
		for i := range *vendors {
			if (*vendors)[i].Vendor == vendorDir {
				vendorIdx = i
				break
			}
		}
		if vendorIdx < 0 {
			*vendors = append(*vendors, modulesByVendor{Vendor: vendorDir})
			vendorIdx = len(*vendors) - 1
		}

		modules := &(*vendors)[vendorIdx].Modules
		found := false
		for _, m := range *modules {
			if m == moduleDir {
				found = true
				break
			}
		}
		if !found {
			*modules = append(*modules, moduleDir)
		}
	}

	if len(modulesByBase) == 0 {
		return []string{}
	}

	basePathsRegexps := []string{}
	for _, entry := range modulesByBase {
		vendorPathsRegexps := []string{}
		for _, v := range entry.Vendors {
			if len(v.Modules) == 0 {
				continue
			}
			vendorPathsRegexps = append(vendorPathsRegexps, fmt.Sprintf("%s/(?:%s)", v.Vendor, strings.Join(v.Modules, "|")))
		}
		if len(vendorPathsRegexps) == 0 {
			continue
		}

		basePathsRegexps = append(basePathsRegexps, fmt.Sprintf(
			"%s/(?:%s)",
			regexQuoteForHash(entry.Base),
			strings.Join(vendorPathsRegexps, "|"),
		))
	}
	if len(basePathsRegexps) == 0 {
		return []string{}
	}

	return []string{
		fmt.Sprintf("#^(?:%s)/Test#", strings.Join(basePathsRegexps, "|")),
		fmt.Sprintf("#^(?:%s)/tests#", strings.Join(basePathsRegexps, "|")),
	}
}

func buildSetupExcludedLibraryPatterns(libraryPaths []string) []string {
	if len(libraryPaths) == 0 {
		return []string{}
	}
	quoted := make([]string, 0, len(libraryPaths))
	for _, p := range libraryPaths {
		quoted = append(quoted, regexQuoteForHash(strings.ToValidUTF8(p, "\uFFFD")))
	}
	joined := strings.Join(quoted, "|")
	return []string{
		fmt.Sprintf("#^(?:%s)/([\\w]+/)?Test#", joined),
		fmt.Sprintf("#^(?:%s)/([\\w]+/)?tests#", joined),
	}
}

func discoverFrameworkLibraryPaths(magentoRoot string) []string {
	out := []string{}
	vendorMagento := setupPathJoin(magentoRoot, "vendor/magento")
	if entries, err := os.ReadDir(vendorMagento); err == nil {
		for _, entry := range entries {
			path := setupPathJoin(vendorMagento, entry.Name())
			st, err := os.Stat(path)
			if err != nil || !st.IsDir() {
				continue
			}
			name := entry.Name()
			if !utf8.ValidString(name) {
				continue
			}
			if name == "framework" || strings.HasPrefix(name, "framework-") {
				out = append(out, path)
			}
		}
	}
	sort.Strings(out)
	return out
}

// SetupComponentPaths is the JSON payload printed by the PHP registrar script.
type SetupComponentPaths struct {
	Modules   []string
	Libraries []string
	Setup     string
}

// SetupComponentPathsResolved holds registrar paths as filesystem paths.
type SetupComponentPathsResolved struct {
	ModulePaths  []string
	LibraryPaths []string
	SetupPath    string
}

const setupComponentPathsScript = `
$root = rtrim((string)($argv[1] ?? ''), '/');
if ($root === '' || !is_file($root . '/app/bootstrap.php')) {
    echo 'null';
    return;
}
require $root . '/app/bootstrap.php';
$registrar = new \Magento\Framework\Component\ComponentRegistrar();
$modules = array_values($registrar->getPaths(\Magento\Framework\Component\ComponentRegistrar::MODULE));
$libraries = array_values($registrar->getPaths(\Magento\Framework\Component\ComponentRegistrar::LIBRARY));
$setupPath = (new \Magento\Framework\App\Filesystem\DirectoryList($root))
    ->getPath(\Magento\Framework\App\Filesystem\DirectoryList::SETUP);
echo json_encode(
    ['modules' => $modules, 'libraries' => $libraries, 'setup' => $setupPath],
    JSON_UNESCAPED_SLASHES
);
`

func loadSetupComponentPathsFromPhp(magentoRoot string, phpBin string) (SetupComponentPathsResolved, bool) {
	cmd := exec.Command(phpBin, "-r", setupComponentPathsScript, magentoRoot)
	stdout, err := cmd.Output()
	if err != nil {
		// Covers both spawn failure and non-zero exit status.
		return SetupComponentPathsResolved{}, false
	}

	raw := strings.ToValidUTF8(string(stdout), "\uFFFD")
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" {
		return SetupComponentPathsResolved{}, false
	}
	jsonStr := trimmed
	if !strings.HasPrefix(trimmed, "{") {
		start := strings.IndexByte(trimmed, '{')
		if start < 0 {
			return SetupComponentPathsResolved{}, false
		}
		end := strings.LastIndexByte(trimmed, '}')
		if end < 0 {
			return SetupComponentPathsResolved{}, false
		}
		if end < start {
			return SetupComponentPathsResolved{}, false
		}
		jsonStr = trimmed[start : end+1]
	}
	parsed, ok := parseSetupComponentPaths(jsonStr)
	if !ok {
		return SetupComponentPathsResolved{}, false
	}
	return SetupComponentPathsResolved{
		ModulePaths:  parsed.Modules,
		LibraryPaths: parsed.Libraries,
		SetupPath:    parsed.Setup,
	}, true
}

// parseSetupComponentPaths mirrors serde's strict deserialisation of
// SetupComponentPaths: all three fields required with the exact JSON types.
func parseSetupComponentPaths(s string) (SetupComponentPaths, bool) {
	v, err := ojson.ParseString(s)
	if err != nil || v.Kind != ojson.Object {
		return SetupComponentPaths{}, false
	}
	stringList := func(key string) ([]string, bool) {
		arr := v.Get(key)
		if arr == nil || arr.Kind != ojson.Array {
			return nil, false
		}
		out := make([]string, 0, len(arr.Arr))
		for _, item := range arr.Arr {
			s, ok := item.AsString()
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	}
	modules, ok := stringList("modules")
	if !ok {
		return SetupComponentPaths{}, false
	}
	libraries, ok := stringList("libraries")
	if !ok {
		return SetupComponentPaths{}, false
	}
	setup, ok := v.Get("setup").AsString()
	if !ok {
		return SetupComponentPaths{}, false
	}
	return SetupComponentPaths{Modules: modules, Libraries: libraries, Setup: setup}, true
}

func regexQuoteForHash(input string) string {
	var out strings.Builder
	out.Grow(len(input) + 8)
	for _, ch := range input {
		switch ch {
		case '\\', '.', '+', '*', '?', '[', '^', ']', '$', '(', ')', '{', '}', '=',
			'!', '<', '>', '|', ':', '-', '#':
			out.WriteByte('\\')
			out.WriteRune(ch)
		default:
			out.WriteRune(ch)
		}
	}
	return out.String()
}

// setupPathJoin mirrors Rust Path::join for a relative component (no cleaning).
func setupPathJoin(base, rel string) string {
	if strings.HasPrefix(rel, "/") || base == "" {
		return rel
	}
	if strings.HasSuffix(base, "/") {
		return base + rel
	}
	return base + "/" + rel
}

// setupPathComponents mirrors Rust Path::components for Unix paths (empty and
// non-leading "." components are dropped; a leading "/" is a RootDir component).
func setupPathComponents(p string) []string {
	out := []string{}
	if strings.HasPrefix(p, "/") {
		out = append(out, "/")
	}
	parts := strings.Split(p, "/")
	for i, part := range parts {
		if part == "" {
			continue
		}
		if part == "." && !(i == 0 && !strings.HasPrefix(p, "/")) {
			continue
		}
		out = append(out, part)
	}
	return out
}

// setupPathStartsWith mirrors Rust Path::starts_with (component-wise prefix).
func setupPathStartsWith(p, base string) bool {
	pc := setupPathComponents(p)
	bc := setupPathComponents(base)
	if len(bc) > len(pc) {
		return false
	}
	for i := range bc {
		if pc[i] != bc[i] {
			return false
		}
	}
	return true
}

// setupPathEqual mirrors Rust PathBuf equality (component-wise).
func setupPathEqual(a, b string) bool {
	ac := setupPathComponents(a)
	bc := setupPathComponents(b)
	if len(ac) != len(bc) {
		return false
	}
	for i := range ac {
		if ac[i] != bc[i] {
			return false
		}
	}
	return true
}

// setupPathFileName mirrors Rust Path::file_name.
func setupPathFileName(p string) (string, bool) {
	comps := setupPathComponents(p)
	if len(comps) == 0 {
		return "", false
	}
	last := comps[len(comps)-1]
	if last == "/" || last == "." || last == ".." {
		return "", false
	}
	if !utf8.ValidString(last) {
		return "", false
	}
	return last, true
}

// setupPathParent mirrors Rust Path::parent (returns the original prefix with
// trailing separators trimmed, "" for single relative components).
func setupPathParent(p string) (string, bool) {
	comps := setupPathComponents(p)
	if len(comps) == 0 {
		return "", false
	}
	last := comps[len(comps)-1]
	if last == "/" {
		return "", false
	}
	// Strip trailing separators and "." components from the raw string, then cut
	// the final component.
	trimmed := p
	for {
		t := strings.TrimRight(trimmed, "/")
		if strings.HasSuffix(t, "/.") {
			trimmed = t[:len(t)-1]
			continue
		}
		trimmed = t
		break
	}
	idx := strings.LastIndexByte(trimmed, '/')
	if idx < 0 {
		return "", true
	}
	parent := strings.TrimRight(trimmed[:idx], "/")
	if parent == "" && strings.HasPrefix(p, "/") {
		parent = "/"
	}
	return parent, true
}
