// TKT-016: Metadata PHP serializer.
//
// Generates:
//   - `generated/metadata/{area}.php`  — arguments map per area
//   - `generated/metadata/interception.php` — full FQCN → bool map (all classes)
//
// Output format uses PHP's `var_export()` style:
//
//	<?php return array (
//	  'key' => value,
//	);
//
// Argument notation (from Magento's ArgumentsResolver.php):
//
//	Shared instance   → `['_i_'   => 'FQN']`
//	Non-shared        → `['_ins_' => 'FQN']`
//	Scalar            → `['_v_'   => value]`
//	Null              → `['_vn_'  => true]`
//	Array             → `['_vac_' => [...]]`
//	Global arg ref    → `['_a_'   => 'name', '_d_' => default]`

package codegen

import (
	"fmt"
	"sort"
	"strings"

	"github.com/yireo/go-di-compile/internal/resolver"
)

// SerializeArgumentsPhp serializes a `<?php return array (...);` arguments map.
//
// argsMap: FQCN → []ResolvedArg
func SerializeArgumentsPhp(argsMap map[string][]resolver.ResolvedArg) string {
	var out strings.Builder
	out.WriteString("<?php return array (\n")

	sortedKeys := make([]string, 0, len(argsMap))
	for k := range argsMap {
		sortedKeys = append(sortedKeys, k)
	}
	sort.Strings(sortedKeys)

	for _, fqcn := range sortedKeys {
		args := argsMap[fqcn]
		if len(args) == 0 {
			continue
		}
		fmt.Fprintf(&out, "  '%s' => \n  array (\n", EscapePhp(fqcn))
		for i := range args {
			serializeResolvedArg(&out, args[i].Name, &args[i].Resolved, 4)
		}
		out.WriteString("  ),\n")
	}

	out.WriteString(");\n")
	return out.String()
}

// SerializeInterceptionPhp serializes the interception.php file: FQCN → bool (true = intercepted).
func SerializeInterceptionPhp(allFqcns map[string]bool) string {
	var out strings.Builder
	out.WriteString("<?php return array (\n")

	sorted := make([]string, 0, len(allFqcns))
	for k := range allFqcns {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)

	for _, fqcn := range sorted {
		val := "false"
		if allFqcns[fqcn] {
			val = "true"
		}
		fmt.Fprintf(&out, "  '%s' => %s,\n", EscapePhp(fqcn), val)
	}

	out.WriteString(");\n")
	return out.String()
}

func serializeResolvedArg(out *strings.Builder, name string, value *resolver.ResolvedArgValue, indent int) {
	pad := strings.Repeat(" ", indent)
	fmt.Fprintf(out, "%s'%s' => \n%sarray (\n", pad, EscapePhp(name), pad)
	switch value.Kind {
	case resolver.RSharedInstance:
		fmt.Fprintf(out, "%s  '_i_' => '%s',\n", pad, EscapePhp(value.Instance))
	case resolver.RNonSharedInstance:
		fmt.Fprintf(out, "%s  '_ins_' => '%s',\n", pad, EscapePhp(value.Instance))
	case resolver.RScalar:
		fmt.Fprintf(out, "%s  '_v_' => %s,\n", pad, renderScalar(&value.Scalar))
	case resolver.RNull:
		fmt.Fprintf(out, "%s  '_vn_' => true,\n", pad)
	case resolver.RArray:
		fmt.Fprintf(out, "%s  '_vac_' => \n%s  array (\n", pad, pad)
		for i := range value.Array {
			serializeVacEntry(out, value.Array[i].Name, &value.Array[i].Resolved, indent+4)
		}
		fmt.Fprintf(out, "%s  ),\n", pad)
	case resolver.RPlainArray:
		fmt.Fprintf(out, "%s  '_v_' => \n%s  array (\n", pad, pad)
		serializePlainArrayItems(out, value.PlainArray, indent+4)
		fmt.Fprintf(out, "%s  ),\n", pad)
	case resolver.RGlobalArgRef:
		fmt.Fprintf(out, "%s  '_a_' => '%s',\n", pad, EscapePhp(value.ArgName))
		defaultStr := "NULL"
		if value.Default != nil {
			defaultStr = renderUntypedDefault(*value.Default)
		}
		fmt.Fprintf(out, "%s  '_d_' => %s,\n", pad, defaultStr)
	}
	fmt.Fprintf(out, "%s),\n", pad)
}

