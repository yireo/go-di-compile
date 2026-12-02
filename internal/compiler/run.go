// TKT-024/025/026: go-di-compile orchestration.
//
// Phases:
//  1. Walk all PHP files (parallel — TKT-025)
//  2. Extract ClassInfo (lexer → PHP shell fallback)
//  3. Parse + merge all di.xml files
//  4. Detect interceptors / factories / proxies
//  5. Resolve constructor arguments
//  6. Generate PHP code files (interceptors, factories, proxies)
//  7. Generate metadata files (area configs, interception.php)
//  8. Incremental writes (skip unchanged — TKT-022/026)

package compiler

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yireo/go-di-compile/internal/codegen"
	"github.com/yireo/go-di-compile/internal/dixml"
	"github.com/yireo/go-di-compile/internal/logx"
	"github.com/yireo/go-di-compile/internal/par"
	"github.com/yireo/go-di-compile/internal/phpextract"
	"github.com/yireo/go-di-compile/internal/phpworker"
	"github.com/yireo/go-di-compile/internal/resolver"
	"github.com/yireo/go-di-compile/internal/validator"
)

// pluginScopes lists the scopes for which plugin-list metadata files are written.
var pluginScopes = []string{
	"global",
	"adminhtml",
	"crontab",
	"frontend",
	"graphql",
	"webapi_rest",
	"webapi_soap",
}

// runCanonicalize mirrors Path::canonicalize().unwrap_or(original).
func runCanonicalize(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return p
	}
	return resolved
}

type diPathConfig struct {
	path string
	cfg  *dixml.DiConfig
}

