package phpextract

// Tier 3: PHP shell fallback extractor.
//
// Spawns `php -r '...'` to extract class info via JSON stdout.
// Used as last resort for files Tier 1 cannot handle (<0.5%).

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"github.com/yireo/go-di-compile/internal/logx"
)

// phpBin returns the path to the PHP binary. Can be overridden via FAST_DI_PHP env var.
func phpBin() string {
	if v, ok := os.LookupEnv("FAST_DI_PHP"); ok {
		return v
	}
	return "php"
}

var autoloadFile string

// SetAutoloadFile sets the Composer autoloader that Tier 3 loads before it
// requires a file, so parent classes and interfaces can be resolved.
func SetAutoloadFile(path string) {
	autoloadFile = path
}

// ExtractTier3 extracts class info by running a PHP reflection script.
func ExtractTier3(path string) ExtractResult {
	script := buildPhpScript(path)
	json, err := runPhp(script)
	if err != nil {
		logx.Warnf("Tier 3 fallback failed for %s: %s", path, err.Error())
		return ExtractResult{Status: ExtractPhpFallbackFailed, Err: err.Error()}
	}
	info, perr := parseJSONOutput(json, path)
	if perr != nil {
		return ExtractResult{Status: ExtractPhpFallbackFailed, Err: perr.Error()}
	}
	if info == nil {
		return ExtractResult{Status: ExtractNoClass}
	}
	return ExtractResult{Status: ExtractOK, Info: info}
}

// PHP script that reflects a class file and outputs JSON (split around the
// interpolated file path).
//
// Deviation from Rust: the Rust raw string contains `"$ns\\\\$name"`, which
// PHP evaluates to a double backslash in the FQCN (a latent bug masked by
// Tier 2). It is `"$ns\\$name"` here.
const phpScriptPrefix = `<?php
error_reporting(0);
$file = '`

const phpScriptSuffix = `';
$content = file_get_contents($file);
if (!$content) { echo json_encode(null); exit; }
// Extract namespace and class name via regex (fast)
$ns = '';
if (preg_match('/namespace\s+([\\\\\w]+)\s*[;{]/m', $content, $m)) {
    $ns = $m[1];
}
$kind = 'class';
$name = '';
$abstract = false;
$final = false;
if (preg_match('/^(abstract\s+)?class\s+(\w+)/m', $content, $m)) {
    $name = $m[2];
    $abstract = !empty($m[1]);
    $kind = 'class';
} elseif (preg_match('/^final\s+class\s+(\w+)/m', $content, $m)) {
    $name = $m[1];
    $final = true;
    $kind = 'class';
} elseif (preg_match('/^interface\s+(\w+)/m', $content, $m)) {
    $name = $m[1];
    $kind = 'interface';
} elseif (preg_match('/^trait\s+(\w+)/m', $content, $m)) {
    $name = $m[1];
    $kind = 'trait';
} elseif (preg_match('/^enum\s+(\w+)/m', $content, $m)) {
    echo json_encode(null);
    exit;
}
if (!$name) { echo json_encode(null); exit; }
$fqcn = $ns ? "$ns\\$name" : $name;
$extends = null;
if (preg_match('/extends\s+([\\\\\w]+)/', $content, $m)) {
    $extends = ltrim($m[1], '\\\\');
}
$implements = [];
if (preg_match('/implements\s+([\s\w\\\\,]+){/', $content, $m)) {
    foreach (preg_split('/,\s*/', trim($m[1])) as $iface) {
        $implements[] = ltrim(trim($iface), '\\\\');
    }
}
// Require the file to use reflection for constructor params; the autoloader
// resolves its parent classes and interfaces.
if ($autoload !== '' && is_file($autoload)) {
    require_once $autoload;
}
require_once $file;
$params = [];
try {
    $rc = new ReflectionClass($fqcn);
    $ctor = $rc->getConstructor();
    if ($ctor) {
        foreach ($ctor->getParameters() as $p) {
            $th = null;
            try {
                $type = $p->getType();
                if ($type && $type instanceof ReflectionNamedType) {
                    $th = $type->getName();
                }
            } catch(Throwable $e) {}
            $params[] = [
                'name' => $p->getName(),
                'type_hint' => $th,
                'is_optional' => $p->isOptional(),
                'is_variadic' => $p->isVariadic(),
                'is_promoted' => $p->isPromoted(),
                'is_primitive' => in_array($th, ['int','string','bool','float','array','callable','iterable','void','null','mixed','object']),
            ];
        }
    }
} catch(Throwable $e) {}
echo json_encode([
    'namespace' => $ns,
    'name' => $name,
    'fqcn' => $fqcn,
    'kind' => $kind,
    'extends' => $extends,
    'implements' => $implements,
    'is_abstract' => $abstract,
    'is_final' => $final,
    'params' => $params,
]);
`

