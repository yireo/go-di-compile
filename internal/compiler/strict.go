package compiler

import (
	"bufio"
	"bytes"
	_ "embed"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/yireo/go-di-compile/internal/dixml"
	"github.com/yireo/go-di-compile/internal/fsutil"
	"github.com/yireo/go-di-compile/internal/logx"
	"github.com/yireo/go-di-compile/internal/ojson"
	"github.com/yireo/go-di-compile/internal/par"
	"github.com/yireo/go-di-compile/internal/phpextract"
	"github.com/yireo/go-di-compile/internal/resolver"
)

// --strict: checks for the conditions that make bin/magento setup:di:compile
// fail, so that a passing go-di-compile run also means a passing PHP compile.
// Class loading, constructor integrity and XML schema checks run Magento's
// own PHP code; the rest is decided from the scan and the PHP runtime.

//go:embed strict.php
var strictPHP string

const (
	diXsdUrn                  = "urn:magento:framework:ObjectManager/etc/config.xsd"
	extensionAttributesXsdUrn = "urn:magento:framework:Api/etc/extension_attributes.xsd"
)

type strictIssue struct {
	subject string
	message string
}

func (i strictIssue) String() string { return i.subject + ": " + i.message }

type strictInputs struct {
	phpBin             string
	magentoRoot        string
	setupPath          string
	classMap           map[string]*phpextract.ClassInfo
	extractionIssues   []strictIssue
	diXmlFiles         []string
	extensionAttrFiles []string
	globalDiConfig     *dixml.DiConfig
	areaConfigs        []*dixml.DiConfig
	fullDiConfig       *dixml.DiConfig
	factories          []resolver.FactorySpec
	proxies            []resolver.ProxySpec
	definitions        map[string]struct{}
	// generatedCodeDir holds the factories, proxies and other classes this run
	// generates, so ConstructorIntegrity can load them before they are written.
	generatedCodeDir string
	// checkPreferences is set when the installed setup code rejects missing
	// preference targets (Magento 2.4.8+).
	checkPreferences bool
	// allowDuplicateTypes ignores the XSD uniqueType constraint in di.xml files.
	allowDuplicateTypes bool
}

// magentoChecksPreferences reports whether the installed
// Compiler\Config\Reader fails on preferences whose target does not exist.
// Older releases (2.4.7 and before) accept any preference.
func magentoChecksPreferences(setupPath string) bool {
	src, err := fsutil.ReadFile(filepath.Join(setupPath, "src/Magento/Setup/Module/Di/Compiler/Config/Reader.php"))
	if err != nil {
		return false
	}
	return bytes.Contains(src, []byte("but the latter does not exist"))
}