// Run executes a full DI compile and returns the process exit code.
func Run(a Args) int {
	logx.SetVerbose(a.Verbose)
	if a.FallbackPhp == "" {
		a.FallbackPhp = "php"
	}

	// Wire --fallback-php to the env var that Tier 3 reads.
	if a.FallbackPhp != "php" {
		_ = os.Setenv("FAST_DI_PHP", a.FallbackPhp)
	}

	// Validate requires --php-generated
	if a.Validate && a.PhpGenerated == "" {
		fmt.Fprintln(os.Stderr, "error: --validate requires --php-generated <dir>")
		return 2
	}

	// Configure worker pool size
	if a.Jobs > 0 {
		par.SetJobs(a.Jobs)
	}

	magentoRoot := runCanonicalize(a.MagentoRoot)
	phpextract.SetAutoloadFile(filepath.Join(magentoRoot, "vendor/autoload.php"))
	generatedRoot := a.Output
	if generatedRoot == "" {
		generatedRoot = filepath.Join(magentoRoot, "generated")
	}
	codeRoot := filepath.Join(generatedRoot, "code")
	metadataRoot := filepath.Join(generatedRoot, "metadata")

	// Initialise the persistent PHP worker pool (one autoload per worker process).
	workerScriptPath, err := phpworker.Init(a.FallbackPhp, magentoRoot)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	defer func() {
		phpworker.Shutdown()
		// Clean up the temp PHP worker script.
		_ = os.Remove(workerScriptPath)
	}()

	logx.Infof("go-di-compile starting\n  magento_root: %s\n  output:       %s", magentoRoot, generatedRoot)
	totalStarted := time.Now()

	// One-off PHP lookups that only depend on the Magento root run in the
	// background while the filesystem work starts.
	var components *componentLookup
	if !a.LegacyDiscovery {
		components = startComponentLookup(magentoRoot, a.FallbackPhp)
	}
	phpConstants := startPhpConstantsLookup(a.FallbackPhp, magentoRoot)
	// With --incremental the run may end right after the fingerprint check,
	// so the workers are only started once a compile is certain.
	prewarmWorkers := func() {
		if pool := phpworker.Global(); pool != nil {
			pool.Prewarm(par.Jobs())
		}
	}
	if !a.Incremental {
		prewarmWorkers()
	}

	// Incremental cache
	cachePath := filepath.Join(generatedRoot, ".di-compiler-cache.json")
	var cache *IncrementalCache
	if a.Incremental {
		cache = loadIncrementalCache(cachePath)
	} else {
		cache = newIncrementalCache()
	}

	// -----------------------------------------------------------------------
	// Phase 1 + 2: Walk PHP files + extract ClassInfo (parallel)
	// -----------------------------------------------------------------------
	phase12Started := time.Now()
	comps, compsOK := components.wait()
	if compsOK && (comps.Statuses == nil || len(comps.EnabledModules()) == 0) {
		logx.Warnf("Could not read enabled modules from the deployment config; falling back to filesystem module discovery")
		compsOK = false
	}
	if !compsOK {
		comps = nil
	}
	var modulePaths, phpFiles []string
	var enabledModules map[string]int
	if comps != nil {
		modulePaths = comps.ScanRoots()
		phpFiles = phpextract.WalkMagentoPhpFiles(modulePaths, comps.ExcludeMatcher())
		enabledModules = comps.ModuleOrder()
		logx.Infof("Found %d PHP files in %d enabled modules, %d libraries and setup",
			len(phpFiles), len(comps.EnabledModules()), len(comps.Libraries))
	} else {
		if !a.LegacyDiscovery {
			logx.Warnf("Magento ComponentRegistrar lookup failed; using filesystem module discovery")
		}
		modulePaths = phpextract.ReadModulePaths(magentoRoot)
		phpFiles = phpextract.WalkPhpFiles(modulePaths)
		enabledModules = loadModuleOrderFromConfigPhp(magentoRoot)
		logx.Infof("Found %d PHP files", len(phpFiles))
	}
	appActionList := moduleAppActionList(comps)

	// --incremental: skip the whole compile when no input or output changed.
	runFpEligible := a.Incremental && !a.DryRun && !a.CompareArchive && !a.Validate
	var runInputsFp string
	if runFpEligible {
		allDi := dixml.FindAllDiXmlFiles(magentoRoot, enabledModules)
		extFiles := findExtensionAttributesFiles(magentoRoot, extensionAttrRoots(comps, modulePaths), enabledModules)
		runInputsFp = computeRunInputsFp(runInputs{
			args:        a,
			magentoRoot: magentoRoot,
			comps:       comps,
			phpFiles:    phpFiles,
			configFiles: collectRunConfigFiles(allDi, extFiles, modulePaths),
			actionList:  appActionList,
		})
		if prev, ok := loadRunFingerprint(generatedRoot); ok &&
			prev.inputs == runInputsFp &&
			prev.outputs == computeRunOutputsFp(codeRoot, metadataRoot) {
			logx.Infof("No input or output changes since the last run; nothing to do")
			logPhaseElapsed("Total", totalStarted)
			return 0
		}
		removeRunFingerprint(generatedRoot)
	}
	if a.Incremental {
		prewarmWorkers()
	}

	composerAutoload := composerAutoloadIndexFromMagentoRoot(magentoRoot)
	classMap, fallbacks, failures, extractionIssues := extractClassMap(phpFiles, composerAutoload)
	logx.Infof("Extracted %d classes  (%d fallbacks, %d failures)", len(classMap), fallbacks, failures)

	if code, ok := checkConstructorIntegrity(classMap, a.IgnoreConstructorIntegrity); !ok {
		return code
	}
	logPhaseElapsed("Phase 1+2", phase12Started)

	// -----------------------------------------------------------------------
	// Phase 3a: Parse + merge global di.xml files (for per-area metadata)
	// -----------------------------------------------------------------------
	phase3aStarted := time.Now()
	diXmlFiles := filterEnabledDiXml(
		dixml.FindDiXmlFiles(magentoRoot, enabledModules),
		enabledModules,
		magentoRoot,
	)
	logx.Infof("Found %d di.xml files (global)", len(diXmlFiles))

	pb := progressBar(uint64(len(diXmlFiles)), "Parsing di.xml (global)")
	// Parse with path retained so we can split primary (app/etc/di.xml) from modules.
	// NOTE: di.xml files must always be parsed — skipping unchanged files would drop
	// them from the merge entirely, producing an incomplete di_config (correctness bug).
	globalDiPathConfigs := par.FilterMap(diXmlFiles, func(path string) (diPathConfig, bool) {
		cfg, err := dixml.ParseDiXml(path)
		pb.inc(1)
		if err != nil {
			logx.Warnf("di.xml parse error %s: %v", path, err)
			return diPathConfig{}, false
		}
		return diPathConfig{path: path, cfg: cfg}, true
	})
	pb.finishWithMessage("done")

	// Two-phase merge replicating PHP's Config::_mergeConfiguration behaviour:
	//   Phase 1: deep-merge all module di.xml files together (items accumulate by name)
	//   Phase 2: apply merged module result on app/etc/di.xml with shallow arg replacement
	//            (PHP uses array_replace at argument-name level, not item-level deep merge)
	appEtcDiPath := filepath.Clean(filepath.Join(magentoRoot, "app/etc/di.xml"))
	var primaryConfigs, moduleConfigs []*dixml.DiConfig
	for _, pc := range globalDiPathConfigs {
		if filepath.Clean(pc.path) == appEtcDiPath {
			primaryConfigs = append(primaryConfigs, pc.cfg)
		} else {
			moduleConfigs = append(moduleConfigs, pc.cfg)
		}
	}
	primaryBase := dixml.MergeConfigs(primaryConfigs)
	moduleMerged := dixml.MergeConfigs(moduleConfigs)
	diConfig := dixml.ApplyModuleConfigOnPrimary(primaryBase, moduleMerged)

	// Flat []*DiConfig (without path) for detection purposes (plugins/types, not arg values).
	globalDiConfigs := make([]*dixml.DiConfig, 0, len(globalDiPathConfigs))
	for _, pc := range globalDiPathConfigs {
		globalDiConfigs = append(globalDiConfigs, pc.cfg)
	}
	// Set for O(1) membership tests — used in Phase 3b and Phase 7 filters.
	diXmlFilesSet := make(map[string]struct{}, len(diXmlFiles))
	for _, p := range diXmlFiles {
		diXmlFilesSet[p] = struct{}{}
	}
	logPhaseElapsed("Phase 3a", phase3aStarted)

	// -----------------------------------------------------------------------
	// Phase 3b: Parse + merge ALL di.xml files (all areas) for detection
	//
	// Interceptor/factory/proxy detection must consider plugins registered in
	// area-specific di.xml files (e.g. etc/adminhtml/di.xml), not just global.
	// -----------------------------------------------------------------------
	phase3bStarted := time.Now()
	allDiXmlFiles := filterEnabledDiXml(
		dixml.FindAllDiXmlFiles(magentoRoot, enabledModules),
		enabledModules,
		magentoRoot,
	)
	logx.Infof("Found %d di.xml files (all areas)", len(allDiXmlFiles))

	// Only parse files not already in the global set
	extraDiFiles := make([]string, 0)
	for _, p := range allDiXmlFiles {
		if _, ok := diXmlFilesSet[p]; !ok {
			extraDiFiles = append(extraDiFiles, p)
		}
	}

	// Parse area-specific di.xml files into a path-keyed cache so the Phase 7
	// area loop can look up already-parsed configs instead of re-parsing.
	parsedExtra := par.FilterMap(extraDiFiles, func(path string) (diPathConfig, bool) {
		cfg, err := dixml.ParseDiXml(path)
		if err != nil {
			return diPathConfig{}, false
		}
		return diPathConfig{path: path, cfg: cfg}, true
	})
	areaDiXmlCache := make(map[string]*dixml.DiConfig, len(parsedExtra))
	for _, pc := range parsedExtra {
		areaDiXmlCache[pc.path] = pc.cfg
	}
	// Preserve original file order for deterministic scanner_di_configs merge.
	extraConfigs := make([]*dixml.DiConfig, 0, len(extraDiFiles))
	for _, p := range extraDiFiles {
		if cfg, ok := areaDiXmlCache[p]; ok {
			extraConfigs = append(extraConfigs, cfg)
		}
	}

	scannerDiConfigs := make([]*dixml.DiConfig, 0, len(globalDiConfigs)+len(extraConfigs))
	scannerDiConfigs = append(scannerDiConfigs, globalDiConfigs...)
	scannerDiConfigs = append(scannerDiConfigs, extraConfigs...)

	var fullDiConfig *dixml.DiConfig
	if len(extraConfigs) == 0 {
		fullDiConfig = diConfig.Clone()
	} else {
		full := diConfig.Clone()
		extraMerged := dixml.MergeConfigs(extraConfigs)
		dixml.MergeInto(full, extraMerged)
		fullDiConfig = full
	}

	logx.Infof(
		"DI config: %d preferences, %d plugins, %d virtualTypes (global: %d/%d/%d)",
		len(fullDiConfig.Preferences),
		len(fullDiConfig.Plugins),
		len(fullDiConfig.VirtualTypes),
		len(diConfig.Preferences),
		len(diConfig.Plugins),
		len(diConfig.VirtualTypes),
	)
	logPhaseElapsed("Phase 3b", phase3bStarted)

	// -----------------------------------------------------------------------
	// Phase 3c: Collect extension-attributes metadata (for Extension* artifacts)
	// -----------------------------------------------------------------------
	phase3cStarted := time.Now()
	extensionAttrFiles := findExtensionAttributesFiles(magentoRoot, extensionAttrRoots(comps, modulePaths), enabledModules)
	extensionAttrMap := parseExtensionAttributesFiles(extensionAttrFiles)
	extensionSpecs := collectExtensionSpecs(classMap, extensionAttrMap)
	logPhaseElapsed("Phase 3c", phase3cStarted)

	// -----------------------------------------------------------------------
	// Phase 4: Detection (uses full_di_config = all areas merged)
	// -----------------------------------------------------------------------
	phase4Started := time.Now()
	proxyTargets := collectProxyTargetsFromDiConfigs(scannerDiConfigs)
	extraExistingProxyTargets := map[string]struct{}{}
	if composerAutoload != nil {
		for _, target := range runSortedSet(proxyTargets) {
			if _, ok := classMap[target]; ok {
				continue
			}
			// Keep Magento namespace existence tied to scanned ClassInfo scope.
			// Composer fallback is for third-party/autoload-only targets (e.g. PSR).
			if strings.HasPrefix(target, "Magento\\") {
				continue
			}
			if composerAutoload.isLoadable(target) {
				extraExistingProxyTargets[target] = struct{}{}
			}
		}
	}

	factories := resolver.DetectFactoriesFromConfigs(classMap, fullDiConfig, scannerDiConfigs, diConfig)
	// Drop factories for classes that Composer already knows about (they exist in
	// a non-scanned vendor package, e.g. ramsey/uuid). PHP skips these too.
	if composerAutoload != nil {
		kept := factories[:0]
		for _, spec := range factories {
			if !composerAutoload.isLoadable(spec.FactoryFqcn) {
				kept = append(kept, spec)
			}
		}
		factories = kept
	}
	proxies := resolver.DetectProxiesFromConfigsWithExisting(classMap, scannerDiConfigs, extraExistingProxyTargets)

	// Extension class factories are generated by Magento's PHP scanner path.
	// Include them even when no constructor/XML factory trigger references them.
	factorySeen := make(map[string]struct{}, len(factories))
	for _, spec := range factories {
		factorySeen[spec.FactoryFqcn] = struct{}{}
	}
	for _, ext := range extensionSpecs {
		factoryFqcn := ext.ExtensionClassFqcn + "Factory"
		if _, ok := classMap[factoryFqcn]; ok {
			continue
		}
		if _, seen := factorySeen[factoryFqcn]; seen {
			continue
		}
		factorySeen[factoryFqcn] = struct{}{}
		factories = append(factories, resolver.FactorySpec{
			TargetFqcn:  ext.ExtensionClassFqcn,
			FactoryFqcn: factoryFqcn,
		})
	}

	searchResults := detectSearchResultsSpecs(classMap, fullDiConfig, factories, composerAutoload)
	proxyDeferred := detectProxyDeferredSpecs(classMap, factories, composerAutoload)

	interceptionDiConfig := fullDiConfig.Clone()
	interceptionDiConfig.Plugins = mergePluginsForInterception(
		scannerDiConfigs[:len(globalDiConfigs)],
		scannerDiConfigs[len(globalDiConfigs):],
	)

	// Interceptors can target generated factory classes (e.g. plugins on
	// Magento\Setup\...\EntityGeneratorFactory). Magento sees those classes
	// after factory generation; mirror that by adding synthetic class metadata
	// before interceptor detection.
	interceptionClassMap := make(map[string]*phpextract.ClassInfo, len(classMap))
	for k, v := range classMap {
		interceptionClassMap[k] = v
	}
	augmentWithComposerPluginOwnerClasses(interceptionClassMap, interceptionDiConfig, composerAutoload)
	for _, spec := range factories {
		if _, ok := interceptionClassMap[spec.FactoryFqcn]; ok {
			continue
		}
		interceptionClassMap[spec.FactoryFqcn] = syntheticFactoryClassInfo(spec.FactoryFqcn)
	}
	for i := range searchResults {
		spec := &searchResults[i]
		if _, ok := interceptionClassMap[spec.ResultFqcn]; ok {
			continue
		}
		interceptionClassMap[spec.ResultFqcn] = syntheticSearchResultsClassInfo(spec)
	}
	for i := range proxyDeferred {
		spec := &proxyDeferred[i]
		if _, ok := interceptionClassMap[spec.ProxyFqcn]; ok {
			continue
		}
		interceptionClassMap[spec.ProxyFqcn] = syntheticProxyDeferredClassInfo(spec)
	}

	detected := resolver.DetectInterceptors(interceptionClassMap, interceptionDiConfig)
	// PHP registers setup/src as type SETUP (not MODULE). It does not generate
	// interceptors for Magento\Setup\* classes that only inherit plugins (Phase 2
	// inheritance from e.g. Symfony\Console\Command\Command). However, if a Setup
	// class has a *direct* plugin declared in di.xml, PHP does generate its interceptor
	// (e.g. Magento\Setup\Model\FixtureGenerator\EntityGeneratorFactory). Keep those.
	interceptors := detected[:0]
	for _, spec := range detected {
		fqcn := strings.TrimLeft(spec.Fqcn, "\\")
		if !strings.HasPrefix(fqcn, "Magento\\Setup\\") || len(spec.Plugins) > 0 {
			interceptors = append(interceptors, spec)
		}
	}
	enrichInterceptorSpecsWithReflection(
		interceptors,
		interceptionClassMap,
		interceptionDiConfig,
		magentoRoot,
		a.FallbackPhp,
	)

	extensionInterfacesToGenerate := 0
	extensionClassesToGenerate := 0
	for _, spec := range extensionSpecs {
		if _, ok := classMap[spec.ExtensionInterfaceFqcn]; !ok {
			extensionInterfacesToGenerate++
		}
		if _, ok := classMap[spec.ExtensionClassFqcn]; !ok {
			extensionClassesToGenerate++
		}
	}

	logx.Infof(
		"Detected: %d interceptors, %d factories, %d proxies, %d searchResults, %d proxyDeferred, %d extension interfaces, %d extension classes",
		len(interceptors),
		len(factories),
		len(proxies),
		len(searchResults),
		len(proxyDeferred),
		extensionInterfacesToGenerate,
		extensionClassesToGenerate,
	)
	logPhaseElapsed("Phase 4", phase4Started)

	codegen.SetCompactReturnTypes(laminasUsesCompactReturnTypes(magentoRoot))

	if a.Strict {
		strictStarted := time.Now()
		// Magento generates factories, proxies and extension classes before it
		// validates constructors. Generate them into a temporary folder so the
		// checks can load them without touching generated/code yet.
		strictCodeDir, err := os.MkdirTemp("", "go-di-compile-strict-code-*")
		if err != nil {
			strictCodeDir = ""
		} else {
			generateCodeFiles(&codeGenInputs{
				generated:            &generatedFiles{},
				args:                 a,
				codeRoot:             strictCodeDir,
				classMap:             classMap,
				interceptionClassMap: interceptionClassMap,
				factories:            factories,
				proxies:              proxies,
				searchResults:        searchResults,
				proxyDeferred:        proxyDeferred,
				extensionSpecs:       extensionSpecs,
				total: len(factories) + len(proxies) + len(searchResults) + len(proxyDeferred) +
					extensionInterfacesToGenerate + extensionClassesToGenerate,
			})
		}
		setupPath := strictSetupPath(comps, magentoRoot)
		issues := runStrictChecks(strictInputs{
			phpBin:              a.FallbackPhp,
			magentoRoot:         magentoRoot,
			setupPath:           setupPath,
			classMap:            classMap,
			extractionIssues:    extractionIssues,
			diXmlFiles:          allDiXmlFiles,
			extensionAttrFiles:  extensionAttrFiles,
			globalDiConfig:      diConfig,
			areaConfigs:         extraConfigs,
			fullDiConfig:        fullDiConfig,
			factories:           factories,
			proxies:             proxies,
			definitions:         strictDefinitions(interceptionClassMap, interceptors, factories, proxies),
			generatedCodeDir:    strictCodeDir,
			checkPreferences:    magentoChecksPreferences(setupPath),
			allowDuplicateTypes: a.AllowDuplicateTypes,
		})
		if strictCodeDir != "" {
			_ = os.RemoveAll(strictCodeDir)
		}
		logPhaseElapsed("Strict checks", strictStarted)
		if code := reportStrictIssues(issues); code != 0 {
			return code
		}
	}

	// -----------------------------------------------------------------------
	// Phase 5: Resolve arguments (global config for per-area override later)
	// -----------------------------------------------------------------------
	phase5Started := time.Now()

	constMap := buildInitParameterConstMap(diConfig, classMap, phpConstants.wait())
	logx.Infof("Resolved %d PHP constant expressions for init_parameter", len(constMap))

	logPhaseElapsed("Phase 5", phase5Started)

	if a.DryRun {
		// The global argument map is only reported here; metadata generation
		// resolves arguments itself (per area) in Phase 7.
		argsMap := resolver.ResolveAllArguments(classMap, diConfig, constMap)
		interceptedSet := make(map[string]struct{}, len(interceptors))
		for _, s := range interceptors {
			interceptedSet[s.Fqcn] = struct{}{}
		}
		allFqcnsPhase5 := make(map[string]bool, len(interceptionClassMap))
		for fqcn := range interceptionClassMap {
			_, intercepted := interceptedSet[fqcn]
			allFqcnsPhase5[fqcn] = intercepted
		}
		logx.Infof("Dry run — skipping file writes")
		printSummary(interceptors, factories, proxies, argsMap, allFqcnsPhase5)
		logPhaseElapsed("Total", totalStarted)
		return 0
	}

	// -----------------------------------------------------------------------
	// Phase 6: Generate PHP code files (parallel)
	// -----------------------------------------------------------------------
	phase6Started := time.Now()
	totalToGenerate := len(interceptors) +
		len(factories) +
		len(proxies) +
		len(searchResults) +
		len(proxyDeferred) +
		extensionInterfacesToGenerate +
		extensionClassesToGenerate
	generated := &generatedFiles{}
	written := generateCodeFiles(&codeGenInputs{
		generated:            generated,
		args:                 a,
		codeRoot:             codeRoot,
		classMap:             classMap,
		interceptionClassMap: interceptionClassMap,
		interceptors:         interceptors,
		factories:            factories,
		proxies:              proxies,
		searchResults:        searchResults,
		proxyDeferred:        proxyDeferred,
		extensionSpecs:       extensionSpecs,
		total:                totalToGenerate,
	})
	if a.Prune {
		if n := pruneGeneratedCode(codeRoot, generated); n > 0 {
			logx.Infof("Pruned %d stale file(s) from %s", n, codeRoot)
		}
	}
	logPhaseElapsed("Phase 6", phase6Started)

	// -----------------------------------------------------------------------
	// Phase 7: Generate metadata files
	// -----------------------------------------------------------------------
	phase7Started := time.Now()
	logx.Infof("Generating metadata files")

	// Resolve PHP built-in/class constants before fingerprinting so changes to the
	// PHP runtime (binary, extension, constant value) invalidate the skip cache.
	tConst := time.Now()
	resolvedConstValues := resolvePhpConstantsInConfig(fullDiConfig, a.MagentoRoot, a.FallbackPhp)
	logx.Debugf("Phase 7 constant resolution: %v", time.Since(tConst))

	// FP-SCOPE-3: fingerprint Phase 7 inputs — skip entire phase if unchanged.
	// Stored outside metadata/ so archive compare does not treat it as a metadata file.
	fpDir := filepath.Join(generatedRoot, ".fast-di-cache")
	fpPath := filepath.Join(fpDir, "phase7.fp")
	newFp := computePhase7Fp(
		classMap,
		fullDiConfig,
		interceptors,
		factories,
		proxies,
		searchResults,
		proxyDeferred,
		extensionSpecs,
		resolvedConstValues,
		modulePaths,
	)
	// Magento also scans generated/code itself, so files this run did not
	// write (stale or runtime-generated ones) feed into the metadata too.
	generatedOnDisk := phpextract.WalkMagentoPhpFiles([]string{codeRoot}, nil)
	newFp = mixForeignGeneratedFiles(newFp, generatedOnDisk, generated)
	newFp = mixAppActionList(newFp, appActionList)
	fpHit := false
	if b, err := os.ReadFile(fpPath); err == nil {
		fpHit = bytes.Equal(b, newFp[:])
	}
	// On hit, verify all expected metadata files exist before skipping.
	if fpHit {
		expected := make([]string, 0, len(codegen.Areas)+2+len(pluginScopes))
		for _, area := range codegen.Areas {
			expected = append(expected, filepath.Join(metadataRoot, area+".php"))
		}
		expected = append(expected, filepath.Join(metadataRoot, "interception.php"))
		expected = append(expected, filepath.Join(metadataRoot, "app_action_list.php"))
		for _, s := range pluginScopes {
			expected = append(expected, filepath.Join(metadataRoot, pluginListCacheId(s)+".php"))
		}
		for _, p := range expected {
			if _, err := os.Stat(p); err != nil {
				fpHit = false
				break
			}
		}
	}
	if fpHit {
		logx.Infof("Phase 7 skipped: fingerprint match")
	} else {
		mp := &metadataPhase{
			args:                 a,
			magentoRoot:          magentoRoot,
			codeRoot:             codeRoot,
			generated:            generated,
			generatedOnDisk:      generatedOnDisk,
			metadataRoot:         metadataRoot,
			enabledModules:       enabledModules,
			diXmlFiles:           diXmlFiles,
			diXmlFilesSet:        diXmlFilesSet,
			areaDiXmlCache:       areaDiXmlCache,
			modulePaths:          modulePaths,
			components:           comps,
			diConfig:             diConfig,
			interceptionDiConfig: interceptionDiConfig,
			classMap:             classMap,
			interceptionClassMap: interceptionClassMap,
			interceptors:         interceptors,
			factories:            factories,
			proxies:              proxies,
			searchResults:        searchResults,
			proxyDeferred:        proxyDeferred,
			extensionSpecs:       extensionSpecs,
			resolvedConstValues:  resolvedConstValues,
			constMap:             constMap,
			appActionList:        appActionList,
		}
		mp.run()
		_ = os.MkdirAll(fpDir, 0o755)
		_ = os.WriteFile(fpPath, newFp[:], 0o644)
	}
	logPhaseElapsed("Phase 7", phase7Started)

	logx.Infof(
		"Code generation complete: %d files written, %d unchanged",
		written,
		totalToGenerate-written,
	)

	// Update incremental cache
	if a.Incremental {
		for _, path := range allDiXmlFiles {
			cache.record(path)
		}
		cache.save(cachePath)
		logx.Debugf("Incremental cache saved to %s", cachePath)
	}
	if runFpEligible {
		saveRunFingerprint(generatedRoot, runFingerprint{
			inputs:  runInputsFp,
			outputs: computeRunOutputsFp(codeRoot, metadataRoot),
		})
	}

	if a.CompareArchive {
		compareArchiveStarted := time.Now()
		archiveRoot := a.ArchiveRoot
		if archiveRoot == "" {
			archiveRoot = filepath.Join(magentoRoot, "generated")
		}
		reportDir := a.CompareReportDir
		if reportDir == "" {
			reportDir = filepath.Join(generatedRoot, "diff")
		}
		summary, err := compareAgainstArchive(generatedRoot, archiveRoot, reportDir, a.FallbackPhp)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: archive compare failed: %v\n", err)
			logPhaseElapsed("Total", totalStarted)
			return 2
		}
		logx.Infof(
			"Archive diff: code missing %d, code extra %d, code changed %d, metadata missing %d, metadata extra %d, metadata changed %d (reports: %s)",
			summary.CodeMissing,
			summary.CodeExtra,
			summary.CodeChanged,
			summary.MetadataMissing,
			summary.MetadataExtra,
			summary.MetadataChanged,
			reportDir,
		)
		if a.CompareFailOnDiff && !summary.isClean() {
			logPhaseElapsed("Total", totalStarted)
			return 1
		}
		logPhaseElapsed("Archive compare", compareArchiveStarted)
	}

	// -----------------------------------------------------------------------
	// Phase 8: Validation (optional)
	// -----------------------------------------------------------------------
	if a.Validate {
		phase8Started := time.Now()
		// --php-generated is required (enforced earlier in Run)
		phpGen := a.PhpGenerated
		logx.Infof("Validating against %s", phpGen)
		result := validator.Validate(phpGen, generatedRoot)
		fmt.Println(result.Summary())
		logPhaseElapsed("Phase 8", phase8Started)
		if !result.IsClean() {
			logPhaseElapsed("Total", totalStarted)
			return 1
		}
	}

	logPhaseElapsed("Total", totalStarted)
	logx.Infof("go-di-compile finished successfully")
	return 0
}