func buildPhpScript(path string) string {
	pathStr := strings.ReplaceAll(strings.ToValidUTF8(path, "\uFFFD"), "'", "\\'")
	autoload := strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(strings.ToValidUTF8(autoloadFile, "\uFFFD"))
	return phpScriptPrefix + pathStr + "';\n$autoload = '" + autoload + phpScriptSuffix
}

func runPhp(script string) (string, error) {
	// Deviation from Rust: `php -r` rejects a leading `<?php` open tag (the Rust
	// Tier 3 always failed with a parse error, masked by Tier 2). Tier 2 is not
	// ported, so strip the tag to make the fallback functional.
	script = strings.TrimPrefix(script, "<?php\n")
	cmd := exec.Command(phpBin(), "-r", script)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		if _, ok := err.(*exec.ExitError); !ok {
			return "", fmt.Errorf("Failed to spawn php: %v", err)
		}
	}
	if !cmd.ProcessState.Success() {
		stderrStr := strings.ToValidUTF8(stderr.String(), "\uFFFD")
		return "", fmt.Errorf("php exited %s: %s", exitStatusString(cmd.ProcessState), stderrStr)
	}
	return strings.ToValidUTF8(stdout.String(), "\uFFFD"), nil
}

// exitStatusString mimics Rust's `ExitStatus` Display on unix.
func exitStatusString(ps *os.ProcessState) string {
	if ws, ok := ps.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return fmt.Sprintf("signal: %d", int(ws.Signal()))
	}
	return fmt.Sprintf("exit status: %d", ps.ExitCode())
}

func parseJSONOutput(json string, path string) (*ClassInfo, error) {
	trimmed := strings.TrimSpace(json)
	if trimmed == "null" || trimmed == "" {
		return nil, nil
	}
	// Manual JSON parsing: we expect a flat object with known fields from our
	// PHP script above.
	return parseClassJSON(trimmed, path)
}

func parseClassJSON(json string, path string) (*ClassInfo, error) {
	namespace, _ := extractJSONStr(json, "namespace")
	name, _ := extractJSONStr(json, "name")
	if name == "" {
		return nil, nil
	}
	fqcn, ok := extractJSONStr(json, "fqcn")
	if !ok {
		if namespace == "" {
			fqcn = name
		} else {
			fqcn = namespace + "\\" + name
		}
	}
	kindStr, ok := extractJSONStr(json, "kind")
	if !ok {
		kindStr = "class"
	}
	var kind ClassKind
	switch kindStr {
	case "interface":
		kind = KindInterface
	case "trait":
		kind = KindTrait
	default:
		kind = KindClass
	}
	isAbstract := strings.Contains(json, `"is_abstract":true`)
	isFinal := strings.Contains(json, `"is_final":true`)
	var extends *string
	if e, ok := extractJSONStr(json, "extends"); ok {
		extends = StrPtr(e)
	}

	// Parse params array (simplified)
	params := parseParamsArray(json)

	var constructor *Constructor
	if len(params) > 0 {
		constructor = &Constructor{Params: params}
	}

	return &ClassInfo{
		Path:          path,
		Namespace:     namespace,
		Name:          name,
		Fqcn:          fqcn,
		Kind:          kind,
		Extends:       extends,
		Implements:    []string{}, // simplified — full impl would parse array
		Constructor:   constructor,
		IsAbstract:    isAbstract,
		IsFinal:       isFinal,
		PublicMethods: []MethodSignature{}, // Tier 3 doesn't extract methods
	}, nil
}