// serializeVacEntry serializes one key/value entry inside a `_vac_` (configured array) block.
//
// Inside `_vac_`, Magento's ArgumentsResolver stores values differently from
// top-level constructor args:
//   - Instance refs:  `array('_i_' => 'FQN')`  (same notation as top-level)
//   - Global arg refs: `array('_a_' => ..., '_d_' => ...)`  (same)
//   - Scalars:  **plain PHP value** — NOT wrapped in `array('_v_' => ...)`
//   - Nulls:    **plain `NULL`**   — NOT wrapped in `array('_vn_' => true)`
//   - Nested arrays: **flat `array(...)`** — NOT wrapped in `array('_vac_' => ...)`
//
// This matches PHP `ArgumentsResolver::getConfiguredArrayAttribute()`.
func serializeVacEntry(out *strings.Builder, name string, value *resolver.ResolvedArgValue, indent int) {
	pad := strings.Repeat(" ", indent)
	switch value.Kind {
	case resolver.RSharedInstance:
		fmt.Fprintf(out, "%s'%s' => \n%sarray (\n%s  '_i_' => '%s',\n%s),\n",
			pad, EscapePhp(name), pad, pad, EscapePhp(value.Instance), pad)
	case resolver.RNonSharedInstance:
		fmt.Fprintf(out, "%s'%s' => \n%sarray (\n%s  '_ins_' => '%s',\n%s),\n",
			pad, EscapePhp(name), pad, pad, EscapePhp(value.Instance), pad)
	case resolver.RGlobalArgRef:
		fmt.Fprintf(out, "%s'%s' => \n%sarray (\n%s  '_a_' => '%s',\n",
			pad, EscapePhp(name), pad, pad, EscapePhp(value.ArgName))
		defaultStr := "NULL"
		if value.Default != nil {
			defaultStr = renderUntypedDefault(*value.Default)
		}
		fmt.Fprintf(out, "%s  '_d_' => %s,\n%s),\n", pad, defaultStr, pad)
	case resolver.RScalar:
		// Plain scalar — no _v_ wrapper inside _vac_
		fmt.Fprintf(out, "%s'%s' => %s,\n", pad, EscapePhp(name), renderScalar(&value.Scalar))
	case resolver.RNull:
		// Plain NULL — no _vn_ wrapper inside _vac_
		fmt.Fprintf(out, "%s'%s' => NULL,\n", pad, EscapePhp(name))
	case resolver.RArray:
		// Nested configured array — flat, no _vac_ re-wrap
		fmt.Fprintf(out, "%s'%s' => \n%sarray (\n", pad, EscapePhp(name), pad)
		for i := range value.Array {
			serializeVacEntry(out, value.Array[i].Name, &value.Array[i].Resolved, indent+2)
		}
		fmt.Fprintf(out, "%s),\n", pad)
	case resolver.RPlainArray:
		fmt.Fprintf(out, "%s'%s' => \n%sarray (\n", pad, EscapePhp(name), pad)
		serializePlainArrayItems(out, value.PlainArray, indent+2)
		fmt.Fprintf(out, "%s),\n", pad)
	}
}

func serializePlainArrayItems(out *strings.Builder, items []resolver.ResolvedArrayItem, indent int) {
	pad := strings.Repeat(" ", indent)
	for i := range items {
		fmt.Fprintf(out, "%s'%s' => ", pad, EscapePhp(items[i].Name))
		serializePlainArrayValue(out, &items[i].Value, indent)
		out.WriteString(",\n")
	}
}

