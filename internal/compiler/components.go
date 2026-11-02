package compiler

import (
	"os/exec"
	"regexp"
	"strings"

	"github.com/yireo/go-di-compile/internal/logx"
	"github.com/yireo/go-di-compile/internal/ojson"
)

// NamedPath is a component name with its registered path.
type NamedPath struct {
	Name string
	Path string
}

// ComponentPaths is what Magento's own setup:di:compile works from: the
// ComponentRegistrar module/library paths, the setup path and the module
// statuses from the deployment config (app/etc/config.php + env.php).
type ComponentPaths struct {
	Modules   []NamedPath // registrar order
	Libraries []string
	Setup     string
	// Statuses lists every module from the deployment config in its
	// configured order. Nil when the deployment config could not be read.
	Statuses []NamedStatus
}

// NamedStatus is a module name with its deployment-config status.
type NamedStatus struct {
	Name   string
	Status int
}

// EnabledModules mirrors DiCompileCommand: a module is compiled only when its
// deployment-config status is exactly 1.
func (c *ComponentPaths) EnabledModules() []NamedPath {
	status := make(map[string]int, len(c.Statuses))
	for _, s := range c.Statuses {
		status[s.Name] = s.Status
	}
	out := make([]NamedPath, 0, len(c.Modules))
	for _, m := range c.Modules {
		if status[m.Name] == 1 {
			out = append(out, m)
		}
	}
	return out
}

// ModuleOrder returns the enabled-module order map in the same shape as
// loadModuleOrderFromConfigPhp: the index counts every configured module,
// enabled or not, but only enabled modules are present.
func (c *ComponentPaths) ModuleOrder() map[string]int {
	out := make(map[string]int, len(c.Statuses))
	for idx, s := range c.Statuses {
		if s.Status == 1 {
			if _, dup := out[s.Name]; !dup {
				out[s.Name] = idx
			}
		}
	}
	return out
}

// ScanRoots returns the paths Magento compiles: enabled modules, libraries
// and the setup path.
func (c *ComponentPaths) ScanRoots() []string {
	enabled := c.EnabledModules()
	roots := make([]string, 0, len(enabled)+len(c.Libraries)+1)
	for _, m := range enabled {
		roots = append(roots, m.Path)
	}
	roots = append(roots, c.Libraries...)
	if c.Setup != "" {
		roots = append(roots, c.Setup)
	}
	return roots
}

// ExcludePatterns returns DiCompileCommand's excludedPathsList as PHP regex
// strings (with `#` delimiters), grouped as application/framework/setup.
func (c *ComponentPaths) ExcludePatterns() (application, framework, setup []string) {
	enabled := c.EnabledModules()
	paths := make([]string, 0, len(enabled))
	for _, m := range enabled {
		paths = append(paths, m.Path)
	}
	application = buildSetupExcludedModulePatterns(paths)
	framework = buildSetupExcludedLibraryPatterns(c.Libraries)
	setup = []string{buildSetupExcludedSetupPattern(c.Setup)}
	return
}

// ExcludeMatcher compiles ExcludePatterns into a predicate over real file
// paths, mirroring ClassesScanner::isExclude.
func (c *ComponentPaths) ExcludeMatcher() func(path string) bool {
	application, framework, setup := c.ExcludePatterns()
	var res []*regexp.Regexp
	for _, group := range [][]string{application, framework, setup} {
		for _, p := range group {
			re, err := compilePhpHashRegex(p)
			if err != nil {
				logx.Warnf("cannot compile exclude pattern %q: %v", p, err)
				continue
			}
			res = append(res, re)
		}
	}
	return func(path string) bool {
		// Every pattern ends in a literal "/Test" or "/tests".
		if !strings.Contains(path, "/Test") && !strings.Contains(path, "/tests") {
			return false
		}
		for _, re := range res {
			if re.MatchString(path) {
				return true
			}
		}
		return false
	}
}

// compilePhpHashRegex compiles a `#...#` delimited PCRE pattern built by the
// setup pattern helpers (no modifiers) as a Go regexp.
func compilePhpHashRegex(p string) (*regexp.Regexp, error) {
	if len(p) >= 2 && p[0] == '#' && p[len(p)-1] == '#' {
		p = p[1 : len(p)-1]
	}
	return regexp.Compile(p)
}