// extractClassMap runs Phase 1+2 extraction in parallel. On duplicate FQCNs the
// file that the composer autoloader would load wins (like PHP at runtime);
// without a composer match, later files win (input order), matching rayon's
// ordered collect.
func extractClassMap(phpFiles []string, composerAutoload *ComposerAutoloadIndex) (map[string]*phpextract.ClassInfo, int, int, []strictIssue) {
	pb := progressBar(uint64(len(phpFiles)), "Extracting PHP classes")

	var fallbackCount, failureCount atomic.Int64
	var issuesMu sync.Mutex
	var issues []strictIssue
	addIssue := func(path, msg string) {
		issuesMu.Lock()
		issues = append(issues, strictIssue{subject: path, message: msg})
		issuesMu.Unlock()
	}

	infos := par.FilterMap(phpFiles, func(path string) (*phpextract.ClassInfo, bool) {
		result := phpextract.ExtractFile(path)
		pb.inc(1)
		switch result.Status {
		case phpextract.ExtractOK:
			return result.Info, result.Info != nil
		case phpextract.ExtractNoClass:
			return nil, false
		case phpextract.ExtractPhpFallbackFailed:
			fallbackCount.Add(1)
			logx.Warnf("Fallback failed for %s: %s", path, result.Err)
			addIssue(path, "could not be parsed: "+result.Err)
			return nil, false
		case phpextract.ExtractLexError:
			failureCount.Add(1)
			logx.Warnf("Lex error for %s: %s", path, result.Err)
			addIssue(path, "could not be parsed: "+result.Err)
			return nil, false
		case phpextract.ExtractParseFailure:
			failureCount.Add(1)
			logx.Warnf("Parse failure for %s: %s", path, result.Err)
			addIssue(path, "could not be parsed: "+result.Err)
			return nil, false
		}
		return nil, false
	})
	pb.finishWithMessage("done")

	classMap := make(map[string]*phpextract.ClassInfo, len(infos))
	for _, info := range infos {
		if existing, dup := classMap[info.Fqcn]; dup && isComposerAutoloadedFile(composerAutoload, existing) {
			continue
		}
		classMap[info.Fqcn] = info
	}
	return classMap, int(fallbackCount.Load()), int(failureCount.Load()), issues
}

