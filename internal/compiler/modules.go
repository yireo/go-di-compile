package compiler

import (
	"os/exec"
	"strings"

	"github.com/yireo/go-di-compile/internal/ojson"
)

// bootstrapPhpConstants bootstraps PHP extension/built-in constants into the const_map (TKT-054).
//
// PHP extension constants like `MCRYPT_BLOWFISH` or `MCRYPT_MODE_ECB` are
// never defined in any Magento PHP source file, so they never enter the
// source-scan const_map and get emitted verbatim (causing metadata mismatches).
//
// This function runs `php -r` once at startup with `get_defined_constants(true)`
// and collects all scalar constants as a baseline. Source-scan constants added
// later override these builtins on name collision.
func bootstrapPhpConstants(phpBin string, magentoRoot string) map[string]string {
	// Include vendor/autoload.php so that Composer-autoloaded constants (e.g. MCRYPT_BLOWFISH
	// defined by phpseclib/mcrypt_compat) are present before we call get_defined_constants().
	autoloader := modJoinPath(magentoRoot, "vendor/autoload.php")
	autoloadSnippet := ""
	if modPathExists(autoloader) {
		autoloadSnippet = "@require '" + strings.ReplaceAll(strings.ToValidUTF8(autoloader, "\uFFFD"), "'", `\'`) + "';"
	}
	collect := "$c=get_defined_constants(true);" +
		"$o=[];" +
		"foreach($c as $items){" +
		"  foreach($items as $k=>$v){" +
		"    if(is_scalar($v)) $o[$k]=(string)$v;" +
		"  }" +
		"}" +
		"echo json_encode($o);"
	script := autoloadSnippet + collect
	out, err := exec.Command(phpBin, "-r", script).Output()
	if err != nil {
		// Spawn failure or non-zero exit status.
		return map[string]string{}
	}
	parsed, err := ojson.Parse(out)
	if err != nil || parsed.Kind != ojson.Object {
		return map[string]string{}
	}
	result := make(map[string]string, len(parsed.Keys))
	for _, k := range parsed.Keys {
		s, ok := parsed.Fields[k].AsString()
		if !ok {
			// serde_json: any non-string value fails the whole map → default.
			return map[string]string{}
		}
		result[k] = s
	}
	return result
}

func loadModuleOrderFromConfigPhp(magentoRoot string) map[string]int {
	out := map[string]int{}
	configPhp := modJoinPath(magentoRoot, "app/etc/config.php")
	content, ok := modReadUtf8File(configPhp)
	if !ok {
		return out
	}

	inModules := false
	idx := 0
	for _, raw := range modRsLines(content) {
		line := strings.TrimSpace(raw)
		if !inModules {
			if strings.HasPrefix(line, "'modules'") || strings.HasPrefix(line, `"modules"`) {
				inModules = true
			}
			continue
		}
		if strings.HasPrefix(line, "),") || strings.HasPrefix(line, "]") || line == ")" || line == "]" {
			break
		}
		if !strings.Contains(line, "=>") {
			continue
		}
		quotePos := strings.IndexAny(line, `'"`)
		if quotePos < 0 {
			continue
		}
		quoteCh := line[quotePos : quotePos+1]
		rest := line[quotePos+1:]
		endRel := strings.Index(rest, quoteCh)
		if endRel < 0 {
			continue
		}
		module := rest[:endRel]
		if module == "" {
			continue
		}
		if _, dup := out[module]; dup {
			continue
		}
		// Config line format: 'ModuleName' => 1, or 'ModuleName' => 0,
		afterKey := rest[endRel+1:]
		enabled := true
		if parts := strings.Split(afterKey, "=>"); len(parts) > 1 {
			v := strings.TrimSpace(parts[1])
			v = strings.TrimRight(v, ", \n")
			enabled = strings.TrimSpace(v) != "0"
		}
		// TKT-048: Always increment idx for every module (enabled or disabled) so
		// that positional indices reflect true config.php insertion order.
		// Only enabled modules are inserted into the output map, but their index
		// must account for preceding disabled entries so that when two modules have
		// equal DI priority the module appearing later in config.php wins.
		currentIdx := idx
		idx++
		if !enabled {
			continue
		}
		out[module] = currentIdx
	}

	return out
}

// moduleRootFromDiXml returns the module root directory for a di.xml path by walking up to find the `etc` parent.
func moduleRootFromDiXml(diXml string) (string, bool) {
	// A di.xml path is either:
	//   <root>/etc/di.xml
	//   <root>/etc/<area>/di.xml
	// Walk up until we find a component named "etc" and return its parent.
	p, ok := modPathParent(diXml)
	if !ok {
		return "", false
	}
	for {
		name, ok := modPathFileName(p)
		if !ok {
			return "", false
		}
		if name == "etc" {
			return modPathParent(p)
		}
		p, ok = modPathParent(p)
		if !ok {
			return "", false
		}
	}
}

// excludedPackages lists vendor packages that must always be excluded from DI config regardless of
// whether they have a `registration.php`. These are test-only or dev-only
// frameworks that ship a di.xml but must never contribute to production DI.
//
// TKT-051: explicit denylist prevents accidental inclusion of testing frameworks
// that may have a `registration.php` but are not production Magento modules.
var excludedPackages = []string{"magento2-functional-testing-framework", "mftf"}