// runStrictChecks returns every problem found, sorted.
func runStrictChecks(in strictInputs) []strictIssue {
	issues := append([]strictIssue(nil), in.extractionIssues...)

	type request struct {
		line    string
		subject string
		check   func(resp *ojson.Value) (string, bool) // message, isIssue
		// subjectOf, when set, may name a more precise subject from the response.
		subjectOf func(resp *ojson.Value) string
	}
	var reqs []request
	errorOf := func(resp *ojson.Value) (string, bool) {
		if msg, ok := resp.Get("error").AsString(); ok {
			return msg, true
		}
		return "", false
	}

	// XML: well-formedness and schema.
	// Magento never validates a single di.xml file: it merges the files of a
	// scope by id attribute and validates the merged document. So schema
	// errors of one di.xml file are only warnings, and the merged document of
	// each scope decides, as in Config\Reader\Filesystem.
	mergedXmlOf := func(file string) func(resp *ojson.Value) (string, bool) {
		return func(resp *ojson.Value) (string, bool) {
			warnings := resp.Get("warnings")
			if warnings == nil || warnings.Kind != ojson.Array {
				return errorOf(resp)
			}
			for _, w := range warnings.Arr {
				if msg, ok := w.AsString(); ok {
					logx.Warnf("%s: %s", file, strings.TrimSpace(msg))
				}
			}
			return errorOf(resp)
		}
	}
	ignoredConstraint := ""
	if in.allowDuplicateTypes {
		ignoredConstraint = "uniqueType"
	}
	diXmlSuffix := "\t1"
	if ignoredConstraint != "" {
		diXmlSuffix += "\t" + ignoredConstraint
	}
	for _, f := range in.diXmlFiles {
		reqs = append(reqs, request{line: "xml\t" + f + "\t" + diXsdUrn + diXmlSuffix, subject: f, check: mergedXmlOf(f)})
	}
	for _, scope := range diXmlScopes(in.magentoRoot, in.diXmlFiles) {
		scope := scope
		reqs = append(reqs, request{
			line:    "xmlmerge\t" + diXsdUrn + "\t" + ignoredConstraint + "\t" + strings.Join(scope.files, "\t"),
			subject: scope.files[len(scope.files)-1],
			check: func(resp *ojson.Value) (string, bool) {
				msg, bad := errorOf(resp)
				if !bad {
					return "", false
				}
				return fmt.Sprintf("merged di.xml of scope %q: %s", scope.name, msg), true
			},
			subjectOf: func(resp *ojson.Value) string {
				file, _ := resp.Get("file").AsString()
				return file
			},
		})
	}
	for _, f := range in.extensionAttrFiles {
		reqs = append(reqs, request{line: "xml\t" + f + "\t" + extensionAttributesXsdUrn, subject: f, check: errorOf})
	}

	// Classes: load every scanned class like ClassesScanner and run
	// ConstructorIntegrity on application and library classes.
	fqcns := make([]string, 0, len(in.classMap))
	for fqcn, info := range in.classMap {
		if info != nil && info.Path != "" {
			fqcns = append(fqcns, fqcn)
		}
	}
	sort.Slice(fqcns, func(i, j int) bool {
		pi, pj := in.classMap[fqcns[i]].Path, in.classMap[fqcns[j]].Path
		if pi != pj {
			return pi < pj
		}
		return fqcns[i] < fqcns[j]
	})
	setupPrefix := strings.TrimRight(in.setupPath, "/") + "/"
	for _, fqcn := range fqcns {
		info := in.classMap[fqcn]
		validate := "1"
		if in.setupPath != "" && strings.HasPrefix(info.Path, setupPrefix) {
			validate = "0"
		}
		reqs = append(reqs, request{line: "class\t" + fqcn + "\t" + info.Path + "\t" + validate, subject: fqcn, check: errorOf})
	}

	// Referenced classes that must exist.
	exists := map[string]string{} // class → why it is needed
	need := func(class, why string) {
		class = strings.TrimLeft(strings.TrimSpace(class), "\\")
		if class == "" {
			return
		}
		if _, ok := exists[class]; !ok {
			exists[class] = why
		}
	}
	for _, owner := range sortedPluginOwners(in.fullDiConfig) {
		for _, p := range in.fullDiConfig.Plugins[owner] {
			if p.Disabled || p.TypeName == "" {
				continue
			}
			pluginType := in.fullDiConfig.GetInstanceType(p.TypeName)
			need(pluginType, fmt.Sprintf("Plugin class %s (plugin %q on %s) doesn't exist", pluginType, p.Name, owner))
		}
	}
	for _, f := range in.factories {
		need(f.TargetFqcn, fmt.Sprintf("Invalid Factory for nonexistent class %s (%s)", f.TargetFqcn, f.FactoryFqcn))
	}
	for _, p := range in.proxies {
		need(p.TargetFqcn, fmt.Sprintf("Invalid proxy class for %s", p.TargetFqcn))
	}
	for _, class := range sortedKeysOf(exists) {
		why := exists[class]
		reqs = append(reqs, request{line: "exists\t" + class, subject: class, check: func(resp *ojson.Value) (string, bool) {
			if msg, ok := errorOf(resp); ok {
				return msg, true
			}
			if ok, _ := resp.Get("exists").AsBool(); !ok {
				return why, true
			}
			return "", false
		}})
	}

	// Preferences: Compiler\Config\Reader requires the target to exist and to
	// be part of the compiled definitions (or come from a PHP extension).
	type prefCheck struct{ from, to string }
	var prefs []prefCheck
	seenPref := map[string]struct{}{}
	prefConfigs := append([]*dixml.DiConfig{in.globalDiConfig}, in.areaConfigs...)
	if !in.checkPreferences {
		prefConfigs = nil
	}
	for _, cfg := range prefConfigs {
		for _, from := range runSortedKeys(cfg.Preferences) {
			fromN := strings.TrimLeft(from, "\\")
			if _, known := in.definitions[fromN]; !known {
				continue
			}
			to := strictResolvePreference(fromN, cfg, in.globalDiConfig)
			if to == fromN {
				continue
			}
			if _, isVt := cfg.VirtualTypes[to]; isVt {
				continue
			}
			if _, isVt := in.globalDiConfig.VirtualTypes[to]; isVt {
				continue
			}
			key := fromN + "\x00" + to
			if _, dup := seenPref[key]; dup {
				continue
			}
			seenPref[key] = struct{}{}
			if info, ok := in.classMap[to]; ok && (info.Kind == phpextract.KindClass || info.Kind == phpextract.KindAbstractClass) {
				continue
			}
			if _, ok := in.definitions[to]; ok {
				if info, scanned := in.classMap[to]; !scanned || info.Kind == phpextract.KindClass || info.Kind == phpextract.KindAbstractClass {
					continue
				}
			}
			prefs = append(prefs, prefCheck{fromN, to})
		}
	}
	for _, pc := range prefs {
		pc := pc
		reqs = append(reqs, request{line: "pref\t" + pc.to, subject: pc.from, check: func(resp *ojson.Value) (string, bool) {
			if msg, ok := errorOf(resp); ok {
				return msg, true
			}
			if ok, _ := resp.Get("exists").AsBool(); !ok {
				return fmt.Sprintf("Preference declared for %q as %q, but the latter does not exist", pc.from, pc.to), true
			}
			if internal, _ := resp.Get("internal").AsBool(); internal {
				return "", false
			}
			return fmt.Sprintf("Preference declared for %q as %q, but the latter has not been included in dependency injection compilation", pc.from, pc.to), true
		}})
	}

	lines := make([]string, len(reqs))
	for i, r := range reqs {
		lines[i] = r.line
	}
	responses := runStrictPhp(in.phpBin, in.magentoRoot, in.generatedCodeDir, lines)
	for i, r := range reqs {
		if msg, bad := r.check(responses[i]); bad {
			subject := r.subject
			if r.subjectOf != nil {
				if s := r.subjectOf(responses[i]); s != "" {
					subject = s
				}
			}
			issues = append(issues, strictIssue{subject: subject, message: msg})
		}
	}
	sort.SliceStable(issues, func(i, j int) bool {
		if issues[i].subject != issues[j].subject {
			return issues[i].subject < issues[j].subject
		}
		return issues[i].message < issues[j].message
	})
	return issues
}

