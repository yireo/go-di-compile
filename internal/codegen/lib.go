// Package codegen generates PHP source files (interceptors, factories, proxies,
// metadata) for the Magento generated/ directory.
package codegen

import (
	"math"
	"strconv"
	"strings"

	"github.com/yireo/go-di-compile/internal/ojson"
)

// RenderPhpDefault converts a `default_value` string from the PHP extractor into valid PHP syntax
// for use in generated code (interceptors, proxies, etc.).
//
// The PHP reflection worker emits `__json__:<json>` for array defaults.
// This function converts those back to PHP array literal syntax.
// All other values are returned as-is (they are already valid PHP literals).
func RenderPhpDefault(defaultValue string) string {
	if jsonStr, ok := strings.CutPrefix(defaultValue, "__json__:"); ok {
		if v, err := ojson.ParseString(jsonStr); err == nil && jsonNumbersValid(v) {
			return jsonValueToPhpLiteral(v)
		}
	}
	return defaultValue
}

func jsonValueToPhpLiteral(v *ojson.Value) string {
	if v == nil {
		return "null"
	}
	switch v.Kind {
	case ojson.Null:
		return "null"
	case ojson.Bool:
		if v.Bool {
			return "true"
		}
		return "false"
	case ojson.Number:
		s, _ := serdeNumberString(v.Num)
		return s
	case ojson.String:
		return "'" + phpSingleQuoteEscape(v.Str) + "'"
	case ojson.Array:
		items := make([]string, 0, len(v.Arr))
		for _, item := range v.Arr {
			items = append(items, jsonValueToPhpLiteral(item))
		}
		return "[" + strings.Join(items, ", ") + "]"
	case ojson.Object:
		items := make([]string, 0, len(v.Keys))
		for _, k := range v.Keys {
			items = append(items, "'"+phpSingleQuoteEscape(k)+"' => "+jsonValueToPhpLiteral(v.Fields[k]))
		}
		return "[" + strings.Join(items, ", ") + "]"
	}
	return "null"
}

func phpSingleQuoteEscape(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `'`, `\'`)
}

// jsonNumbersValid reports whether every number in v is representable by
// serde_json (finite after float conversion); serde_json rejects
// out-of-range numbers at parse time.
func jsonNumbersValid(v *ojson.Value) bool {
	if v == nil {
		return true
	}
	switch v.Kind {
	case ojson.Number:
		_, ok := serdeNumberString(v.Num)
		return ok
	case ojson.Array:
		for _, item := range v.Arr {
			if !jsonNumbersValid(item) {
				return false
			}
		}
	case ojson.Object:
		for _, k := range v.Keys {
			if !jsonNumbersValid(v.Fields[k]) {
				return false
			}
		}
	}
	return true
}

// serdeNumberString mimics serde_json's `Number::to_string` for a number parsed
// from the JSON literal `lit` (without arbitrary_precision): non-negative
// integers fitting u64 and negative integers fitting i64 print as integers;
// everything else (including `-0`) is an f64 formatted the way ryu does.
func serdeNumberString(lit string) (string, bool) {
	if !strings.ContainsAny(lit, ".eE") {
		if strings.HasPrefix(lit, "-") {
			if n, err := strconv.ParseInt(lit, 10, 64); err == nil && n != 0 {
				return strconv.FormatInt(n, 10), true
			}
		} else if n, err := strconv.ParseUint(lit, 10, 64); err == nil {
			return strconv.FormatUint(n, 10), true
		}
	}
	f, err := strconv.ParseFloat(lit, 64)
	if ne, ok := err.(*strconv.NumError); ok && ne.Err != strconv.ErrRange {
		return lit, false
	}
	// Underflow yields 0 (as in serde_json); overflow is a parse error there.
	if math.IsInf(f, 0) || math.IsNaN(f) {
		return lit, false
	}
	return ryuFormat64(f), true
}

// ryuFormat64 reproduces ryu::Buffer::format_finite for f64.
func ryuFormat64(f float64) string {
	var b strings.Builder
	if math.Signbit(f) {
		b.WriteByte('-')
		f = -f
	}
	if f == 0 {
		b.WriteString("0.0")
		return b.String()
	}
	// Shortest round-trip digits in scientific form: d.ddde±XX
	sci := strconv.FormatFloat(f, 'e', -1, 64)
	mant, expStr, _ := strings.Cut(sci, "e")
	digits := strings.Replace(mant, ".", "", 1)
	sciExp, _ := strconv.Atoi(expStr)
	length := len(digits)
	// value = digits * 10^k
	k := sciExp - (length - 1)
	kk := length + k

	switch {
	case 0 <= k && kk <= 16:
		b.WriteString(digits)
		b.WriteString(strings.Repeat("0", k))
		b.WriteString(".0")
	case 0 < kk && kk <= 16:
		b.WriteString(digits[:kk])
		b.WriteByte('.')
		b.WriteString(digits[kk:])
	case -5 < kk && kk <= 0:
		b.WriteString("0.")
		b.WriteString(strings.Repeat("0", -kk))
		b.WriteString(digits)
	case length == 1:
		b.WriteString(digits)
		b.WriteByte('e')
		b.WriteString(strconv.Itoa(kk - 1))
	default:
		b.WriteString(digits[:1])
		b.WriteByte('.')
		b.WriteString(digits[1:])
		b.WriteByte('e')
		b.WriteString(strconv.Itoa(kk - 1))
	}
	return b.String()
}

// splitFqcn splits a FQCN into (namespace, short class name). Shared by the
// proxy, proxy_deferred, factory, extension and search_results generators
// (each Rust module carries an identical private copy).
func splitFqcn(fqcn string) (string, string) {
	if pos := strings.LastIndex(fqcn, `\`); pos >= 0 {
		return fqcn[:pos], fqcn[pos+1:]
	}
	return "", fqcn
}

// returnTypeSeparator is what goes between a method's closing parenthesis and
// its return type. laminas-code wrote " : " for a long time; newer releases
// (as shipped with current Magento 2.4) write ": ".
var returnTypeSeparator = " : "

// SetCompactReturnTypes selects the newer laminas-code ": " style. It must be
// called before code generation starts.
func SetCompactReturnTypes(compact bool) {
	if compact {
		returnTypeSeparator = ": "
	} else {
		returnTypeSeparator = " : "
	}
}
