// Package validator is the TKT-023 validator diff harness.
//
// Compares two generated directories (PHP ground truth vs Rust/Go output) and
// emits a ValidationResult describing all differences.
package validator

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/yireo/go-di-compile/internal/logx"
)

// ValidationResult is the result of comparing PHP ground truth vs generated output.
// All paths are relative to the compared roots.
type ValidationResult struct {
	// Files present in PHP output but missing from Rust output
	FilesOnlyInPhp []string
	// Files present in Rust output but not in PHP output
	FilesOnlyInRust []string
	// Files present in both but with different content
	FilesWithDiff []FileDiff
	// Files Rust couldn't generate
	ExtractionFailures []string
	// Rust metadata files that fail `php -n -l`
	MetadataSyntaxErrors []string
}

// IsClean reports whether no differences were found.
func (r *ValidationResult) IsClean() bool {
	return len(r.FilesOnlyInPhp) == 0 &&
		len(r.FilesOnlyInRust) == 0 &&
		len(r.FilesWithDiff) == 0 &&
		len(r.ExtractionFailures) == 0 &&
		len(r.MetadataSyntaxErrors) == 0
}

// Summary returns a human-readable summary.
func (r *ValidationResult) Summary() string {
	if r.IsClean() {
		return "✓ Clean: Rust output matches PHP ground truth."
	}
	var lines []string
	if len(r.FilesOnlyInPhp) > 0 {
		lines = append(lines, fmt.Sprintf("  Missing from Rust: %d files", len(r.FilesOnlyInPhp)))
	}
	if len(r.FilesOnlyInRust) > 0 {
		lines = append(lines, fmt.Sprintf("  Extra in Rust: %d files", len(r.FilesOnlyInRust)))
	}
	if len(r.FilesWithDiff) > 0 {
		lines = append(lines, fmt.Sprintf("  Content differs: %d files", len(r.FilesWithDiff)))
	}
	if len(r.ExtractionFailures) > 0 {
		lines = append(lines, fmt.Sprintf("  Extraction failures: %d files", len(r.ExtractionFailures)))
	}
	if len(r.MetadataSyntaxErrors) > 0 {
		lines = append(lines, fmt.Sprintf("  Metadata PHP syntax errors: %d files", len(r.MetadataSyntaxErrors)))
	}
	return strings.Join(lines, "\n")
}

// FileDiff describes a file present in both outputs with different content.
type FileDiff struct {
	Path       string
	PhpSha256  string
	RustSha256 string
	// First 50 lines of unified diff (line-level)
	UnifiedDiff string
}

// Validate compares phpGenerated vs rustGenerated directories recursively.
func Validate(phpGenerated, rustGenerated string) ValidationResult {
	var result ValidationResult

	phpFiles := collectRelativePaths(phpGenerated)
	rustFiles := collectRelativePaths(rustGenerated)

	phpSet := map[string]struct{}{}
	for _, p := range phpFiles {
		phpSet[p] = struct{}{}
	}
	rustSet := map[string]struct{}{}
	for _, p := range rustFiles {
		rustSet[p] = struct{}{}
	}

	for rel := range phpSet {
		if _, ok := rustSet[rel]; !ok {
			result.FilesOnlyInPhp = append(result.FilesOnlyInPhp, rel)
		}
	}
	for rel := range rustSet {
		if _, ok := phpSet[rel]; !ok {
			result.FilesOnlyInRust = append(result.FilesOnlyInRust, rel)
		}
	}

	// Compare shared files (sorted for deterministic ExtractionFailures order;
	// Rust iterates HashSet order here).
	var shared []string
	for rel := range phpSet {
		if _, ok := rustSet[rel]; ok {
			shared = append(shared, rel)
		}
	}
	sortPaths(shared)
	for _, rel := range shared {
		phpPath := filepath.Join(phpGenerated, rel)
		rustPath := filepath.Join(rustGenerated, rel)

		phpContent, err := os.ReadFile(phpPath)
		if err != nil {
			logx.Warnf("validator: cannot read %s: %v", phpPath, err)
			result.ExtractionFailures = append(result.ExtractionFailures, rel)
			continue
		}
		rustContent, err := os.ReadFile(rustPath)
		if err != nil {
			logx.Warnf("validator: cannot read %s: %v", rustPath, err)
			result.ExtractionFailures = append(result.ExtractionFailures, rel)
			continue
		}

		if !bytes.Equal(phpContent, rustContent) {
			result.FilesWithDiff = append(result.FilesWithDiff, FileDiff{
				Path:       rel,
				PhpSha256:  sha256Hex(phpContent),
				RustSha256: sha256Hex(rustContent),
				UnifiedDiff: unifiedDiffFirst50(
					strings.ToValidUTF8(string(phpContent), "\uFFFD"),
					strings.ToValidUTF8(string(rustContent), "\uFFFD"),
				),
			})
		}
	}

	sortPaths(result.FilesOnlyInPhp)
	sortPaths(result.FilesOnlyInRust)
	sort.SliceStable(result.FilesWithDiff, func(i, j int) bool {
		return comparePaths(result.FilesWithDiff[i].Path, result.FilesWithDiff[j].Path) < 0
	})
	result.MetadataSyntaxErrors = lintMetadataPhpFiles(rustGenerated)

	return result
}

