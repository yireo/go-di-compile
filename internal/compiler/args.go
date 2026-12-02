// Package compiler orchestrates a full DI compile (port of the Rust cli crate).
package compiler

// Args mirrors the Rust CLI arguments.
type Args struct {
	// Magento root directory
	MagentoRoot string
	// Number of parallel jobs (0 = number of CPUs)
	Jobs int
	// Path to PHP binary for fallback and reflection workers
	FallbackPhp string
	// Validate output against PHP ground truth
	Validate bool
	// PHP ground-truth generated dir (used with Validate); empty = unset
	PhpGenerated string
	// Output directory (default: <magento-root>/generated); empty = unset
	Output string
	// Enable incremental compilation (skip unchanged files)
	Incremental bool
	// Dry run — do not write output files
	DryRun bool
	// Verbose logging
	Verbose bool
	// Compare output against archive baseline (_code/_metadata) after generation
	CompareArchive bool
	// Archive root containing _code and _metadata (default: <magento-root>/generated); empty = unset
	ArchiveRoot string
	// Where to write archive diff reports (default: <output>/diff); empty = unset
	CompareReportDir string
	// Exit with code 1 when archive comparison has differences
	CompareFailOnDiff bool
	// Continue when Magento-style constructor integrity validation fails
	IgnoreConstructorIntegrity bool
	// Discover modules from the filesystem (registration.php heuristics)
	// instead of asking Magento's ComponentRegistrar
	LegacyDiscovery bool
	// Delete files under generated/code that this run did not generate
	Prune bool
	// Fail on problems that setup:di:compile would reject instead of warning
	Strict bool
	// With Strict, accept di.xml files that declare the same <type> twice
	AllowDuplicateTypes bool
}