// isComposerAutoloadedFile reports whether the composer autoloader resolves the
// class of info to the file that info was extracted from.
func isComposerAutoloadedFile(composerAutoload *ComposerAutoloadIndex, info *phpextract.ClassInfo) bool {
	resolved, ok := composerAutoload.resolveClassPath(info.Fqcn)
	if !ok {
		return false
	}
	return sameFile(resolved, info.Path)
}

func sameFile(a, b string) bool {
	aInfo, err := os.Stat(a)
	if err != nil {
		return false
	}
	bInfo, err := os.Stat(b)
	if err != nil {
		return false
	}
	return os.SameFile(aInfo, bInfo)
}

// checkConstructorIntegrity logs constructor integrity violations. It returns
// (exitCode, false) when the run must abort.
func checkConstructorIntegrity(classMap map[string]*phpextract.ClassInfo, ignore bool) (int, bool) {
	constructorViolations := validateConstructorIntegrity(classMap)
	if len(constructorViolations) == 0 {
		return 0, true
	}
	shown := len(constructorViolations)
	if shown > 20 {
		shown = 20
	}
	for _, violation := range constructorViolations[:shown] {
		logx.Errorf("%s", violation.String())
	}
	if len(constructorViolations) > shown {
		logx.Errorf(
			"... %d additional constructor integrity violation(s)",
			len(constructorViolations)-shown,
		)
	}
	if ignore {
		logx.Warnf(
			"Ignoring %d constructor integrity violation(s) because --ignore-constructor-integrity was set",
			len(constructorViolations),
		)
		return 0, true
	}
	supportedTypes := strings.Join(magentoSupportedConstructorScalarTypes(), ", ")
	fmt.Fprintf(os.Stderr,
		"error: Magento constructor integrity validation failed (%d violation(s)).\n"+
			"Magento-supported constructor scalar/pseudo type hints: %s.\n"+
			"Class/interface type hints are valid too. Unsupported bare pseudo-types such as "+
			"object and iterable are resolved as class names by Magento's compiler.\n"+
			"Re-run with --ignore-constructor-integrity to continue anyway.\n",
		len(constructorViolations),
		supportedTypes,
	)
	return 1, false
}