func collectRelativePaths(root string) []string {
	var paths []string
	if _, err := os.Stat(root); err != nil {
		return paths
	}
	collectRecursive(root, root, &paths)
	return paths
}

func collectRecursive(root, current string, out *[]string) {
	entries, err := os.ReadDir(current)
	if err != nil {
		return
	}
	for _, entry := range entries {
		path := filepath.Join(current, entry.Name())
		st, err := os.Stat(path)
		if err != nil {
			continue
		}
		if st.IsDir() {
			collectRecursive(root, path, out)
		} else if st.Mode().IsRegular() {
			if rel, err := filepath.Rel(root, path); err == nil {
				*out = append(*out, rel)
			}
		}
	}
}

// sha256Hex is a simple FNV-like hex digest for diff identification (not crypto-grade),
// kept identical to the Rust implementation (which avoided the sha2 crate).
func sha256Hex(data []byte) string {
	var hash uint64 = 0xcbf29ce484222325
	for _, b := range data {
		hash ^= uint64(b)
		hash *= 0x100000001b3
	}
	return fmt.Sprintf("%016x", hash)
}

// rustLines mirrors Rust's str::lines(): split on '\n', strip a trailing '\r'
// from each line, and no trailing empty line for a final newline.
func rustLines(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, "\n")
	if parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	for i, p := range parts {
		parts[i] = strings.TrimSuffix(p, "\r")
	}
	return parts
}

func unifiedDiffFirst50(php, rust string) string {
	phpLines := rustLines(php)
	rustLinesV := rustLines(rust)

	var out []string
	i, j, count := 0, 0, 0

	for count < 50 && (i < len(phpLines) || j < len(rustLinesV)) {
		haveA := i < len(phpLines)
		haveB := j < len(rustLinesV)
		switch {
		case haveA && haveB && phpLines[i] == rustLinesV[j]:
			i++
			j++
		case haveA:
			out = append(out, "-"+phpLines[i])
			i++
			count++
		case haveB:
			out = append(out, "+"+rustLinesV[j])
			j++
			count++
		}
	}

	return strings.Join(out, "\n")
}

// rustExtension mirrors Rust's Path::extension().
func rustExtension(p string) string {
	name := filepath.Base(p)
	if name == ".." {
		return ""
	}
	idx := strings.LastIndexByte(name, '.')
	if idx <= 0 {
		return ""
	}
	return name[idx+1:]
}

func lintMetadataPhpFiles(rustGenerated string) []string {
	metadataRoot := filepath.Join(rustGenerated, "metadata")
	if st, err := os.Stat(metadataRoot); err != nil || !st.IsDir() {
		return []string{}
	}

	if !isPhpCliAvailable() {
		logx.Warnf("validator: php CLI not found; skipping metadata syntax lint")
		return []string{}
	}

	errs := []string{}
	for _, rel := range collectRelativePaths(metadataRoot) {
		if rustExtension(rel) != "php" {
			continue
		}
		abs := filepath.Join(metadataRoot, rel)
		cmd := exec.Command("php", "-n", "-l", abs)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		err := cmd.Run()
		if err != nil {
			if _, ok := err.(*exec.ExitError); !ok {
				logx.Warnf("validator: failed to run php lint for %s: %v", abs, err)
				return []string{}
			}
			logx.Warnf("validator: php lint failed for %s: %s", abs, strings.TrimSpace(stderr.String()))
			errs = append(errs, filepath.Join("metadata", rel))
		}
	}
	sortPaths(errs)
	return errs
}

func isPhpCliAvailable() bool {
	return exec.Command("php", "-n", "-v").Run() == nil
}

func sortPaths(paths []string) {
	sort.SliceStable(paths, func(i, j int) bool { return comparePaths(paths[i], paths[j]) < 0 })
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