// filterEnabledDiXml filters a list of di.xml paths, dropping files from disabled modules.
//
// A di.xml is dropped when its module can be identified via `etc/module.xml`
// AND that module name is absent from `enabledModules` (which only contains
// enabled modules from `app/etc/config.php`).
//
// For vendor packages that have neither `etc/module.xml` nor `registration.php`,
// the file is dropped — these are utility/testing packages (e.g. functional-testing-framework)
// that are not Magento modules and should not contribute to production DI config.
//
// Files at `app/etc/di.xml` (no vendor module root) are always kept.
func filterEnabledDiXml(
	files []string,
	enabledModules map[string]int,
	magentoRoot string,
) []string {
	out := []string{}
	for _, path := range files {
		if filterEnabledDiXmlKeep(path, enabledModules, magentoRoot) {
			out = append(out, path)
		}
	}
	return out
}

func filterEnabledDiXmlKeep(path string, enabledModules map[string]int, magentoRoot string) bool {
	// TKT-051: Always exclude test-only packages by path denylist.
	pathStr := strings.ToValidUTF8(path, "\uFFFD")
	for _, pkg := range excludedPackages {
		if strings.Contains(pathStr, pkg) {
			return false
		}
	}

	moduleRoot, ok := moduleRootFromDiXml(path)
	if !ok {
		return true // can't determine module root → keep (e.g. app/etc/di.xml)
	}
	// Check if this is a vendor package with module identity.
	isVendor := isVendorPackageRoot(moduleRoot, magentoRoot)
	if name, ok := readModuleNameFromModuleXml(moduleRoot); ok {
		// Has module.xml — enabled check applies
		_, enabled := enabledModules[name]
		return enabled
	}
	if isVendor {
		// Vendor package with no module.xml — check for registration.php.
		// Packages without registration.php are not Magento modules (e.g. testing frameworks).
		return modPathExists(modJoinPath(moduleRoot, "registration.php"))
	}
	return true // non-vendor path with no module.xml → keep
}

func isVendorPackageRoot(moduleRoot string, magentoRoot string) bool {
	// Expected shape: <magento-root>/vendor/<vendor>/<package>
	if rel, ok := modStripPathPrefix(moduleRoot, magentoRoot); ok {
		return len(rel) >= 3 && rel[0] == "vendor"
	}

	// Fallback for unexpected path roots.
	parts := modPathComponents(moduleRoot)
	for i := 0; i+3 <= len(parts); i++ {
		if parts[i] == "vendor" {
			return true
		}
	}
	return false
}

func readModuleNameFromModuleXml(moduleRoot string) (string, bool) {
	moduleXml := modJoinPath(moduleRoot, "etc/module.xml")
	content, ok := modReadUtf8File(moduleXml)
	if !ok {
		return "", false
	}
	result, found := "", false
	qxReadEvents([]byte(content), func(ev qxEvent) bool {
		if (ev.kind == qxStart || ev.kind == qxEmpty) && localName(ev.name) == "module" {
			if name, ok := eventAttr(ev.raw, "name"); ok {
				normalized := strings.TrimSpace(name)
				if normalized != "" {
					result, found = normalized, true
					return false
				}
			}
		}
		return true
	})
	return result, found
}

// ---------------------------------------------------------------------------
// std::path helpers (Rust Path semantics, without lexical `..` cleaning)
// ---------------------------------------------------------------------------

func modReadUtf8File(path string) (string, bool) {
	b, ok := extReadUtf8File(path)
	return string(b), ok
}

func modPathExists(path string) bool { return extPathExists(path) }

func modRsLines(s string) []string { return extRsLines(s) }

// modJoinPath mirrors `Path::join`: an absolute `p` replaces the base;
// otherwise components are appended without lexical cleaning.
func modJoinPath(base, p string) string {
	if strings.HasPrefix(p, "/") || base == "" {
		return p
	}
	if strings.HasSuffix(base, "/") {
		return base + p
	}
	return base + "/" + p
}

// modPathComponents mirrors `Path::components()` as strings ("/" for RootDir,
// empty and interior "." components dropped).
func modPathComponents(p string) []string {
	var comps []string
	rest := p
	if strings.HasPrefix(p, "/") {
		comps = append(comps, "/")
		rest = strings.TrimLeft(p, "/")
	} else if p == "." || strings.HasPrefix(p, "./") {
		comps = append(comps, ".")
		rest = strings.TrimPrefix(p, ".")
	}
	for _, c := range strings.Split(rest, "/") {
		if c == "" || c == "." {
			continue
		}
		comps = append(comps, c)
	}
	return comps
}

// modStripPathPrefix mirrors `Path::strip_prefix` (component-wise) and
// returns the remaining components.
func modStripPathPrefix(p, prefix string) ([]string, bool) {
	pc := modPathComponents(p)
	bc := modPathComponents(prefix)
	if len(bc) > len(pc) {
		return nil, false
	}
	for i := range bc {
		if pc[i] != bc[i] {
			return nil, false
		}
	}
	return pc[len(bc):], true
}

// modPathParent mirrors `Path::parent`.
func modPathParent(p string) (string, bool) {
	comps := modPathComponents(p)
	if len(comps) == 0 {
		return "", false
	}
	if comps[len(comps)-1] == "/" {
		return "", false
	}
	parentComps := comps[:len(comps)-1]
	if len(parentComps) == 0 {
		return "", true
	}
	if parentComps[0] == "/" {
		return "/" + strings.Join(parentComps[1:], "/"), true
	}
	return strings.Join(parentComps, "/"), true
}

// modPathFileName mirrors `Path::file_name` + `to_str`.
func modPathFileName(p string) (string, bool) {
	comps := modPathComponents(p)
	if len(comps) == 0 {
		return "", false
	}
	last := comps[len(comps)-1]
	if last == "/" || last == "." || last == ".." {
		return "", false
	}
	return last, true
}
