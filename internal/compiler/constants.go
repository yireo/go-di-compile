package compiler

import (
	"sort"
	"strconv"
	"strings"

	"github.com/yireo/go-di-compile/internal/dixml"
	"github.com/yireo/go-di-compile/internal/ojson"
	"github.com/yireo/go-di-compile/internal/par"
	"github.com/yireo/go-di-compile/internal/phpworker"
)

// ResolvedConstValueKind discriminates ResolvedConstValue.
type ResolvedConstValueKind int

const (
	ResolvedConstString ResolvedConstValueKind = iota
	ResolvedConstNumber
	ResolvedConstBool
	ResolvedConstNull
)

// ResolvedConstValue is a PHP constant value resolved through reflection.
//
//   - ResolvedConstString / ResolvedConstNumber: Value
//   - ResolvedConstBool: Bool
//   - ResolvedConstNull: no payload
type ResolvedConstValue struct {
	Kind  ResolvedConstValueKind
	Value string
	Bool  bool
}

func resolvePhpConstantsInConfig(diConfig *dixml.DiConfig, magentoRoot string, phpBin string) map[string]ResolvedConstValue {
	constExprs := map[string]struct{}{}
	for _, typeConfig := range diConfig.TypeConfigs {
		collectConstExpressions(typeConfig.Arguments, constExprs)
	}
	if len(constExprs) == 0 {
		return map[string]ResolvedConstValue{}
	}

	constVec := make([]string, 0, len(constExprs))
	for expr := range constExprs {
		constVec = append(constVec, expr)
	}
	sort.Strings(constVec)

	type pair struct {
		expr  string
		value ResolvedConstValue
	}
	resolved := par.FilterMap(constVec, func(expr string) (pair, bool) {
		value, ok := reflectConstantValue(expr, magentoRoot, phpBin)
		if !ok {
			return pair{}, false
		}
		return pair{expr, value}, true
	})
	out := make(map[string]ResolvedConstValue, len(resolved))
	for _, p := range resolved {
		out[p.expr] = p.value
	}
	return out
}

func collectConstExpressions(arguments []dixml.Argument, out map[string]struct{}) {
	for i := range arguments {
		arg := &arguments[i]
		switch arg.Kind {
		case dixml.ArgConst:
			normalized := strings.TrimLeft(strings.TrimSpace(arg.Value), "\\")
			if normalized != "" {
				out[normalized] = struct{}{}
			}
		case dixml.ArgArray:
			collectConstExpressions(arg.Items, out)
		}
	}
}

func reflectConstantValue(expr string, magentoRoot string, phpBin string) (ResolvedConstValue, bool) {
	_ = magentoRoot
	_ = phpBin
	pool := phpworker.Global()
	if pool == nil {
		return ResolvedConstValue{}, false
	}
	request := "const:" + strings.TrimLeft(strings.TrimSpace(expr), "\\")
	jsonRaw, ok := pool.Request(request)
	if !ok {
		return ResolvedConstValue{}, false
	}
	jsonTrimmed := strings.TrimSpace(jsonRaw)
	if jsonTrimmed == "null" || jsonTrimmed == "" {
		return ResolvedConstValue{Kind: ResolvedConstNull}, true
	}
	value, err := ojson.ParseString(jsonTrimmed)
	if err != nil {
		return ResolvedConstValue{}, false
	}
	switch value.Kind {
	case ojson.String:
		return ResolvedConstValue{Kind: ResolvedConstString, Value: value.Str}, true
	case ojson.Number:
		s, ok := constantsSerdeNumberString(value.Num)
		if !ok {
			return ResolvedConstValue{}, false
		}
		return ResolvedConstValue{Kind: ResolvedConstNumber, Value: s}, true
	case ojson.Bool:
		return ResolvedConstValue{Kind: ResolvedConstBool, Bool: value.Bool}, true
	case ojson.Null:
		return ResolvedConstValue{Kind: ResolvedConstNull}, true
	}
	return ResolvedConstValue{}, false
}

// constantsSerdeNumberString renders a JSON number literal the way
// serde_json::Number::to_string does (without arbitrary_precision): integers
// that fit u64/i64 verbatim, everything else as an f64 formatted by ryu.
func constantsSerdeNumberString(lit string) (string, bool) {
	isInteger := !strings.ContainsAny(lit, ".eE")
	if isInteger {
		if strings.HasPrefix(lit, "-") {
			if n, err := strconv.ParseInt(lit, 10, 64); err == nil && n != 0 {
				return strconv.FormatInt(n, 10), true
			}
		} else if n, err := strconv.ParseUint(lit, 10, 64); err == nil {
			return strconv.FormatUint(n, 10), true
		}
	}
	f, err := strconv.ParseFloat(lit, 64)
	if err != nil {
		return "", false
	}
	return constantsRyuFormat(f), true
}

// constantsRyuFormat mirrors ryu::Buffer::format_finite for f64.
func constantsRyuFormat(f float64) string {
	sci := strconv.FormatFloat(f, 'e', -1, 64)
	neg := false
	if strings.HasPrefix(sci, "-") {
		neg = true
		sci = sci[1:]
	}
	mant, expStr, _ := strings.Cut(sci, "e")
	exp, _ := strconv.Atoi(expStr)
	digits := strings.Replace(mant, ".", "", 1)
	if f == 0 {
		digits = "0"
		exp = 0
	}
	length := len(digits)
	// ryu: value = digits * 10^k ; kk = length + k = exp + 1
	kk := exp + 1
	k := kk - length

	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	switch {
	case k >= 0 && kk <= 16:
		b.WriteString(digits)
		b.WriteString(strings.Repeat("0", k))
		b.WriteString(".0")
	case kk > 0 && kk <= 16:
		b.WriteString(digits[:kk])
		b.WriteByte('.')
		b.WriteString(digits[kk:])
	case kk > -5 && kk <= 0:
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

func applyResolvedConstantsToDiConfig(diConfig *dixml.DiConfig, values map[string]ResolvedConstValue) {
	if len(values) == 0 {
		return
	}
	for _, typeConfig := range diConfig.TypeConfigs {
		applyResolvedConstantsToArguments(typeConfig.Arguments, values)
	}
}

func applyResolvedConstantsToArguments(arguments []dixml.Argument, values map[string]ResolvedConstValue) {
	for i := range arguments {
		arg := &arguments[i]
		switch arg.Kind {
		case dixml.ArgConst:
			key := strings.TrimLeft(strings.TrimSpace(arg.Value), "\\")
			so := arg.SortOrder
			name := arg.Name
			if resolved, ok := values[key]; ok {
				switch resolved.Kind {
				case ResolvedConstString:
					*arg = dixml.Argument{Kind: dixml.ArgString, Name: name, Value: resolved.Value, SortOrder: so}
				case ResolvedConstNumber:
					*arg = dixml.Argument{Kind: dixml.ArgNumber, Name: name, Value: resolved.Value, SortOrder: so}
				case ResolvedConstBool:
					*arg = dixml.Argument{Kind: dixml.ArgBoolean, Name: name, BoolValue: resolved.Bool, SortOrder: so}
				case ResolvedConstNull:
					*arg = dixml.Argument{Kind: dixml.ArgNull, Name: name, SortOrder: so}
				}
			}
		case dixml.ArgArray:
			applyResolvedConstantsToArguments(arg.Items, values)
		}
	}
}
