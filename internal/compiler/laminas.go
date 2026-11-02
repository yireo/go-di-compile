package compiler

import (
	"bytes"
	"path/filepath"

	"github.com/yireo/go-di-compile/internal/fsutil"
)

// laminasUsesCompactReturnTypes reports whether the installed laminas-code
// renders return types as "): type" (newer releases) instead of ") : type".
// Magento's interceptor and proxy generators inherit that formatting, so the
// installed library is checked directly rather than guessing from versions.
func laminasUsesCompactReturnTypes(magentoRoot string) bool {
	src, err := fsutil.ReadFile(filepath.Join(magentoRoot, "vendor/laminas/laminas-code/src/Generator/MethodGenerator.php"))
	if err != nil {
		return false
	}
	return bytes.Contains(src, []byte(`$output .= ': ' . $this->returnType`))
}
