package compiler

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/yireo/go-di-compile/internal/dixml"
	"github.com/yireo/go-di-compile/internal/fsutil"
	"github.com/yireo/go-di-compile/internal/phpextract"
)

// ConstructorIntegrityViolation is a Magento-style constructor integrity error.
type ConstructorIntegrityViolation struct {
	ClassName string
	Message   string
}

// String mirrors the Rust Display impl (prints the message).
func (v ConstructorIntegrityViolation) String() string {
	return v.Message
}

// ParentCallArg is one argument of a `parent::__construct(...)` call.
type ParentCallArg struct {
	Name     *string
	Variable *string
}

func validateConstructorIntegrity(classMap map[string]*phpextract.ClassInfo) []ConstructorIntegrityViolation {
	violations := []ConstructorIntegrityViolation{}

	for _, info := range classMap {
		if info.Extends == nil {
			continue
		}
		parentName := strings.TrimLeft(*info.Extends, "\\")
		parentInfo, ok := classMap[parentName]
		if !ok {
			continue
		}
		parentCtor := parentInfo.Constructor
		if parentCtor == nil {
			continue
		}
		if len(parentCtor.Params) == 0 {
			continue
		}
		// Guard: only read the child source file if the parent actually has an
		// object/iterable param that needs validation. Rare in practice.
		anyPseudo := false
		for i := range parentCtor.Params {
			if isMagentoNamespaceResolvedPseudoType(parentCtor.Params[i].TypeHint) {
				anyPseudo = true
				break
			}
		}
		if !anyPseudo {
			continue
		}
		childCtor := info.Constructor
		if childCtor == nil {
			continue
		}
		callArgs, ok := extractParentConstructorCallArgs(info)
		if !ok {
			continue
		}

		childParamsByName := make(map[string]*phpextract.ConstructorParam, len(childCtor.Params))
		for i := range childCtor.Params {
			childParamsByName[childCtor.Params[i].Name] = &childCtor.Params[i]
		}
		namedCallArgs := map[string]*ParentCallArg{}
		for i := range callArgs {
			if callArgs[i].Name != nil {
				namedCallArgs[*callArgs[i].Name] = &callArgs[i]
			}
		}

		for index := range parentCtor.Params {
			requiredArg := &parentCtor.Params[index]
			if !isMagentoNamespaceResolvedPseudoType(requiredArg.TypeHint) {
				continue
			}
			callArg, found := namedCallArgs[requiredArg.Name]
			if !found {
				if index < len(callArgs) {
					callArg = &callArgs[index]
				} else {
					callArg = nil
				}
			}
			if callArg == nil {
				if !requiredArg.IsOptional {
					violations = append(violations, ConstructorIntegrityViolation{
						ClassName: info.Fqcn,
						Message: fmt.Sprintf(
							"Missed required argument %s in parent::__construct call. File: %s",
							requiredArg.Name,
							info.Path,
						),
					})
				}
				continue
			}
			if callArg.Variable == nil {
				continue
			}
			variableName := *callArg.Variable
			var requiredType, actualType *string
			if t, ok := magentoConstructorParamType(parentInfo, requiredArg); ok {
				requiredType = &t
			}
			if actualArg, ok := childParamsByName[variableName]; ok {
				if t, ok := magentoConstructorParamType(info, actualArg); ok {
					actualType = &t
				}
			}

			if constructorTypesCompatible(requiredType, actualType, classMap) {
				continue
			}

			violations = append(violations, ConstructorIntegrityViolation{
				ClassName: info.Fqcn,
				Message: fmt.Sprintf(
					"Incompatible argument type: Required type: %s. Actual type: %s; File: %s",
					phpextract.StrOr(requiredType, ""),
					phpextract.StrOr(actualType, ""),
					info.Path,
				),
			})
		}
	}

	sort.SliceStable(violations, func(i, j int) bool {
		a, b := violations[i], violations[j]
		if a.ClassName != b.ClassName {
			return a.ClassName < b.ClassName
		}
		return a.Message < b.Message
	})
	return violations
}

