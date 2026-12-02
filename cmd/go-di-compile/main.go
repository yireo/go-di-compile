// Command go-di-compile is a fast replacement for `bin/magento setup:di:compile`.
package main

import (
	"flag"
	"fmt"
	"os"
	"runtime/debug"
	"runtime/pprof"
	"strconv"

	"github.com/yireo/go-di-compile/internal/compiler"
)

// Version is set at build time via -ldflags "-X main.Version=...".
var Version = "dev"

func main() {
	var a compiler.Args
	fs := flag.NewFlagSet("go-di-compile", flag.ExitOnError)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "go-di-compile %s\nFast Go replacement for bin/magento setup:di:compile\n\nUsage:\n  go-di-compile [options]\n\nOptions:\n", Version)
		fs.PrintDefaults()
	}
	fs.StringVar(&a.MagentoRoot, "magento-root", ".", "Magento root directory")
	fs.IntVar(&a.Jobs, "jobs", 0, "Number of parallel jobs (default: number of CPUs)")
	fs.IntVar(&a.Jobs, "j", 0, "Shorthand for --jobs")
	fs.StringVar(&a.FallbackPhp, "fallback-php", "php", "Path to PHP binary for fallback parsing and reflection")
	fs.BoolVar(&a.Validate, "validate", false, "Validate output against PHP ground truth")
	fs.StringVar(&a.PhpGenerated, "php-generated", "", "PHP ground-truth generated dir (used with --validate)")
	fs.StringVar(&a.Output, "output", "", "Output directory (default: <magento-root>/generated)")
	fs.BoolVar(&a.Incremental, "incremental", false, "Enable incremental compilation (skip unchanged files)")
	fs.BoolVar(&a.DryRun, "dry-run", false, "Dry run — do not write output files")
	fs.BoolVar(&a.Verbose, "verbose", false, "Verbose logging")
	fs.BoolVar(&a.Verbose, "v", false, "Shorthand for --verbose")
	fs.BoolVar(&a.CompareArchive, "compare-archive", false, "Compare output against archive baseline (_code/_metadata) after generation")
	fs.StringVar(&a.ArchiveRoot, "archive-root", "", "Archive root containing _code and _metadata (default: <magento-root>/generated)")
	fs.StringVar(&a.CompareReportDir, "compare-report-dir", "", "Where to write archive diff reports (default: <output>/diff)")
	fs.BoolVar(&a.CompareFailOnDiff, "compare-fail-on-diff", false, "Exit with code 1 when archive comparison has differences")
	fs.BoolVar(&a.IgnoreConstructorIntegrity, "ignore-constructor-integrity", false, "Continue when Magento-style constructor integrity validation fails")
	fs.BoolVar(&a.LegacyDiscovery, "legacy-discovery", false, "Find modules by scanning for registration.php instead of asking Magento's ComponentRegistrar")
	fs.BoolVar(&a.Prune, "prune", false, "Delete files under generated/code that this run did not generate")
	fs.BoolVar(&a.Strict, "strict", false, "Fail on problems that bin/magento setup:di:compile would reject, instead of warning")
	fs.BoolVar(&a.AllowDuplicateTypes, "allow-duplicate-types", envBool("GO_DI_COMPILE_ALLOW_DUPLICATE_TYPES"), "With --strict, accept di.xml files that declare the same <type> twice (default from GO_DI_COMPILE_ALLOW_DUPLICATE_TYPES)")
	cpuProfile := fs.String("cpuprofile", "", "Write a Go CPU profile to this file")
	showVersion := fs.Bool("version", false, "Print version and exit")
	fs.BoolVar(showVersion, "V", false, "Shorthand for --version")
	_ = fs.Parse(os.Args[1:])

	if *showVersion {
		fmt.Printf("go-di-compile %s\n", Version)
		return
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "unexpected argument: %s\n", fs.Arg(0))
		fs.Usage()
		os.Exit(2)
	}

	// The compiler allocates a large, mostly long-lived heap in a few seconds;
	// collecting less often trades ~150MB of peak memory for ~10% runtime.
	// An explicit GOGC environment variable still wins.
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(300)
	}
	// The higher GOGC lets the heap grow further, so keep it under a container
	// memory limit. An explicit GOMEMLIMIT environment variable still wins.
	if os.Getenv("GOMEMLIMIT") == "" {
		if limit, ok := cgroupMemoryLimit(cgroupMemoryLimitFiles); ok {
			debug.SetMemoryLimit(softMemoryLimit(limit))
		}
	}

	stopProfile := func() {}
	if *cpuProfile != "" {
		f, err := os.Create(*cpuProfile)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: cannot create CPU profile: %v\n", err)
			os.Exit(1)
		}
		if err := pprof.StartCPUProfile(f); err != nil {
			fmt.Fprintf(os.Stderr, "error: cannot start CPU profile: %v\n", err)
			os.Exit(1)
		}
		stopProfile = func() {
			pprof.StopCPUProfile()
			_ = f.Close()
		}
	}

	code := compiler.Run(a)
	// os.Exit skips deferred calls, so the profile is flushed explicitly.
	stopProfile()
	os.Exit(code)
}

func envBool(name string) bool {
	v, err := strconv.ParseBool(os.Getenv(name))
	return err == nil && v
}
