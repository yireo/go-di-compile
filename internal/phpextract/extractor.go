package phpextract

import (
	"fmt"

	"github.com/yireo/go-di-compile/internal/logx"
)

// ExtractFile tries Tier 1 (lexer) → Tier 3 (PHP shell) extraction.
//
// The Rust implementation tries Tier 2 (tree-sitter) between Tier 1 and
// Tier 3; tree-sitter is intentionally not ported, so Tier 1 failures go
// straight to the PHP fallback.
func ExtractFile(path string) ExtractResult {
	info, err := LexerExtract(path)
	if err == nil {
		return ExtractResult{Status: ExtractOK, Info: info}
	}
	switch err.Kind {
	case LexIO:
		return ExtractResult{Status: ExtractPhpFallbackFailed, Err: fmt.Sprintf("IO: %v", err.IOErr)}
	case LexUnsupported:
		switch err.Reason {
		case "no_class", "enum", "anonymous_class":
			return ExtractResult{Status: ExtractNoClass}
		}
	}
	logx.Debugf("Tier1 failed for %s: %s — trying PHP shell fallback", path, err.Error())
	return ExtractTier3(path)
}
