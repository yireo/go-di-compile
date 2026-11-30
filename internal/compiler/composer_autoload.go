package compiler

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/yireo/go-di-compile/internal/dixml"
	"github.com/yireo/go-di-compile/internal/ojson"
)

// ComposerAutoloadPrefix is one `(prefix, dirs)` autoload entry.
type ComposerAutoloadPrefix struct {
	Prefix string
	Dirs   []string
}

type ComposerAutoloadIndex struct {
	Psr4Prefixes []ComposerAutoloadPrefix
	Psr0Prefixes []ComposerAutoloadPrefix
}

// composerAutoloadIndexFromMagentoRoot ports `ComposerAutoloadIndex::from_magento_root`;
// nil means None.
func composerAutoloadIndexFromMagentoRoot(magentoRoot string) *ComposerAutoloadIndex {
	installedJsonPath := modJoinPath(magentoRoot, "vendor/composer/installed.json")
	installedJson, ok := extReadUtf8File(installedJsonPath)
	if !ok {
		return nil
	}
	parsed, err := ojson.Parse(installedJson)
	if err != nil {
		return nil
	}

	var packages []*ojson.Value
	if p := parsed.Get("packages"); p != nil && p.Kind == ojson.Array {
		packages = p.Arr
	} else if parsed.Kind == ojson.Array {
		packages = parsed.Arr
	} else {
		return nil
	}

	baseDir, ok := modPathParent(installedJsonPath)
	if !ok {
		return nil
	}
	index := &ComposerAutoloadIndex{}

	for _, pkg := range packages {
		installPath, _ := pkg.Get("install-path").AsString()
		if installPath == "" {
			continue
		}
		packageRoot := modJoinPath(baseDir, installPath)
		autoload := pkg.Get("autoload")
		if autoload == nil || autoload.Kind != ojson.Object {
			continue
		}

		if psr4 := autoload.Get("psr-4"); psr4 != nil {
			pushAutoloadMap(psr4, packageRoot, &index.Psr4Prefixes)
		}
		if psr0 := autoload.Get("psr-0"); psr0 != nil {
			pushAutoloadMap(psr0, packageRoot, &index.Psr0Prefixes)
		}
	}

	index.Psr4Prefixes = mergeSharedPrefixes(index.Psr4Prefixes, autoloadPsr4DirOrder(magentoRoot))

	// Longest prefix first for deterministic matching.
	byLenThenName := func(s []ComposerAutoloadPrefix) func(i, j int) bool {
		return func(i, j int) bool {
			if len(s[i].Prefix) != len(s[j].Prefix) {
				return len(s[i].Prefix) > len(s[j].Prefix)
			}
			return s[i].Prefix < s[j].Prefix
		}
	}
	sort.SliceStable(index.Psr4Prefixes, byLenThenName(index.Psr4Prefixes))
	sort.SliceStable(index.Psr0Prefixes, byLenThenName(index.Psr0Prefixes))

	return index
}

var (
	autoloadPsr4LineRe = regexp.MustCompile(`^\s*'((?:[^'\\]|\\.)*)'\s*=>\s*array\((.*)\),?\s*$`)
	autoloadPsr4DirRe  = regexp.MustCompile(`\$(vendorDir|baseDir)\s*\.\s*'((?:[^'\\]|\\.)*)'`)
)

