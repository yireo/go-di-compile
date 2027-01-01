// TKT-010: streaming XML parser for a single di.xml file.
package dixml

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yireo/go-di-compile/internal/fsutil"
)

// ParseDiXml parses a single di.xml file into a DiConfig.
func ParseDiXml(path string) (*DiConfig, error) {
	return ParseDiXmlImpl(path)
}

// ParseDiXmlImpl reads and parses a single di.xml file.
func ParseDiXmlImpl(path string) (*DiConfig, error) {
	content, err := fsutil.ReadFile(path)
	if err != nil {
		return nil, &Error{Kind: ErrIo, Err: err}
	}
	return ParseDiXmlBytes(content)
}

// ParseDiXmlBytes parses di.xml content.
//
// The Rust original uses quick-xml (trim_text=true, check_end_names=false).
// This port drives encoding/xml's RawToken (no end-name checks, no namespace
// translation, non-strict) for tokenisation, but reads the raw bytes of each
// token (via InputOffset) to reproduce quick-xml semantics exactly:
// self-closing (Empty) vs Start events, CDATA vs Text, attribute keys with
// their raw prefix (e.g. `xsi:type`), and quick-xml's unescape rules (an
// unknown/invalid entity makes the whole value empty).
func ParseDiXmlBytes(content []byte) (*DiConfig, error) {
	d := xml.NewDecoder(bytes.NewReader(content))
	d.Strict = false
	// quick-xml (without the `encoding` feature) always treats input as UTF-8.
	d.CharsetReader = func(_ string, input io.Reader) (io.Reader, error) { return input, nil }

	config := NewDiConfig()

	var currentType *string
	var currentVirtual *string
	inArguments := false
	var argStack []*argContext

	owner := func() *string {
		if currentType != nil {
			return currentType
		}
		return currentVirtual
	}

	skipSyntheticEnd := false

	for {
		start := d.InputOffset()
		tok, err := d.RawToken()
		end := d.InputOffset()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, &Error{Kind: ErrXml, Err: err}
		}

		switch t := tok.(type) {
		case xml.StartElement:
			raw := content[start:end]
			empty := bytes.HasSuffix(raw, []byte("/>"))
			local := localName(rawName(t.Name))
			attrs := parseAttrs(raw)

			if empty {
				// encoding/xml reports a self-closing tag as Start + End;
				// quick-xml reports a single Empty event.
				skipSyntheticEnd = true
				switch {
				case local == "preference":
					forType := normalize(attrs.get("for"))
					toType := normalize(attrs.get("type"))
					if forType != "" && toType != "" {
						config.Preferences[forType] = toType
					}
				case local == "type" && !inArguments:
					name := normalize(attrs.get("name"))
					if name != "" {
						currentVirtual = nil
						entry := typeConfigEntry(config, name)
						if sharedStr, ok := attrs.lookup("shared"); ok {
							entry.Shared = BoolPtr(sharedStr != "false")
						}
						// self-closing <type .../> — no body, clear immediately
						currentType = nil
					}
				case local == "virtualType":
					name := normalize(attrs.get("name"))
					typeName := normalize(attrs.get("type"))
					if name != "" {
						config.VirtualTypes[name] = VirtualType{Name: name, TypeName: typeName}
						entry := typeConfigEntry(config, name)
						if sharedStr, ok := attrs.lookup("shared"); ok {
							entry.Shared = BoolPtr(sharedStr != "false")
						}
					}
				case local == "plugin" && !inArguments:
					addPlugin(config, owner(), attrs)
				case local == "argument" && inArguments:
					// Self-closing argument (e.g. xsi:type="null") — push and immediately pop
					ctx := &argContext{
						name:    attrs.get("name"),
						xsiType: xsiTypeOf(attrs),
						shared:  sharedOf(attrs),
					}
					if arg, ok := ctxToArgument(ctx); ok {
						if o := owner(); o != nil {
							tc := typeConfigEntry(config, *o)
							tc.Arguments = append(tc.Arguments, arg)
						}
					}
				case local == "item" && len(argStack) > 0:
					// Self-closing item — push and immediately pop into parent
					sortOrder := sortOrderOf(attrs)
					ctx := &argContext{
						name:      attrs.get("name"),
						xsiType:   xsiTypeOf(attrs),
						sortOrder: sortOrder,
					}
					if childArg, ok := ctxToArgument(ctx); ok {
						parent := argStack[len(argStack)-1]
						parent.items = append(parent.items, childArg)
					}
				}
				continue
			}

			switch {
			case local == "preference":
				forType := normalize(attrs.get("for"))
				toType := normalize(attrs.get("type"))
				if forType != "" && toType != "" {
					config.Preferences[forType] = toType
				}
			case local == "type" && !inArguments:
				name := normalize(attrs.get("name"))
				if name != "" {
					n := name
					currentType = &n
					currentVirtual = nil
					entry := typeConfigEntry(config, name)
					if sharedStr, ok := attrs.lookup("shared"); ok {
						entry.Shared = BoolPtr(sharedStr != "false")
					}
				}
			case local == "virtualType":
				name := normalize(attrs.get("name"))
				typeName := normalize(attrs.get("type"))
				if name != "" {
					n := name
					currentVirtual = &n
					currentType = nil
					config.VirtualTypes[name] = VirtualType{Name: name, TypeName: typeName}
					entry := typeConfigEntry(config, name)
					if sharedStr, ok := attrs.lookup("shared"); ok {
						entry.Shared = BoolPtr(sharedStr != "false")
					}
				}
			case local == "plugin" && !inArguments:
				addPlugin(config, owner(), attrs)
			case local == "arguments":
				inArguments = true
			case local == "argument" && inArguments:
				argStack = append(argStack, &argContext{
					name:    attrs.get("name"),
					xsiType: xsiTypeOf(attrs),
					shared:  sharedOf(attrs),
				})
			case local == "item" && len(argStack) > 0:
				argStack = append(argStack, &argContext{
					name:      attrs.get("name"),
					xsiType:   xsiTypeOf(attrs),
					sortOrder: sortOrderOf(attrs),
				})
			}

		case xml.CharData:
			raw := content[start:end]
			var text string
			if bytes.HasPrefix(raw, []byte("<![CDATA[")) {
				inner := raw[len("<![CDATA[") : len(raw)-len("]]>")]
				text = strings.TrimSpace(strings.ToValidUTF8(string(inner), "\uFFFD"))
			} else {
				// trim_text(true): whitespace-only text events are not emitted.
				trimmed := trimXmlWhitespace(raw)
				if len(trimmed) == 0 {
					continue
				}
				unescaped, ok := unescapeQuickXml(trimmed)
				if !ok {
					unescaped = ""
				}
				text = strings.TrimSpace(unescaped)
			}
			if text != "" && len(argStack) > 0 {
				argStack[len(argStack)-1].text = text
			}

		case xml.EndElement:
			if skipSyntheticEnd {
				skipSyntheticEnd = false
				continue
			}
			local := localName(rawName(t.Name))
			switch {
			case local == "type" && !inArguments:
				currentType = nil
			case local == "virtualType":
				currentVirtual = nil
			case local == "arguments":
				inArguments = false
			case local == "argument" && (inArguments || len(argStack) > 0):
				if len(argStack) > 0 {
					ctx := argStack[len(argStack)-1]
					argStack = argStack[:len(argStack)-1]
					if arg, ok := ctxToArgument(ctx); ok {
						if o := owner(); o != nil {
							tc := typeConfigEntry(config, *o)
							tc.Arguments = append(tc.Arguments, arg)
						}
					}
				}
			case local == "item" && len(argStack) >= 2:
				childCtx := argStack[len(argStack)-1]
				argStack = argStack[:len(argStack)-1]
				if childArg, ok := ctxToArgument(childCtx); ok {
					parent := argStack[len(argStack)-1]
					parent.items = append(parent.items, childArg)
				}
			}
		}
	}

	config.RefreshLookupIndexes()
	return config, nil
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