func serializePlainArrayValue(out *strings.Builder, value *resolver.ResolvedArrayValue, indent int) {
	pad := strings.Repeat(" ", indent)
	switch value.Kind {
	case resolver.RArrScalar:
		out.WriteString(renderScalar(&value.Scalar))
	case resolver.RArrNull:
		out.WriteString("NULL")
	case resolver.RArrArray:
		out.WriteByte('\n')
		fmt.Fprintf(out, "%sarray (\n", pad)
		serializePlainArrayItems(out, value.Items, indent+2)
		fmt.Fprintf(out, "%s)", pad)
	}
}

// EscapePhp escapes a PHP single-quoted string value (backslash and single-quote).
func EscapePhp(s string) string {
	if !strings.ContainsAny(s, "\\'") {
		return s
	}
	var out strings.Builder
	out.Grow(len(s) + 8)
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '\\':
			out.WriteString("\\\\")
		case '\'':
			out.WriteString("\\'")
		default:
			out.WriteByte(c)
		}
	}
	return out.String()
}

func renderScalar(val *resolver.ResolvedScalar) string {
	switch val.Kind {
	case resolver.ScalarString:
		return "'" + EscapePhp(val.Str) + "'"
	case resolver.ScalarBool:
		if val.Bool {
			return "true"
		}
		return "false"
	case resolver.ScalarNumber:
		if isSafePhpNumericLiteral(val.Str) {
			return val.Str
		}
		return "'" + EscapePhp(val.Str) + "'"
	}
	return ""
}

func renderUntypedDefault(def string) string {
	switch def {
	case "true":
		return "true"
	case "false":
		return "false"
	case "NULL", "null":
		return "NULL"
	case "[]":
		// Empty PHP array default: PHP reflection returns [], var_export gives array ()
		return "array ()"
	}
	if isSafePhpNumericLiteral(def) {
		return def
	}
	return "'" + EscapePhp(def) + "'"
}

func isSafePhpNumericLiteral(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}

	// PHP accepts decimal numbers and scientific notation; reject numeric
	// strings with leading zeros (e.g. 0123) because they can be parsed as
	// octal/invalid literals depending on digits.
	rest := s
	if strings.HasPrefix(rest, "-") {
		rest = rest[1:]
	} else if strings.HasPrefix(rest, "+") {
		rest = rest[1:]
	}

	if rest == "" || !rustParsesF64(rest) {
		return false
	}
	if strings.EqualFold(rest, "inf") || strings.EqualFold(rest, "nan") {
		return false
	}

	intPart := rest
	if idx := strings.IndexAny(rest, ".eE"); idx >= 0 {
		intPart = rest[:idx]
	}
	if len(intPart) > 1 && intPart[0] == '0' {
		return false
	}

	return true
}

// rustParsesF64 reports whether Rust's `str::parse::<f64>()` would succeed.
// Go's strconv.ParseFloat differs (hex floats, underscores, range errors), so
// the Rust grammar is reproduced here:
//
//	[+-]? ( inf | infinity | nan  (case-insensitive)
//	      | digits [ '.' digits? ] [exp] | '.' digits [exp] )
//	exp = [eE] [+-]? digits
func rustParsesF64(s string) bool {
	if strings.HasPrefix(s, "+") || strings.HasPrefix(s, "-") {
		s = s[1:]
	}
	if strings.EqualFold(s, "inf") || strings.EqualFold(s, "infinity") || strings.EqualFold(s, "nan") {
		return true
	}
	i := 0
	n := len(s)
	digits := 0
	for i < n && s[i] >= '0' && s[i] <= '9' {
		i++
		digits++
	}
	if i < n && s[i] == '.' {
		i++
		for i < n && s[i] >= '0' && s[i] <= '9' {
			i++
			digits++
		}
	}
	if digits == 0 {
		return false
	}
	if i < n && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < n && (s[i] == '+' || s[i] == '-') {
			i++
		}
		expDigits := 0
		for i < n && s[i] >= '0' && s[i] <= '9' {
			i++
			expDigits++
		}
		if expDigits == 0 {
			return false
		}
	}
	return i == n
}