type diXmlScope struct {
	name  string
	files []string
}

// diXmlScopes groups di.xml files the way Magento reads and validates them:
// app/etc/di.xml (primary), the modules' etc/di.xml (global) and each area's
// etc/<area>/di.xml, keeping the given merge order within each scope. Files in
// any other place are validated on their own.
func diXmlScopes(magentoRoot string, files []string) []diXmlScope {
	primary := filepath.Join(magentoRoot, "app/etc/di.xml")
	var scopes []diXmlScope
	index := map[string]int{}
	add := func(name, file string) {
		i, ok := index[name]
		if !ok {
			i = len(scopes)
			index[name] = i
			scopes = append(scopes, diXmlScope{name: name})
		}
		scopes[i].files = append(scopes[i].files, file)
	}
	for _, file := range files {
		dir := filepath.Dir(file)
		switch {
		case filepath.Clean(file) == filepath.Clean(primary):
			add("primary", file)
		case filepath.Base(file) != "di.xml":
			add(file, file)
		case filepath.Base(dir) == "etc":
			add("global", file)
		case filepath.Base(filepath.Dir(dir)) == "etc":
			add(filepath.Base(dir), file)
		default:
			add(file, file)
		}
	}
	return scopes
}

// strictResolvePreference follows a preference chain through an area config
// layered over the global config.
func strictResolvePreference(from string, area, global *dixml.DiConfig) string {
	current := from
	seen := map[string]struct{}{}
	for {
		if _, loop := seen[current]; loop {
			return current
		}
		seen[current] = struct{}{}
		next, ok := area.Preferences[current]
		if !ok {
			next, ok = global.Preferences[current]
		}
		next = strings.TrimLeft(strings.TrimSpace(next), "\\")
		if !ok || next == "" || next == current {
			return current
		}
		current = next
	}
}

// strictProc is one running strict.php process.
type strictProc struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	writer *bufio.Writer
	reader *bufio.Reader
}

func startStrictProc(phpBin, script, magentoRoot, codeDir string) (*strictProc, error) {
	cmd := exec.Command(phpBin, "-d", "display_errors=0", "-d", "memory_limit=-1", script, magentoRoot, codeDir)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &strictProc{cmd: cmd, stdin: stdin, writer: bufio.NewWriter(stdin), reader: bufio.NewReaderSize(stdout, 1<<16)}, nil
}

func (p *strictProc) request(line string) (string, bool) {
	if _, err := p.writer.WriteString(line + "\n"); err != nil {
		return "", false
	}
	if err := p.writer.Flush(); err != nil {
		return "", false
	}
	resp, err := p.reader.ReadString('\n')
	if err != nil && resp == "" {
		return "", false
	}
	return strings.TrimRight(resp, "\n"), true
}

