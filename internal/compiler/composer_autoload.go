package compiler

import (
	"os"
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