// buildInitParameterConstMap builds the PHP class-constant resolution map.
// di.xml xsi:type="init_parameter" values contain PHP constant expressions like
// `Magento\Framework\App\State::PARAM_MODE`. We resolve these by reading the
// class source file and extracting the actual string constant value.
//
// TKT-054: Bootstrap with PHP extension constants first (e.g. MCRYPT_BLOWFISH,
// MCRYPT_MODE_ECB) that are never defined in any Magento PHP source file.
// Source-scan constants added after will override these builtins on collision.
func buildInitParameterConstMap(
	diConfig *dixml.DiConfig,
	classMap map[string]*phpextract.ClassInfo,
	builtins map[string]string,
) map[string]string {
	// Collect unique ClassName::CONST_NAME expressions from all di_config arguments
	initExprs := map[string]struct{}{}
	for _, tc := range diConfig.TypeConfigs {
		if tc == nil {
			continue
		}
		for i := range tc.Arguments {
			arg := &tc.Arguments[i]
			if arg.Kind != dixml.ArgInit {
				continue
			}
			normalized := strings.TrimLeft(strings.TrimSpace(arg.Value), "\\")
			if normalized != "" {
				initExprs[normalized] = struct{}{}
			}
		}
	}

	// Bootstrap PHP extension/built-in constants as baseline.
	m := make(map[string]string, len(builtins))
	for k, v := range builtins {
		m[k] = v
	}

	// Source-scan: resolve ClassName::CONST_NAME expressions from PHP source files.
	// These override any bootstrap builtins with the same key.
	for _, expr := range runSortedSet(initExprs) {
		className, constName, ok := strings.Cut(expr, "::")
		if !ok {
			continue
		}
		info, ok := classMap[className]
		if !ok {
			continue
		}
		constants := phpextract.ExtractStringConstants(info.Path)
		if value, ok := constants[constName]; ok {
			m[expr] = value
		}
	}
	return m
}

// ---------------------------------------------------------------------------
// Phase 6: code generation
// ---------------------------------------------------------------------------

type codeGenInputs struct {
	args                 Args
	generated            *generatedFiles
	codeRoot             string
	classMap             map[string]*phpextract.ClassInfo
	interceptionClassMap map[string]*phpextract.ClassInfo
	interceptors         []resolver.InterceptorSpec
	factories            []resolver.FactorySpec
	proxies              []resolver.ProxySpec
	searchResults        []SearchResultsSpec
	proxyDeferred        []ProxyDeferredSpec
	extensionSpecs       []codegen.ExtensionSpec
	total                int
}

type fqcnCtorParams struct {
	fqcn   string
	params []phpextract.ConstructorParam
}

type fqcnKind struct {
	fqcn string
	kind phpextract.ClassKind
}

type fqcnMethods struct {
	fqcn    string
	methods []phpextract.MethodSignature
}

// generateCodeFiles runs Phase 6 and returns the number of files written.
func generateCodeFiles(in *codeGenInputs) int {
	a := in.args
	pb := progressBar(uint64(in.total), "Generating code")
	var written atomic.Int64
	writeOut := func(rel, content string) {
		outPath := filepath.Join(in.codeRoot, rel)
		in.generated.add(outPath, content)
		if changed, err := codegen.WriteIfChanged(outPath, content); err == nil && changed {
			written.Add(1)
		}
	}

	reflectedCtorList := par.FilterMap(in.interceptors, func(spec resolver.InterceptorSpec) (fqcnCtorParams, bool) {
		info, ok := interceptorTargetInfoWithInheritedConstructor(spec.Fqcn, in.interceptionClassMap)
		if !ok {
			return fqcnCtorParams{}, false
		}
		needsReflection := true
		if info.Constructor != nil {
			needsReflection = constructorParamsNeedReflection(info.Constructor.Params)
		}
		if !needsReflection {
			return fqcnCtorParams{}, false
		}
		params, ok := reflectConstructorParams(spec.Fqcn, a.MagentoRoot, a.FallbackPhp)
		if !ok {
			return fqcnCtorParams{}, false
		}
		return fqcnCtorParams{fqcn: spec.Fqcn, params: params}, true
	})
	reflectedCtorParams := make(map[string][]phpextract.ConstructorParam, len(reflectedCtorList))
	for _, e := range reflectedCtorList {
		reflectedCtorParams[e.fqcn] = e.params
	}

	// Interceptors
	par.ForEach(len(in.interceptors), func(i int) {
		spec := &in.interceptors[i]
		effectiveInfo, ok := interceptorTargetInfoWithInheritedConstructor(spec.Fqcn, in.interceptionClassMap)
		if !ok {
			effectiveInfo = nil
		}
		if params, has := reflectedCtorParams[spec.Fqcn]; has && effectiveInfo != nil {
			cp := *effectiveInfo
			cp.Constructor = &phpextract.Constructor{
				Params: append([]phpextract.ConstructorParam(nil), params...),
			}
			effectiveInfo = &cp
		}
		content := codegen.GenerateInterceptor(spec, effectiveInfo)
		writeOut(codegen.InterceptorPath(spec.Fqcn), content)
		pb.inc(1)
	})

	// Factories
	par.ForEach(len(in.factories), func(i int) {
		spec := &in.factories[i]
		content := codegen.GenerateFactory(spec)
		writeOut(codegen.FactoryPath(spec.FactoryFqcn), content)
		pb.inc(1)
	})

	uniqueProxyTargets := make([]string, 0, len(in.proxies))
	{
		seen := map[string]struct{}{}
		for _, spec := range in.proxies {
			if _, ok := seen[spec.TargetFqcn]; ok {
				continue
			}
			seen[spec.TargetFqcn] = struct{}{}
			uniqueProxyTargets = append(uniqueProxyTargets, spec.TargetFqcn)
		}
	}
	kindList := par.FilterMap(uniqueProxyTargets, func(targetFqcn string) (fqcnKind, bool) {
		if _, ok := in.interceptionClassMap[targetFqcn]; ok {
			return fqcnKind{}, false
		}
		kind, ok := reflectClassKind(targetFqcn, a.MagentoRoot, a.FallbackPhp)
		if !ok {
			return fqcnKind{}, false
		}
		return fqcnKind{fqcn: targetFqcn, kind: kind}, true
	})
	reflectedProxyKinds := make(map[string]phpextract.ClassKind, len(kindList))
	for _, e := range kindList {
		reflectedProxyKinds[e.fqcn] = e.kind
	}
	methodList := par.FilterMap(uniqueProxyTargets, func(targetFqcn string) (fqcnMethods, bool) {
		reflectedMethods, ok := reflectInterceptableMethods(targetFqcn, a.MagentoRoot, a.FallbackPhp)
		if !ok {
			return fqcnMethods{}, false
		}
		for j := range reflectedMethods {
			normalizeReflectedMethodSignatureForProxy(&reflectedMethods[j], targetFqcn, in.interceptionClassMap)
		}
		return fqcnMethods{fqcn: targetFqcn, methods: reflectedMethods}, true
	})
	reflectedProxyMethods := make(map[string][]phpextract.MethodSignature, len(methodList))
	for _, e := range methodList {
		reflectedProxyMethods[e.fqcn] = e.methods
	}
	logx.Infof(
		"Proxy reflection precompute: %d reflected targets, %d reflected kinds (%d unique targets)",
		len(reflectedProxyMethods),
		len(reflectedProxyKinds),
		len(uniqueProxyTargets),
	)

	// Proxies
	par.ForEach(len(in.proxies), func(i int) {
		spec := &in.proxies[i]
		targetInfo, ok := targetInfoWithInheritedPublicMethods(spec.TargetFqcn, in.interceptionClassMap)
		if !ok {
			targetInfo = nil
			if kind, has := reflectedProxyKinds[spec.TargetFqcn]; has {
				targetInfo = syntheticProxyTargetInfo(spec.TargetFqcn, kind)
			}
		}
		if targetInfo != nil {
			if reflectedMethods, has := reflectedProxyMethods[spec.TargetFqcn]; has {
				// Reflection order/surface is Magento's source of truth for
				// proxy methods (declaration order including inherited publics).
				methods := append([]phpextract.MethodSignature(nil), reflectedMethods...)
				pos := -1
				for j := range targetInfo.PublicMethods {
					if targetInfo.PublicMethods[j].Name == "_resetState" {
						pos = j
						break
					}
				}
				if pos >= 0 {
					hasReset := false
					for j := range methods {
						if methods[j].Name == "_resetState" {
							hasReset = true
							break
						}
					}
					if !hasReset {
						if pos > len(methods) {
							pos = len(methods)
						}
						reset := phpextract.MethodSignature{
							Name:             "_resetState",
							Params:           []phpextract.MethodParam{},
							ReturnType:       phpextract.StrPtr("void"),
							IsStatic:         false,
							ReturnsReference: false,
						}
						methods = append(methods, phpextract.MethodSignature{})
						copy(methods[pos+1:], methods[pos:])
						methods[pos] = reset
					}
				}
				cp := *targetInfo
				cp.PublicMethods = methods
				targetInfo = &cp
			}
		}
		content := codegen.GenerateProxy(spec, targetInfo)
		writeOut(codegen.ProxyPath(spec.ProxyFqcn), content)
		pb.inc(1)
	})

	// Search results
	par.ForEach(len(in.searchResults), func(i int) {
		spec := &in.searchResults[i]
		content := codegen.GenerateSearchResults(spec.ResultFqcn, spec.SourceFqcn)
		writeOut(codegen.SearchResultsPath(spec.ResultFqcn), content)
		pb.inc(1)
	})

	// Proxy deferred
	par.ForEach(len(in.proxyDeferred), func(i int) {
		spec := &in.proxyDeferred[i]
		targetInfo, ok := targetInfoWithInheritedPublicMethods(spec.TargetFqcn, in.interceptionClassMap)
		if !ok {
			targetInfo = nil
		}
		content := codegen.GenerateProxyDeferred(spec.ProxyFqcn, spec.TargetFqcn, targetInfo)
		writeOut(codegen.ProxyDeferredPath(spec.ProxyFqcn), content)
		pb.inc(1)
	})

	// Extension interfaces
	par.ForEach(len(in.extensionSpecs), func(i int) {
		spec := &in.extensionSpecs[i]
		if _, ok := in.classMap[spec.ExtensionInterfaceFqcn]; ok {
			return
		}
		content := codegen.GenerateExtensionInterface(spec)
		writeOut(codegen.ExtensionPath(spec.ExtensionInterfaceFqcn), content)
		pb.inc(1)
	})

	// Extension classes
	par.ForEach(len(in.extensionSpecs), func(i int) {
		spec := &in.extensionSpecs[i]
		if _, ok := in.classMap[spec.ExtensionClassFqcn]; ok {
			return
		}
		content := codegen.GenerateExtension(spec)
		writeOut(codegen.ExtensionPath(spec.ExtensionClassFqcn), content)
		pb.inc(1)
	})
	pb.finishWithMessage("done")

	return int(written.Load())
}