type argContext struct {
	name    string
	xsiType string
	shared  *bool
	// sortOrder attribute on this item element (0 if not specified).
	sortOrder int32
	text      string
	// Child items (each carries its own SortOrder); kept in document order.
	items []Argument
}

func typeConfigEntry(config *DiConfig, name string) *TypeConfig {
	tc, ok := config.TypeConfigs[name]
	if !ok || tc == nil {
		tc = &TypeConfig{}
		config.TypeConfigs[name] = tc
	}
	return tc
}

func addPlugin(config *DiConfig, owner *string, attrs *attrMap) {
	if owner == nil {
		return
	}
	name := attrs.get("name")
	rawType := strings.TrimSpace(attrs.get("type"))
	pluginType := normalize(rawType)
	sortOrder := sortOrderOf(attrs)
	_, hasSortOrder := attrs.lookup("sortOrder")
	disabled := false
	disabledStr, hasDisabled := attrs.lookup("disabled")
	if hasDisabled {
		// Magento\Framework\Stdlib\BooleanUtils::toBoolean
		disabledStr = strings.TrimSpace(disabledStr)
		disabled = disabledStr == "true" || disabledStr == "1"
	}
	if name != "" && (pluginType != "" || disabled) {
		config.Plugins[*owner] = append(config.Plugins[*owner], Plugin{
			Name:         name,
			TypeName:     pluginType,
			SortOrder:    sortOrder,
			Disabled:     disabled,
			RawTypeName:  rawType,
			HasSortOrder: hasSortOrder,
			HasDisabled:  hasDisabled,
		})
	}
}