func isMagentoNamespaceResolvedPseudoType(typeHint *string) bool {
	if typeHint == nil {
		return false
	}
	normalized := strings.TrimLeft(strings.TrimLeft(strings.TrimSpace(*typeHint), "?"), "\\")
	return normalized == "object" || normalized == "iterable"
}

// Mirrors Magento\Framework\Code\Reader\ScalarTypesProvider::getTypes()
// in vendor/magento/framework/Code/Reader/ScalarTypesProvider.php.
func magentoSupportedConstructorScalarTypes() []string {
	return []string{
		"array", "string", "int", "integer", "float", "bool", "boolean", "mixed", "callable",
	}
}

func magentoConstructorParamType(classInfo *phpextract.ClassInfo, param *phpextract.ConstructorParam) (string, bool) {
	if param.TypeHint == nil {
		return "", false
	}
	raw := strings.TrimSpace(*param.TypeHint)
	if raw == "" || strings.Contains(raw, "|") || strings.Contains(raw, "&") {
		return "", false
	}

	raw = strings.TrimLeft(strings.TrimLeft(raw, "?"), "\\")
	lower := dixml.AsciiLower(raw)
	for _, scalar := range magentoSupportedConstructorScalarTypes() {
		if scalar == lower {
			return lower, true
		}
	}
	if lower == "null" {
		return "", false
	} else if strings.Contains(raw, "\\") || classInfo.Namespace == "" {
		return raw, true
	}
	return classInfo.Namespace + "\\" + raw, true
}

func constructorTypesCompatible(requiredType, actualType *string, classMap map[string]*phpextract.ClassInfo) bool {
	if requiredType == nil {
		return true
	}
	required := normalizeTypeName(*requiredType)
	if actualType == nil {
		return true
	}
	actual := normalizeTypeName(*actualType)
	if required == actual {
		return true
	}
	if required == "array" || actual == "array" {
		return false
	}
	if required == "mixed" || actual == "mixed" {
		return true
	}

	seen := map[string]struct{}{}
	return isSubtypeOf(actual, required, classMap, seen)
}

func isSubtypeOf(actualType, requiredType string, classMap map[string]*phpextract.ClassInfo, seen map[string]struct{}) bool {
	if actualType == requiredType {
		return true
	}
	if _, dup := seen[actualType]; dup {
		return false
	}
	seen[actualType] = struct{}{}
	info, ok := classMap[actualType]
	if !ok {
		return false
	}

	if info.Extends != nil {
		parent := normalizeTypeName(*info.Extends)
		if parent == requiredType || isSubtypeOf(parent, requiredType, classMap, seen) {
			return true
		}
	}
	for _, implemented := range info.Implements {
		implemented = normalizeTypeName(implemented)
		if implemented == requiredType || isSubtypeOf(implemented, requiredType, classMap, seen) {
			return true
		}
	}
	return false
}

func normalizeTypeName(typeName string) string {
	return strings.TrimLeft(strings.TrimSpace(typeName), "\\")
}

// Mirrors the pattern in Magento\Framework\Code\Reader\ArgumentsReader::getParentCall()
// (with PHP_EOL = "\n"), anchored at the start of the parent::__construct call.
var magentoParentCallPattern = regexp.MustCompile(
	`^parent::__construct\(` +
		`([ \n]*([a-zA-Z0-9_]+([ \n])*:([ \n])*)*[$][a-zA-Z0-9_]*,)*` +
		`[ \n]*([a-zA-Z0-9_]+([ \n])*:([ \n])*)*([$][a-zA-Z0-9_]*)[\n ]*\);`,
)