// ---------------------------------------------------------------------------
// Phase 7: metadata generation
// ---------------------------------------------------------------------------

type metadataPhase struct {
	// inputs
	args                 Args
	magentoRoot          string
	codeRoot             string
	generated            *generatedFiles
	generatedOnDisk      []string
	metadataRoot         string
	enabledModules       map[string]int
	diXmlFiles           []string
	diXmlFilesSet        map[string]struct{}
	areaDiXmlCache       map[string]*dixml.DiConfig
	modulePaths          []string
	components           *ComponentPaths
	diConfig             *dixml.DiConfig
	interceptionDiConfig *dixml.DiConfig
	classMap             map[string]*phpextract.ClassInfo
	interceptionClassMap map[string]*phpextract.ClassInfo
	interceptors         []resolver.InterceptorSpec
	factories            []resolver.FactorySpec
	proxies              []resolver.ProxySpec
	searchResults        []SearchResultsSpec
	proxyDeferred        []ProxyDeferredSpec
	extensionSpecs       []codegen.ExtensionSpec
	resolvedConstValues  map[string]ResolvedConstValue
	constMap             map[string]string
	appActionList        string // empty when the component paths are unknown

	// derived state shared (read-only) by the per-area loop
	metadataBaseDiConfig      *dixml.DiConfig
	metadataClassMap          map[string]*phpextract.ClassInfo
	baseClassFqcns            map[string]struct{}
	argumentTypeNames         []string
	argumentTypeNameSet       map[string]struct{}
	globalInterceptorMap      map[string]string
	caseIndex                 map[string]string
	globalPreferenceOverrides map[string]string
	globalBaselineArgs        map[string][]resolver.ResolvedArg
	hierarchyDepRev           map[string][]string
	prefDepRev                map[string][]string
	prefToIface               map[string][]string
}

type areaResult struct {
	area   string
	config *dixml.DiConfig
}