// extractJSONStr extracts a string field from a JSON object string. Very simple, no deps.
func extractJSONStr(json string, field string) (string, bool) {
	key := `"` + field + `":`
	pos := strings.Index(json, key)
	if pos < 0 {
		return "", false
	}
	after := strings.TrimLeftFunc(json[pos+len(key):], isRustWhitespace)
	if strings.HasPrefix(after, `"`) {
		after = after[1:]
		end, ok := findJSONStringEnd(after)
		if !ok {
			return "", false
		}
		return unescapeJSON(after[:end]), true
	}
	return "", false
}

func isRustWhitespace(r rune) bool {
	switch r {
	case ' ', '\t', '\n', '\v', '\f', '\r', 0x85, 0xA0, 0x1680, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000:
		return true
	}
	return r >= 0x2000 && r <= 0x200A
}

func findJSONStringEnd(s string) (int, bool) {
	i := 0
	for i < len(s) {
		switch s[i] {
		case '\\':
			i += 2
		case '"':
			return i, true
		default:
			i++
		}
	}
	return 0, false
}

func unescapeJSON(s string) string {
	s = strings.ReplaceAll(s, `\\`, `\`)
	s = strings.ReplaceAll(s, `\"`, `"`)
	s = strings.ReplaceAll(s, `\n`, "\n")
	s = strings.ReplaceAll(s, `\r`, "\r")
	s = strings.ReplaceAll(s, `\t`, "\t")
	return s
}

func parseParamsArray(json string) []ConstructorParam {
	// Find "params":[ ... ] and parse each {name, type_hint, ...} object
	marker := `"params":[`
	idx := strings.Index(json, marker)
	if idx < 0 {
		return []ConstructorParam{}
	}
	paramsJSON := json[idx+len(marker):]

	params := []ConstructorParam{}
	depth := 1
	objStart := -1
	i := 0

loop:
	for i < len(paramsJSON) && depth > 0 {
		switch c := paramsJSON[i]; {
		case c == '{' && depth == 1:
			objStart = i
			depth++
			i++
		case c == '{':
			depth++
			i++
		case c == '}':
			depth--
			if depth == 1 {
				if objStart >= 0 {
					obj := paramsJSON[objStart : i+1]
					name, _ := extractJSONStr(obj, "name")
					if name != "" {
						var typeHint *string
						if th, ok := extractJSONStr(obj, "type_hint"); ok {
							typeHint = StrPtr(th)
						}
						isOptional := strings.Contains(obj, `"is_optional":true`)
						isVariadic := strings.Contains(obj, `"is_variadic":true`)
						isPromoted := strings.Contains(obj, `"is_promoted":true`)
						isPrimitive := true
						if typeHint != nil {
							isPrimitive = tier3IsPrimitiveType(*typeHint)
						}
						params = append(params, ConstructorParam{
							Name:         name,
							TypeHint:     typeHint,
							IsOptional:   isOptional,
							DefaultValue: nil,
							IsPrimitive:  isPrimitive,
							IsVariadic:   isVariadic,
							IsPromoted:   isPromoted,
						})
					}
				}
				objStart = -1
			} else if depth == 0 {
				break loop
			}
			i++
		case c == ']' && depth == 1:
			break loop
		default:
			i++
		}
	}

	return params
}

func tier3IsPrimitiveType(t string) bool {
	switch t {
	case "int", "integer", "float", "double", "string", "bool", "boolean", "array",
		"callable", "iterable", "void", "null", "mixed", "never", "true", "false",
		"object", "self", "static", "parent":
		return true
	}
	return false
}

// No unit tests for tier3 in Rust — requires PHP runtime, tested via integration tests.