func extractParentConstructorCallArgs(info *phpextract.ClassInfo) ([]ParentCallArg, bool) {
	data, err := fsutil.ReadFile(info.Path)
	if err != nil || !utf8.Valid(data) {
		return nil, false
	}
	source := string(data)
	marker := "parent::__construct"
	markerPos := strings.Index(source, marker)
	if markerPos < 0 {
		return nil, false
	}
	// Magento only validates parent calls whose arguments are all plain
	// (optionally named) variables; anything else makes getParentCall()
	// return null and the class is skipped.
	if !magentoParentCallPattern.MatchString(source[markerPos:]) {
		return nil, false
	}
	afterMarker := markerPos + len(marker)
	rel := strings.IndexByte(source[afterMarker:], '(')
	if rel < 0 {
		return nil, false
	}
	openParen := afterMarker + rel
	closeParen, ok := findMatchingParen(source, openParen)
	if !ok {
		return nil, false
	}
	inner := source[openParen+1 : closeParen]
	parts := splitTopLevelArgs(inner)
	out := make([]ParentCallArg, 0, len(parts))
	for _, p := range parts {
		out = append(out, parseParentCallArg(p))
	}
	return out, true
}

func parseParentCallArg(raw string) ParentCallArg {
	raw = strings.TrimSpace(raw)
	var name *string
	value := raw
	if colon, ok := findTopLevelColon(raw); ok {
		n := strings.TrimSpace(raw[:colon])
		name = &n
		value = strings.TrimSpace(raw[colon+1:])
	}

	var variable *string
	if v, ok := extractVariableName(value); ok {
		variable = &v
	}
	return ParentCallArg{
		Name:     name,
		Variable: variable,
	}
}

func extractVariableName(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if !strings.HasPrefix(value, "$") {
		return "", false
	}
	value = value[1:]
	end := 0
	for end < len(value) {
		ch := value[end]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' {
			end++
			continue
		}
		break
	}
	if end == 0 {
		return "", false
	}
	return value[:end], true
}

func findMatchingParen(source string, openParen int) (int, bool) {
	if openParen < 0 || openParen >= len(source) || source[openParen] != '(' {
		return 0, false
	}
	depth := 0
	var quote byte
	inQuote := false
	i := openParen
	for i < len(source) {
		b := source[i]
		if inQuote {
			if b == '\\' {
				i += 2
				continue
			}
			if b == quote {
				inQuote = false
			}
			i++
			continue
		}
		switch b {
		case '\'', '"':
			quote = b
			inQuote = true
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
			if depth == 0 {
				return i, true
			}
		}
		i++
	}
	return 0, false
}

func splitTopLevelArgs(source string) []string {
	args := []string{}
	start := 0
	depth := 0
	var quote byte
	inQuote := false
	i := 0

	for i < len(source) {
		b := source[i]
		if inQuote {
			if b == '\\' {
				i += 2
				continue
			}
			if b == quote {
				inQuote = false
			}
			i++
			continue
		}
		switch {
		case b == '\'' || b == '"':
			quote = b
			inQuote = true
		case b == '(' || b == '[':
			depth++
		case b == ')' || b == ']':
			if depth > 0 {
				depth--
			}
		case b == ',' && depth == 0:
			arg := strings.TrimSpace(source[start:i])
			if arg != "" {
				args = append(args, arg)
			}
			start = i + 1
		}
		i++
	}

	arg := strings.TrimSpace(source[start:])
	if arg != "" {
		args = append(args, arg)
	}
	return args
}

func findTopLevelColon(source string) (int, bool) {
	depth := 0
	var quote byte
	inQuote := false
	i := 0
	for i < len(source) {
		b := source[i]
		if inQuote {
			if b == '\\' {
				i += 2
				continue
			}
			if b == quote {
				inQuote = false
			}
			i++
			continue
		}
		switch {
		case b == '\'' || b == '"':
			quote = b
			inQuote = true
		case b == '(' || b == '[':
			depth++
		case b == ')' || b == ']':
			if depth > 0 {
				depth--
			}
		case b == ':' && depth == 0 && !(i+1 < len(source) && source[i+1] == ':'):
			return i, true
		}
		i++
	}
	return 0, false
}