func xsiTypeOf(attrs *attrMap) string {
	if v, ok := attrs.lookup("xsi:type"); ok {
		return v
	}
	return attrs.get("type")
}

func sharedOf(attrs *attrMap) *bool {
	if s, ok := attrs.lookup("shared"); ok {
		return BoolPtr(s != "false")
	}
	return nil
}

func sortOrderOf(attrs *attrMap) int32 {
	if s, ok := attrs.lookup("sortOrder"); ok {
		if n, err := strconv.ParseInt(s, 10, 32); err == nil {
			return int32(n)
		}
	}
	return 0
}

func ctxToArgument(ctx *argContext) (Argument, bool) {
	name := ctx.name
	if name == "" {
		return Argument{}, false
	}
	so := ctx.sortOrder
	xsiType := ctx.xsiType
	// A later di.xml may omit xsi:type and only add items to an existing array,
	// which Magento's DOM merger resolves to an array.
	if xsiType == "" && len(ctx.items) > 0 {
		xsiType = "array"
	}
	switch xsiType {
	case "object":
		return Argument{Kind: ArgObject, Name: name, Value: normalize(ctx.text), Shared: ctx.shared, SortOrder: so}, true
	case "string":
		return Argument{Kind: ArgString, Name: name, Value: ctx.text, SortOrder: so}, true
	case "boolean":
		return Argument{Kind: ArgBoolean, Name: name, BoolValue: ctx.text == "true" || ctx.text == "1", SortOrder: so}, true
	case "number":
		// PHP's Number::evaluate() returns the raw XML string (not cast to int/float).
		// var_export() then quotes it as a string in metadata. Use ArgString so
		// render_scalar outputs it quoted, matching PHP truth.
		return Argument{Kind: ArgString, Name: name, Value: ctx.text, SortOrder: so}, true
	case "null":
		return Argument{Kind: ArgNull, Name: name, SortOrder: so}, true
	case "array":
		// Items carry their individual sort_order on the Argument struct.
		// Sorting happens at resolution time (after cross-file merge).
		items := ctx.items
		if items == nil {
			items = []Argument{}
		}
		return Argument{Kind: ArgArray, Name: name, Items: items, SortOrder: so}, true
	case "init_parameter":
		return Argument{Kind: ArgInit, Name: name, Value: ctx.text, SortOrder: so}, true
	case "const":
		return Argument{Kind: ArgConst, Name: name, Value: ctx.text, SortOrder: so}, true
	default:
		return Argument{Kind: ArgString, Name: name, Value: ctx.text, SortOrder: so}, true
	}
}

// rawName reconstructs the qualified name as written in the document
// (RawToken splits `prefix:local` without namespace translation).
func rawName(n xml.Name) string {
	if n.Space != "" {
		return n.Space + ":" + n.Local
	}
	return n.Local
}

func localName(name string) string {
	if pos := strings.LastIndexByte(name, ':'); pos >= 0 {
		return name[pos+1:]
	}
	return name
}

// attrMap mirrors the Rust FxHashMap<String, String> built by parse_attrs.
type attrMap struct {
	m map[string]string
}

func (a *attrMap) lookup(key string) (string, bool) {
	v, ok := a.m[key]
	return v, ok
}

func (a *attrMap) get(key string) string {
	return a.m[key]
}

func isXmlWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

func trimXmlWhitespace(b []byte) []byte {
	for len(b) > 0 && isXmlWhitespace(b[0]) {
		b = b[1:]
	}
	for len(b) > 0 && isXmlWhitespace(b[len(b)-1]) {
		b = b[:len(b)-1]
	}
	return b
}