// autoloadPsr4DirOrder reads vendor/composer/autoload_psr4.php and returns, per
// prefix, the rank of each (cleaned) directory. Composer lists the directories
// of a shared prefix root first, then dependents, then their dependencies, and
// the PHP class loader takes the first directory with a matching file.
func autoloadPsr4DirOrder(magentoRoot string) map[string]map[string]int {
	content, ok := extReadUtf8File(modJoinPath(magentoRoot, "vendor/composer/autoload_psr4.php"))
	if !ok {
		return nil
	}

	unescape := strings.NewReplacer(`\\`, `\`, `\'`, `'`)
	bases := map[string]string{
		"vendorDir": modJoinPath(magentoRoot, "vendor"),
		"baseDir":   magentoRoot,
	}
	order := map[string]map[string]int{}
	for _, line := range strings.Split(string(content), "\n") {
		m := autoloadPsr4LineRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		prefix := strings.TrimLeft(unescape.Replace(m[1]), `\`)
		ranks := map[string]int{}
		for i, dir := range autoloadPsr4DirRe.FindAllStringSubmatch(m[2], -1) {
			ranks[filepath.Clean(bases[dir[1]]+unescape.Replace(dir[2]))] = i
		}
		order[prefix] = ranks
	}

	return order
}

// mergeSharedPrefixes merges entries of the same prefix (one per package) into
// one entry, with the directories in the order of autoload_psr4.php. Without
// that order, the directories keep the installed.json order.
func mergeSharedPrefixes(entries []ComposerAutoloadPrefix, order map[string]map[string]int) []ComposerAutoloadPrefix {
	merged := make([]ComposerAutoloadPrefix, 0, len(entries))
	positions := map[string]int{}
	for _, entry := range entries {
		if pos, ok := positions[entry.Prefix]; ok {
			merged[pos].Dirs = append(merged[pos].Dirs, entry.Dirs...)
			continue
		}
		positions[entry.Prefix] = len(merged)
		merged = append(merged, ComposerAutoloadPrefix{Prefix: entry.Prefix, Dirs: append([]string(nil), entry.Dirs...)})
	}

	for i := range merged {
		ranks, ok := order[merged[i].Prefix]
		if !ok || len(merged[i].Dirs) < 2 {
			continue
		}
		rank := func(dir string) int {
			if r, ok := ranks[filepath.Clean(dir)]; ok {
				return r
			}
			return len(ranks)
		}
		dirs := merged[i].Dirs
		sort.SliceStable(dirs, func(a, b int) bool { return rank(dirs[a]) < rank(dirs[b]) })
	}

	return merged
}

func (c *ComposerAutoloadIndex) isLoadable(fqcn string) bool {
	_, ok := c.resolveClassPath(fqcn)
	return ok
}

func composerIsFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}

func (c *ComposerAutoloadIndex) resolveClassPath(fqcn string) (string, bool) {
	if c == nil {
		return "", false
	}
	fqcn = strings.TrimLeft(strings.TrimSpace(fqcn), `\`)
	if fqcn == "" {
		return "", false
	}

	// PSR-4
	for _, e := range c.Psr4Prefixes {
		relative, ok := strings.CutPrefix(fqcn, e.Prefix)
		if !ok || relative == "" {
			continue
		}
		relPath := strings.ReplaceAll(relative, `\`, "/")
		for _, dir := range e.Dirs {
			candidate := modJoinPath(dir, relPath+".php")
			if composerIsFile(candidate) {
				return candidate, true
			}
		}
	}

	// PSR-0
	for _, e := range c.Psr0Prefixes {
		relative, ok := strings.CutPrefix(fqcn, e.Prefix)
		if !ok || relative == "" {
			continue
		}
		relPath := strings.NewReplacer(`\`, "/", "_", "/").Replace(relative)
		for _, dir := range e.Dirs {
			candidate := modJoinPath(dir, relPath+".php")
			if composerIsFile(candidate) {
				return candidate, true
			}
		}
	}

	return "", false
}

func pushAutoloadMap(
	autoloadValue *ojson.Value,
	packageRoot string,
	out *[]ComposerAutoloadPrefix,
) {
	if autoloadValue == nil || autoloadValue.Kind != ojson.Object {
		return
	}

	for _, rawPrefix := range autoloadValue.Keys {
		locations := autoloadValue.Fields[rawPrefix]
		prefix := strings.TrimLeft(strings.TrimSpace(rawPrefix), `\`)

		var dirs []string
		switch locations.Kind {
		case ojson.String:
			dirs = []string{modJoinPath(packageRoot, locations.Str)}
		case ojson.Array:
			for _, item := range locations.Arr {
				if s, ok := item.AsString(); ok {
					dirs = append(dirs, modJoinPath(packageRoot, s))
				}
			}
		}

		if len(dirs) != 0 {
			*out = append(*out, ComposerAutoloadPrefix{Prefix: prefix, Dirs: dirs})
		}
	}
}

func collectProxyTargetsFromDiConfigs(diConfigs []*dixml.DiConfig) map[string]struct{} {
	targets := map[string]struct{}{}
	for _, cfg := range diConfigs {
		for _, proxyFqcn := range cfg.Preferences {
			maybePushProxyTarget(proxyFqcn, targets)
		}
		for _, vt := range cfg.VirtualTypes {
			maybePushProxyTarget(vt.TypeName, targets)
		}
		for _, tc := range cfg.TypeConfigs {
			if tc != nil {
				collectProxyTargetsFromArgs(tc.Arguments, targets)
			}
		}
	}
	return targets
}

func collectProxyTargetsFromArgs(args []dixml.Argument, out map[string]struct{}) {
	for i := range args {
		switch args[i].Kind {
		case dixml.ArgObject:
			maybePushProxyTarget(args[i].Value, out)
		case dixml.ArgArray:
			collectProxyTargetsFromArgs(args[i].Items, out)
		}
	}
}

func maybePushProxyTarget(candidate string, out map[string]struct{}) {
	candidate = strings.TrimLeft(strings.TrimSpace(candidate), `\`)
	if target, ok := strings.CutSuffix(candidate, `\Proxy`); ok {
		if target != "" {
			out[target] = struct{}{}
		}
	}
}