func (p *strictProc) stop() {
	_ = p.stdin.Close()
	if p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
	_ = p.cmd.Wait()
}

// runStrictPhp answers every request line with strict.php, using one process
// per job. A process that dies (PHP fatal error) is replaced; its current
// request is retried once on a fresh process before it is reported.
func runStrictPhp(phpBin, magentoRoot, codeDir string, lines []string) []*ojson.Value {
	out := make([]*ojson.Value, len(lines))
	if len(lines) == 0 {
		return out
	}
	scriptFile, err := os.CreateTemp("", "go-di-compile-strict-*.php")
	if err != nil {
		for i := range out {
			out[i] = strictErrorValue("cannot write strict helper: " + err.Error())
		}
		return out
	}
	script := scriptFile.Name()
	_, _ = scriptFile.WriteString(strictPHP)
	_ = scriptFile.Close()
	defer os.Remove(script)

	workers := par.Jobs()
	if workers > len(lines) {
		workers = len(lines)
	}
	// Contiguous chunks keep files of one module in the same process, the
	// way ClassesScanner loads them.
	chunk := (len(lines) + workers - 1) / workers
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		start, end := w*chunk, (w+1)*chunk
		if start >= len(lines) {
			break
		}
		if end > len(lines) {
			end = len(lines)
		}
		wg.Add(1)
		go func(start, end int) {
			defer wg.Done()
			var proc *strictProc
			defer func() {
				if proc != nil {
					proc.stop()
				}
			}()
			for i := start; i < end; i++ {
				var resp string
				ok := false
				for attempt := 0; attempt < 2 && !ok; attempt++ {
					if proc == nil {
						started, startErr := startStrictProc(phpBin, script, magentoRoot, codeDir)
						if startErr != nil {
							break
						}
						proc = started
					}
					resp, ok = proc.request(lines[i])
					if !ok || strings.Contains(resp, `"PHP fatal error`) {
						// The process is gone (or about to be): replace it.
						proc.stop()
						proc = nil
					}
				}
				if !ok {
					out[i] = strictErrorValue("PHP process crashed while handling this request")
					continue
				}
				v, perr := ojson.ParseString(resp)
				if perr != nil || v.Kind != ojson.Object {
					out[i] = strictErrorValue("unexpected PHP output: " + resp)
					continue
				}
				out[i] = v
			}
		}(start, end)
	}
	wg.Wait()
	return out
}

func strictErrorValue(msg string) *ojson.Value {
	v := ojson.NewObject()
	v.Set("error", ojson.NewString(msg))
	return v
}

func sortedPluginOwners(cfg *dixml.DiConfig) []string {
	out := make([]string, 0, len(cfg.Plugins))
	for k := range cfg.Plugins {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedKeysOf(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// reportStrictIssues prints the issues and returns the exit code.
func reportStrictIssues(issues []strictIssue) int {
	if len(issues) == 0 {
		logx.Infof("Strict checks passed")
		return 0
	}
	shown := len(issues)
	if shown > 50 {
		shown = 50
	}
	for _, issue := range issues[:shown] {
		logx.Errorf("%s", issue.String())
	}
	if len(issues) > shown {
		logx.Errorf("... %d more strict issue(s)", len(issues)-shown)
	}
	fmt.Fprintf(os.Stderr,
		"error: %d problem(s) that bin/magento setup:di:compile would reject (--strict)\n",
		len(issues))
	return 1
}

// strictDefinitions approximates Magento's compiled definitions: every
// scanned type plus every class this run generates.
func strictDefinitions(
	classMap map[string]*phpextract.ClassInfo,
	interceptors []resolver.InterceptorSpec,
	factories []resolver.FactorySpec,
	proxies []resolver.ProxySpec,
) map[string]struct{} {
	out := make(map[string]struct{}, len(classMap)+len(factories)+len(proxies)+len(interceptors))
	for k := range classMap {
		out[k] = struct{}{}
	}
	for _, s := range interceptors {
		out[strings.TrimLeft(s.Fqcn, "\\")+"\\Interceptor"] = struct{}{}
	}
	for _, s := range factories {
		out[strings.TrimLeft(s.FactoryFqcn, "\\")] = struct{}{}
	}
	for _, s := range proxies {
		out[strings.TrimLeft(s.ProxyFqcn, "\\")] = struct{}{}
	}
	return out
}

// strictSetupPath returns the real setup path, to compare with the real
// paths of scanned files.
func strictSetupPath(comps *ComponentPaths, magentoRoot string) string {
	p := filepath.Join(magentoRoot, "setup")
	if comps != nil && comps.Setup != "" {
		p = comps.Setup
	}
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return p
}