// parseAttrs parses the attributes of a raw start tag (`<name ...>` or
// `<name .../>`) like quick-xml's attribute iterator with checks enabled:
// malformed attributes and duplicates are skipped (Rust uses `.flatten()`),
// values are unescaped with quick-xml rules (failure → empty string).
// Each attribute is stored under its raw key, and additionally under its
// local name for namespace-prefixed keys (e.g. xsi:type → type) if not
// already present.
func parseAttrs(raw []byte) *attrMap {
	m := map[string]string{}
	seen := map[string]struct{}{}

	// Strip leading '<' and trailing '>' / '/>'.
	body := raw
	if len(body) > 0 && body[0] == '<' {
		body = body[1:]
	}
	if bytes.HasSuffix(body, []byte("/>")) {
		body = body[:len(body)-2]
	} else if len(body) > 0 && body[len(body)-1] == '>' {
		body = body[:len(body)-1]
	}
	// Skip element name.
	i := 0
	for i < len(body) && !isXmlWhitespace(body[i]) {
		i++
	}

	for {
		for i < len(body) && isXmlWhitespace(body[i]) {
			i++
		}
		if i >= len(body) {
			break
		}
		keyStart := i
		for i < len(body) && !isXmlWhitespace(body[i]) && body[i] != '=' {
			i++
		}
		key := string(body[keyStart:i])
		j := i
		for j < len(body) && isXmlWhitespace(body[j]) {
			j++
		}
		if j >= len(body) || body[j] != '=' {
			// Attribute without value: error, skipped.
			continue
		}
		i = j + 1
		for i < len(body) && isXmlWhitespace(body[i]) {
			i++
		}
		if i >= len(body) {
			break
		}
		q := body[i]
		if q != '"' && q != '\'' {
			// Unquoted value: error, skip the value token.
			for i < len(body) && !isXmlWhitespace(body[i]) {
				i++
			}
			continue
		}
		i++
		valStart := i
		for i < len(body) && body[i] != q {
			i++
		}
		rawVal := body[valStart:i]
		if i < len(body) {
			i++ // closing quote
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		val, ok := unescapeQuickXml(rawVal)
		if !ok {
			val = ""
		}
		m[key] = val
		// Also store by local name for namespace-prefixed attrs (e.g. xsi:type → type)
		if pos := strings.LastIndexByte(key, ':'); pos >= 0 {
			local := key[pos+1:]
			if _, exists := m[local]; !exists {
				m[local] = val
			}
		}
	}
	return &attrMap{m: m}
}

// unescapeQuickXml replicates quick-xml 0.36 `unescape`: only the predefined
// entities (lt, gt, amp, apos, quot) and numeric character references are
// recognised. Any other or unterminated entity, or invalid UTF-8, fails
// (returns false) — the caller then uses "" as the Rust code does with
// `unwrap_or_default()`.
func unescapeQuickXml(raw []byte) (string, bool) {
	if !utf8.Valid(raw) {
		return "", false
	}
	s := string(raw)
	if strings.IndexByte(s, '&') < 0 {
		return s, true
	}
	var sb strings.Builder
	for {
		amp := strings.IndexByte(s, '&')
		if amp < 0 {
			sb.WriteString(s)
			break
		}
		sb.WriteString(s[:amp])
		rest := s[amp+1:]
		semi := strings.IndexByte(rest, ';')
		if semi < 0 {
			return "", false
		}
		ent := rest[:semi]
		switch ent {
		case "lt":
			sb.WriteByte('<')
		case "gt":
			sb.WriteByte('>')
		case "amp":
			sb.WriteByte('&')
		case "apos":
			sb.WriteByte('\'')
		case "quot":
			sb.WriteByte('"')
		default:
			if !strings.HasPrefix(ent, "#") {
				return "", false
			}
			r, ok := parseCharRef(ent[1:])
			if !ok {
				return "", false
			}
			sb.WriteRune(r)
		}
		s = rest[semi+1:]
	}
	return sb.String(), true
}

func parseCharRef(num string) (rune, bool) {
	var code uint64
	var err error
	if strings.HasPrefix(num, "x") {
		hex := num[1:]
		if hex == "" || !allDigits(hex, true) {
			return 0, false
		}
		code, err = strconv.ParseUint(hex, 16, 32)
	} else {
		if num == "" || !allDigits(num, false) {
			return 0, false
		}
		code, err = strconv.ParseUint(num, 10, 32)
	}
	if err != nil {
		return 0, false
	}
	if code == 0 || (code >= 0xD800 && code <= 0xDFFF) || code > utf8.MaxRune {
		return 0, false
	}
	return rune(code), true
}

func allDigits(s string, hex bool) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
		case hex && ((c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')):
		default:
			return false
		}
	}
	return true
}
