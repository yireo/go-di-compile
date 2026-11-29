// TKT-033: app_action_list.php generation.

package codegen

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"

	"github.com/yireo/go-di-compile/internal/phpextract"
)

// GenerateAppActionListPhp builds and serializes Magento's `app_action_list.php` metadata map.
//
// Keys are lower-cased FQCNs for classes in a `\Controller\` namespace segment.
func GenerateAppActionListPhp(classMap map[string]*phpextract.ClassInfo) string {
	entries := collectActionEntries(classMap)
	return SerializeAppActionListPhp(entries)
}

// ActionModule is an enabled module with its registered directory.
type ActionModule struct {
	Name string
	Path string
}

// GenerateModuleAppActionListPhp builds `app_action_list.php` the way PHP's
// AppActionListGenerator does via Module\Dir\Reader::getActionFiles(): every
// file below `<module>/Controller` of an enabled module is an action, named
// after the module, not after the scanned classes. So DiCompileCommand's
// `/Test` exclusions (which drop e.g. a fixture module living below another
// module's Test directory) do not apply.
func GenerateModuleAppActionListPhp(modules []ActionModule) string {
	return SerializeAppActionListPhp(CollectModuleActions(modules))
}

// CollectModuleActions mirrors Module\Dir\Reader::getActionFiles().
func CollectModuleActions(modules []ActionModule) map[string]string {
	out := map[string]string{}
	for _, module := range modules {
		actionDir := filepath.Join(module.Path, "Controller")
		root, err := filepath.EvalSymlinks(actionDir)
		if err != nil {
			continue
		}
		namespace := strings.ReplaceAll(module.Name, "_", "\\")
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			rel, relErr := filepath.Rel(root, path)
			if relErr != nil {
				return nil
			}
			actionName := "\\" + strings.ReplaceAll(filepath.ToSlash(rel), "/", "\\")
			if len(actionName) <= 4 {
				actionName = ""
			} else {
				actionName = actionName[:len(actionName)-4]
			}
			action := namespace + "\\Controller" + actionName
			out[asciiLower(action)] = action
			return nil
		})
	}
	return out
}

func collectActionEntries(classMap map[string]*phpextract.ClassInfo) map[string]string {
	out := map[string]string{}
	// Iterate in sorted key order so that, should two FQCNs share a lowercase
	// key, the winner is deterministic (Rust used FxHashMap value order).
	keys := make([]string, 0, len(classMap))
	for k := range classMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		info := classMap[k]
		fqcn := info.Fqcn
		if !strings.Contains(asciiLower(fqcn), "\\controller\\") {
			continue
		}
		if !isControllerFilePath(info.Path) {
			continue
		}
		if isFrameworkLibraryClass(info.Path) {
			continue
		}
		out[asciiLower(fqcn)] = fqcn
	}
	return out
}

func isControllerFilePath(path string) bool {
	for _, component := range strings.Split(path, "/") {
		if asciiEqualFold(component, "Controller") {
			return true
		}
	}
	return false
}

func isFrameworkLibraryClass(path string) bool {
	normalized := strings.ReplaceAll(path, "\\", "/")
	return strings.Contains(normalized, "/vendor/magento/framework/")
}

// SerializeAppActionListPhp serializes entries (lowercase FQCN → FQCN), sorted by key.
func SerializeAppActionListPhp(entries map[string]string) string {
	var out strings.Builder
	out.WriteString("<?php return array (\n")
	keys := make([]string, 0, len(entries))
	for k := range entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		fmt.Fprintf(&out, "  '%s' => '%s',\n", EscapePhp(key), EscapePhp(entries[key]))
	}
	out.WriteString(");\n")
	return out.String()
}

// asciiLower mirrors Rust `str::to_ascii_lowercase` (non-ASCII bytes untouched).
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

// asciiEqualFold mirrors Rust `str::eq_ignore_ascii_case`.
func asciiEqualFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	return asciiLower(a) == asciiLower(b)
}