const componentPathsScript = `
$root = rtrim((string)($argv[1] ?? ''), '/');
if ($root === '' || !is_file($root . '/app/bootstrap.php')) {
    echo 'null';
    return;
}
require $root . '/app/bootstrap.php';
$registrar = new \Magento\Framework\Component\ComponentRegistrar();
$modules = [];
foreach ($registrar->getPaths(\Magento\Framework\Component\ComponentRegistrar::MODULE) as $name => $path) {
    $modules[] = [(string)$name, (string)$path];
}
$libraries = array_values($registrar->getPaths(\Magento\Framework\Component\ComponentRegistrar::LIBRARY));
$dirList = new \Magento\Framework\App\Filesystem\DirectoryList($root);
$setupPath = $dirList->getPath(\Magento\Framework\App\Filesystem\DirectoryList::SETUP);
$statuses = null;
try {
    $reader = new \Magento\Framework\App\DeploymentConfig\Reader(
        $dirList,
        new \Magento\Framework\Filesystem\DriverPool(),
        new \Magento\Framework\Config\File\ConfigFilePool()
    );
    $config = $reader->load();
    if (isset($config['modules']) && is_array($config['modules'])) {
        $statuses = [];
        foreach ($config['modules'] as $name => $status) {
            $statuses[] = [(string)$name, (int)$status];
        }
    }
} catch (\Throwable $e) {
    $statuses = null;
}
echo json_encode(
    ['modules' => $modules, 'libraries' => $libraries, 'setup' => $setupPath, 'statuses' => $statuses],
    JSON_UNESCAPED_SLASHES
);
`

// componentLookup runs the PHP component-path script in the background so
// that its bootstrap cost overlaps with other startup work.
type componentLookup struct {
	done  chan struct{}
	paths ComponentPaths
	ok    bool
}

func startComponentLookup(magentoRoot, phpBin string) *componentLookup {
	l := &componentLookup{done: make(chan struct{})}
	go func() {
		defer close(l.done)
		l.paths, l.ok = loadComponentPathsFromPhp(magentoRoot, phpBin)
	}()
	return l
}

// wait blocks until the lookup finished. ok=false when PHP could not
// bootstrap Magento; callers then fall back to filesystem discovery.
func (l *componentLookup) wait() (*ComponentPaths, bool) {
	if l == nil {
		return nil, false
	}
	<-l.done
	if !l.ok {
		return nil, false
	}
	return &l.paths, true
}

func loadComponentPathsFromPhp(magentoRoot, phpBin string) (ComponentPaths, bool) {
	stdout, err := exec.Command(phpBin, "-r", componentPathsScript, magentoRoot).Output()
	if err != nil {
		return ComponentPaths{}, false
	}
	trimmed := strings.TrimSpace(strings.ToValidUTF8(string(stdout), "\uFFFD"))
	if start := strings.IndexByte(trimmed, '{'); start > 0 {
		trimmed = trimmed[start:]
	}
	if end := strings.LastIndexByte(trimmed, '}'); end >= 0 && end < len(trimmed)-1 {
		trimmed = trimmed[:end+1]
	}
	return parseComponentPaths(trimmed)
}

func parseComponentPaths(s string) (ComponentPaths, bool) {
	v, err := ojson.ParseString(s)
	if err != nil || v.Kind != ojson.Object {
		return ComponentPaths{}, false
	}
	var out ComponentPaths
	mods := v.Get("modules")
	if mods == nil || mods.Kind != ojson.Array {
		return ComponentPaths{}, false
	}
	for _, item := range mods.Arr {
		if item.Kind != ojson.Array || len(item.Arr) != 2 {
			return ComponentPaths{}, false
		}
		name, ok1 := item.Arr[0].AsString()
		path, ok2 := item.Arr[1].AsString()
		if !ok1 || !ok2 {
			return ComponentPaths{}, false
		}
		out.Modules = append(out.Modules, NamedPath{Name: name, Path: path})
	}
	libs := v.Get("libraries")
	if libs == nil || libs.Kind != ojson.Array {
		return ComponentPaths{}, false
	}
	for _, item := range libs.Arr {
		p, ok := item.AsString()
		if !ok {
			return ComponentPaths{}, false
		}
		out.Libraries = append(out.Libraries, p)
	}
	setup, ok := v.Get("setup").AsString()
	if !ok {
		return ComponentPaths{}, false
	}
	out.Setup = setup
	if st := v.Get("statuses"); st != nil && st.Kind == ojson.Array {
		out.Statuses = []NamedStatus{}
		for _, item := range st.Arr {
			if item.Kind != ojson.Array || len(item.Arr) != 2 {
				continue
			}
			name, ok := item.Arr[0].AsString()
			if !ok {
				continue
			}
			status, ok := item.Arr[1].AsInt64()
			if !ok {
				continue
			}
			out.Statuses = append(out.Statuses, NamedStatus{Name: name, Status: int(status)})
		}
	}
	return out, true
}