func (m *metadataPhase) run() {
	a := m.args

	// Metadata type universe: include real classes, generated classes, and
	// DI-declared logical types (virtual types/preferences/plugins/type configs).
	// resolvedConstValues was computed before the fingerprint check.
	tSetup := time.Now()
	metadataBaseDiConfig := m.diConfig.Clone()
	// setup:di:compile mutates ObjectManager config at runtime before metadata
	// generation. Mirror the relevant overrides so Setup/compiler classes and
	// scanner exclusions match PHP metadata output.
	applySetupDiCompileRuntimeOverrides(
		metadataBaseDiConfig,
		a.MagentoRoot,
		m.modulePaths,
		m.components,
	)
	applyResolvedConstantsToDiConfig(metadataBaseDiConfig, m.resolvedConstValues)
	// Frozen from here on: the area loop shares it read-only.
	m.metadataBaseDiConfig = metadataBaseDiConfig
	logx.Debugf("Phase 7 setup overrides: %v", time.Since(tSetup))

	tClassmap := time.Now()
	generatedClassMap := extractGeneratedClassMap(m.codeRoot, m.generatedOnDisk, m.generated)
	m.metadataClassMap = mergedClassMap(m.interceptionClassMap, generatedClassMap)
	logx.Debugf("Phase 7 generated class map: %v", time.Since(tClassmap))
	// Source-only FQCNs for null-emission filtering: PHP emits NULL only for scanned
	// source concrete classes, not for generated artifacts (interceptors, factories, proxies).
	m.baseClassFqcns = make(map[string]struct{}, len(m.interceptionClassMap))
	for k := range m.interceptionClassMap {
		m.baseClassFqcns[k] = struct{}{}
	}
	m.argumentTypeNames = buildArgumentTypeNames(
		m.interceptionClassMap,
		generatedClassMap,
		metadataBaseDiConfig,
		m.interceptors,
		m.factories,
		m.proxies,
		m.searchResults,
		m.proxyDeferred,
		m.extensionSpecs,
	)
	m.argumentTypeNameSet = make(map[string]struct{}, len(m.argumentTypeNames))
	for _, s := range m.argumentTypeNames {
		m.argumentTypeNameSet[s] = struct{}{}
	}
	interceptionTypeNames := buildInterceptionTypeNames(
		m.interceptionClassMap,
		generatedClassMap,
		metadataBaseDiConfig,
		m.interceptors,
		m.factories,
		m.proxies,
		m.searchResults,
		m.proxyDeferred,
		m.extensionSpecs,
	)
	// All three reflection passes merged into one parallel pass. Candidates are
	// disjoint: pass 1 has constructors with constant defaults, pass 2 has no
	// constructor + extends, pass 3 adds VT targets absent from class_map.
	tReflection := time.Now()
	reflectedMetadataCtors, reflectedInheritedCtors, reflectedVirtualTargetCtors :=
		enrichAllConstructorsWithReflection(
			m.metadataClassMap,
			m.argumentTypeNames,
			metadataBaseDiConfig,
			a.MagentoRoot,
			a.FallbackPhp,
		)
	logx.Debugf("Phase 7 constructor reflection: %v", time.Since(tReflection))
	logx.Infof(
		"Metadata universe: args %d / interception %d type names (base %d, generated %d, ctor reflections %d, inherited reflections %d, virtual-target reflections %d)",
		len(m.argumentTypeNames),
		len(interceptionTypeNames),
		len(m.interceptionClassMap),
		len(generatedClassMap),
		reflectedMetadataCtors,
		reflectedInheritedCtors,
		reflectedVirtualTargetCtors,
	)
	// Build direct interception map once; area-specific preference/instanceTypes
	// overrides are derived from this and each area's merged DI config.
	m.globalInterceptorMap = buildDirectInterceptionMap(m.interceptors)
	tInterception := time.Now()
	allFqcns := buildInterceptionRegistry(
		interceptionTypeNames,
		m.interceptors,
		m.proxies,
		m.proxyDeferred,
		m.interceptionDiConfig,
		m.metadataClassMap,
	)

	// interception.php
	interceptionContent := codegen.SerializeInterceptionPhp(allFqcns)
	interceptionPath := filepath.Join(m.metadataRoot, "interception.php")
	_, _ = codegen.WriteIfChanged(interceptionPath, interceptionContent)
	logx.Debugf("Phase 7 interception registry+php: %v", time.Since(tInterception))

	// Build the case-normalisation index once from the interception class map.
	// All 7 area iterations reuse the same index.
	m.caseIndex = buildCaseIndex(m.interceptionClassMap)

	// OPT-DELTA: resolve all types once with global interception overrides baked in.
	// Areas typically change only ~40 type_configs; per-area re-resolution only processes
	// the small affected set instead of all types × 7 areas.
	m.globalPreferenceOverrides = buildInterceptionPreferenceOverrides(
		metadataBaseDiConfig,
		m.globalInterceptorMap,
	)
	globalResolutionDiConfig := metadataBaseDiConfig.Clone()
	for _, from := range runSortedKeys(m.globalPreferenceOverrides) {
		if _, isVt := globalResolutionDiConfig.VirtualTypes[from]; !isVt {
			globalResolutionDiConfig.InsertPreference(from, m.globalPreferenceOverrides[from])
		}
	}
	tGlobalResolve := time.Now()
	globalBaselineArgs := resolver.ResolveAllArgumentsForNamedTypes(
		m.argumentTypeNames,
		m.metadataClassMap,
		m.baseClassFqcns,
		globalResolutionDiConfig,
		m.constMap,
	)
	applyCaseIndex(globalBaselineArgs, m.caseIndex)
	// Apply the same interceptor filter as the per-area path uses.
	m.retainInterceptorFilteredArgs(globalBaselineArgs)
	m.globalBaselineArgs = globalBaselineArgs
	logPhaseElapsed("Phase 7 global arg baseline", tGlobalResolve)

	tDepIdx := time.Now()
	m.hierarchyDepRev, m.prefDepRev = resolver.BuildDependencyReverseIndex(
		m.argumentTypeNames,
		m.metadataClassMap,
		globalResolutionDiConfig,
	)
	// prefToIface[V] = preference keys whose resolved value is V.
	// Used to find types injecting K via an interface when K's type_config changes.
	m.prefToIface = map[string][]string{}
	for _, from := range runSortedKeys(globalResolutionDiConfig.Preferences) {
		to := strings.TrimLeft(globalResolutionDiConfig.Preferences[from], "\\")
		m.prefToIface[to] = append(m.prefToIface[to], strings.TrimLeft(from, "\\"))
	}
	logPhaseElapsed("Phase 7 dependency reverse index", tDepIdx)

	// Per-area config files — each area merges global + area-specific di.xml overlays.
	// Run in parallel: each area is independent (different files, different output path).
	tAreaConfig := time.Now()
	pbArea := progressBar(uint64(len(codegen.Areas)), "Generating area configs")
	areaResults := par.Map(codegen.Areas, func(area string) areaResult {
		cfg := m.generateAreaConfig(area)
		pbArea.inc(1)
		return areaResult{area: area, config: cfg}
	})
	areaDiConfigs := make(map[string]*dixml.DiConfig, len(areaResults))
	for _, r := range areaResults {
		areaDiConfigs[r.area] = r.config
	}
	pbArea.finishWithMessage("done")
	logPhaseElapsed("Phase 7 area-config loop", tAreaConfig)

	// Scope-specific plugin-list metadata files.
	pluginListClassDefinitions := []string{}
	tPluginList := time.Now()
	pbPlugins := progressBar(uint64(len(pluginScopes)), "Generating plugin-list metadata")
	par.ForEach(len(pluginScopes), func(i int) {
		scope := pluginScopes[i]
		if scopeDiConfig, ok := areaDiConfigs[scope]; ok {
			// For non-global scopes virtual types are not emitted; pass the flag
			// directly instead of cloning + clearing the full DiConfig.
			includeVt := scope == "global"
			tScope := time.Now()
			metadata := codegen.CompilePluginList(
				scopeDiConfig,
				m.classMap,
				pluginListClassDefinitions,
				includeVt,
			)
			content := codegen.SerializePluginListPhp(metadata)
			cacheID := pluginListCacheId(scope)
			path := filepath.Join(m.metadataRoot, cacheID+".php")
			_, _ = codegen.WriteIfChanged(path, content)
			logx.Debugf("Phase 7 plugin-list scope=%s: %v", scope, time.Since(tScope))
		}
		pbPlugins.inc(1)
	})
	pbPlugins.finishWithMessage("done")
	logPhaseElapsed("Phase 7 plugin-list loop", tPluginList)

	// App action list metadata.
	appActionList := m.appActionList
	if appActionList == "" {
		appActionList = codegen.GenerateAppActionListPhp(m.classMap)
	}
	appActionListPath := filepath.Join(m.metadataRoot, "app_action_list.php")
	_, _ = codegen.WriteIfChanged(appActionListPath, appActionList)
}

// moduleAppActionList builds app_action_list.php from the Controller
// directories of the enabled modules, like PHP's AppActionListGenerator.
// Without component paths it returns "" and the class map is used instead.
func moduleAppActionList(comps *ComponentPaths) string {
	if comps == nil {
		return ""
	}
	enabled := comps.EnabledModules()
	modules := make([]codegen.ActionModule, 0, len(enabled))
	for _, m := range enabled {
		modules = append(modules, codegen.ActionModule{Name: m.Name, Path: m.Path})
	}
	return codegen.GenerateModuleAppActionListPhp(modules)
}

// retainInterceptorFilteredArgs drops argument entries for intercepted types
// the same way PHP's metadata output does.
func (m *metadataPhase) retainInterceptorFilteredArgs(argsMap map[string][]resolver.ResolvedArg) {
	for fqcn, args := range argsMap {
		if !m.keepResolvedArgs(fqcn, args) {
			delete(argsMap, fqcn)
		}
	}
}

func (m *metadataPhase) keepResolvedArgs(fqcn string, args []resolver.ResolvedArg) bool {
	if _, ok := m.globalInterceptorMap[fqcn]; !ok {
		return true
	}
	if _, ok := m.metadataBaseDiConfig.VirtualTypes[fqcn]; ok {
		return true
	}
	if len(args) > 0 {
		return false
	}
	normalized := strings.TrimLeft(fqcn, "\\")
	if _, ok := m.baseClassFqcns[normalized]; !ok {
		return false
	}
	info, ok := m.metadataClassMap[normalized]
	if !ok {
		return false
	}
	return info.Kind == phpextract.KindClass || info.Kind == phpextract.KindTrait
}

// generateAreaConfig builds and writes `<area>.php`, returning the area's merged DI config.
func (m *metadataPhase) generateAreaConfig(area string) *dixml.DiConfig {
	areaDiFiles := filterEnabledDiXml(
		dixml.FindDiXmlFilesForArea(m.magentoRoot, area, m.enabledModules),
		m.enabledModules,
		m.magentoRoot,
	)

	// Only re-merge if there are area-specific files beyond the global set.
	// Share the base config pointer for the no-overrides path (read-only).
	// Collect changed di.xml keys so OPT-DELTA can compute the affected type
	// set without a full re-resolution.
	changedHierarchyKeys := map[string]struct{}{}
	changedPrefKeys := map[string]struct{}{}
	var areaDiConfig *dixml.DiConfig
	if len(areaDiFiles) > len(m.diXmlFiles) {
		areaOnly := make([]string, 0)
		for _, p := range areaDiFiles {
			if _, ok := m.diXmlFilesSet[p]; !ok {
				areaOnly = append(areaOnly, p)
			}
		}
		if len(areaOnly) == 0 {
			areaDiConfig = m.metadataBaseDiConfig
		} else {
			// Look up from Phase 3b cache; fall back to re-parsing only for
			// files not in the cache (should not happen in practice).
			extraConfigs := make([]*dixml.DiConfig, 0, len(areaOnly))
			for _, p := range areaOnly {
				if cfg, ok := m.areaDiXmlCache[p]; ok {
					extraConfigs = append(extraConfigs, cfg)
				} else if cfg, err := dixml.ParseDiXml(p); err == nil {
					extraConfigs = append(extraConfigs, cfg)
				}
			}
			// Collect which keys change so OPT-DELTA can compute the affected set.
			for _, cfg := range extraConfigs {
				for k := range cfg.TypeConfigs {
					changedHierarchyKeys[strings.TrimLeft(k, "\\")] = struct{}{}
				}
				for k := range cfg.VirtualTypes {
					changedHierarchyKeys[strings.TrimLeft(k, "\\")] = struct{}{}
				}
				for k := range cfg.Preferences {
					changedPrefKeys[strings.TrimLeft(k, "\\")] = struct{}{}
				}
			}
			// Area-specific module configs applied via the same two-phase merge as
			// global: deep-merge area module configs together, then apply on the
			// global base using shallow (array_replace) semantics per PHP behaviour.
			mergedArea := dixml.ApplyModuleConfigOnPrimary(
				m.metadataBaseDiConfig.Clone(),
				dixml.MergeConfigs(extraConfigs),
			)
			applyResolvedConstantsToDiConfig(mergedArea, m.resolvedConstValues)
			areaDiConfig = mergedArea
		}
	} else {
		areaDiConfig = m.metadataBaseDiConfig
	}

	// Build area-specific preference overrides.
	// globalInterceptorMap is shared read-only.
	areaPreferenceOverrides := buildInterceptionPreferenceOverrides(areaDiConfig, m.globalInterceptorMap)

	// OPT-DELTA: also treat preference keys where area diverges from global as changed.
	for from, to := range areaPreferenceOverrides {
		if g, ok := m.globalPreferenceOverrides[from]; !ok || g != to {
			changedPrefKeys[strings.TrimLeft(from, "\\")] = struct{}{}
		}
	}
	for from := range m.globalPreferenceOverrides {
		if _, ok := areaPreferenceOverrides[from]; !ok {
			changedPrefKeys[strings.TrimLeft(from, "\\")] = struct{}{}
		}
	}

	// OPT-DELTA: compute the set of types whose resolution could differ from the
	// global baseline. Only these types need a delta re-resolution.
	affected := map[string]struct{}{}

	// Extra VTs introduced in area di.xml are absent from the global baseline —
	// they always need fresh resolution.
	areaExtraVtNames := make([]string, 0)
	for k := range areaDiConfig.VirtualTypes {
		if _, ok := m.argumentTypeNameSet[k]; !ok {
			areaExtraVtNames = append(areaExtraVtNames, k)
		}
	}
	for _, name := range areaExtraVtNames {
		affected[name] = struct{}{}
	}

	addAll := func(types []string) {
		for _, t := range types {
			affected[t] = struct{}{}
		}
	}
	for k := range changedHierarchyKeys {
		// Types that access K in their hierarchy walk.
		addAll(m.hierarchyDepRev[k])
		// Types that directly inject K as a constructor type hint (K's type_config
		// changes affect whether args resolve as shared or non-shared).
		addAll(m.prefDepRev[k])
		// Transitive: types that inject K via a preference (interface I → K).
		// Their resolved concrete type is K; K's type_config change affects them too.
		for _, iface := range m.prefToIface[k] {
			addAll(m.prefDepRev[iface])
		}
	}
	for p := range changedPrefKeys {
		// Types that inject via preference key P — the resolved concrete type may change.
		addAll(m.prefDepRev[p])
	}

	tAreaDelta := time.Now()
	affectedCount := len(affected)
	var areaContent string
	if len(affected) == 0 {
		// Fast path: global baseline applies as-is — no clone needed.
		areaContent = codegen.GenerateAreaConfigWithOverrides(
			m.globalBaselineArgs,
			map[string][]resolver.ResolvedArg{},
			areaDiConfig,
			areaPreferenceOverrides,
			m.globalInterceptorMap,
		)
	} else {
		// Delta path: build area config for args with interception overrides.
		areaDiConfigForArgs := areaDiConfig.Clone()
		for _, from := range runSortedKeys(areaPreferenceOverrides) {
			// Keep VT argument values stable: synthetic interception overrides for
			// virtual-type names should not participate in argument object resolution.
			if _, isVt := areaDiConfigForArgs.VirtualTypes[from]; isVt {
				continue
			}
			areaDiConfigForArgs.InsertPreference(from, areaPreferenceOverrides[from])
		}

		// Resolve only the affected types (plus any new area VTs).
		affectedNames := runSortedSet(affected)
		deltaArgs := resolver.ResolveAllArgumentsForNamedTypes(
			affectedNames,
			m.metadataClassMap,
			m.baseClassFqcns,
			areaDiConfigForArgs,
			m.constMap,
		)
		applyCaseIndex(deltaArgs, m.caseIndex)
		// Apply the same interceptor filter to the delta results.
		m.retainInterceptorFilteredArgs(deltaArgs)
		// OVERLAY: pass baseline + delta directly — no full map clone.
		areaContent = codegen.GenerateAreaConfigWithOverrides(
			m.globalBaselineArgs,
			deltaArgs,
			areaDiConfig,
			areaPreferenceOverrides,
			m.globalInterceptorMap,
		)
	}
	logx.Debugf(
		"Phase 7 area=%s delta (changed_keys=%d, affected=%d, extra_vt=%d): %v",
		area,
		len(changedHierarchyKeys)+len(changedPrefKeys),
		affectedCount,
		len(areaExtraVtNames),
		time.Since(tAreaDelta),
	)
	areaPath := filepath.Join(m.metadataRoot, area+".php")
	_, _ = codegen.WriteIfChanged(areaPath, areaContent)
	return areaDiConfig
}

// ---------------------------------------------------------------------------
// Small helpers
// ---------------------------------------------------------------------------

// extensionAttrRoots returns the module roots whose etc/extension_attributes.xml
// files are read: enabled registrar modules, or all discovered paths in
// legacy discovery.
func extensionAttrRoots(comps *ComponentPaths, modulePaths []string) []string {
	if comps == nil {
		return modulePaths
	}
	enabled := comps.EnabledModules()
	out := make([]string, 0, len(enabled))
	for _, m := range enabled {
		out = append(out, m.Path)
	}
	return out
}

// phpConstantsLookup runs bootstrapPhpConstants in the background.
type phpConstantsLookup struct {
	done   chan struct{}
	values map[string]string
}

func startPhpConstantsLookup(phpBin, magentoRoot string) *phpConstantsLookup {
	l := &phpConstantsLookup{done: make(chan struct{})}
	go func() {
		defer close(l.done)
		l.values = bootstrapPhpConstants(phpBin, magentoRoot)
	}()
	return l
}

func (l *phpConstantsLookup) wait() map[string]string {
	<-l.done
	return l.values
}

func runSortedSet(s map[string]struct{}) []string {
	out := make([]string, 0, len(s))
	for k := range s {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func runSortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ProgressBar is a minimal stand-in for indicatif's progress bar: it counts
// progress and logs start/finish at debug level.
type ProgressBar struct {
	length  uint64
	msg     string
	pos     atomic.Uint64
	started time.Time
}

func progressBar(length uint64, msg string) *ProgressBar {
	logx.Debugf("%s [0/%d]", msg, length)
	return &ProgressBar{length: length, msg: msg, started: time.Now()}
}

func (p *ProgressBar) inc(n uint64) { p.pos.Add(n) }

func (p *ProgressBar) finishWithMessage(m string) {
	logx.Debugf("%s [%d/%d] %v %s", p.msg, p.pos.Load(), p.length, time.Since(p.started), m)
}

func logPhaseElapsed(phase string, started time.Time) {
	elapsed := time.Since(started)
	logx.Infof(
		"%s elapsed: %.3fs (%d ms)",
		phase,
		elapsed.Seconds(),
		elapsed.Milliseconds(),
	)
	if pool := phpworker.Global(); pool != nil {
		s := pool.Stats()
		logx.Debugf(
			"%s: PHP workers so far: %d spawned, %d requests, %.3fs request time (summed over workers)",
			phase,
			s.Spawns,
			s.Requests,
			s.RequestTime.Seconds(),
		)
	}
}
