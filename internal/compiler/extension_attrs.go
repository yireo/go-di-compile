package compiler

import (
	"bytes"
	"encoding/xml"
	"io"
	"math"
	"os"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/yireo/go-di-compile/internal/codegen"
	"github.com/yireo/go-di-compile/internal/fsutil"
	"github.com/yireo/go-di-compile/internal/phpextract"
)

// ---------------------------------------------------------------------------
// Minimal quick-xml (0.36, default config) event emulation.
//
// The Rust code drives `quick_xml::Reader` with its default configuration
// (check_end_names=true, allow_unmatched_ends=false) and stops at the first
// error. This drives encoding/xml's RawToken (non-strict, no namespace
// translation) and reads the raw bytes of each start tag (via InputOffset) to
// distinguish Empty (`<x/>`) from Start events and to read raw attributes,
// in the same way internal/dixml/parser.go reproduces quick-xml semantics.
// ---------------------------------------------------------------------------

type qxEventKind int

const (
	qxStart qxEventKind = iota
	qxEmpty
	qxEnd
)

type qxEvent struct {
	kind qxEventKind
	// Raw qualified name as written (e.g. `prefix:local`).
	name string
	// Raw start tag bytes (`<name ...>` / `<name .../>`); nil for End.
	raw []byte
}

// qxReadEvents calls fn for every Start/Empty/End event until EOF, a reader
// error (quick-xml `Err(_) => break`), or fn returning false.
func qxReadEvents(content []byte, fn func(ev qxEvent) bool) {
	d := xml.NewDecoder(bytes.NewReader(content))
	d.Strict = false
	d.CharsetReader = func(_ string, input io.Reader) (io.Reader, error) { return input, nil }

	var opened []string
	skipSyntheticEnd := false
	for {
		start := d.InputOffset()
		tok, err := d.RawToken()
		end := d.InputOffset()
		if err != nil {
			return
		}
		switch t := tok.(type) {
		case xml.StartElement:
			raw := content[start:end]
			name := qxRawName(t.Name)
			if bytes.HasSuffix(raw, []byte("/>")) {
				// encoding/xml reports a self-closing tag as Start + End;
				// quick-xml reports a single Empty event.
				skipSyntheticEnd = true
				if !fn(qxEvent{kind: qxEmpty, name: name, raw: raw}) {
					return
				}
				continue
			}
			opened = append(opened, name)
			if !fn(qxEvent{kind: qxStart, name: name, raw: raw}) {
				return
			}
		case xml.EndElement:
			if skipSyntheticEnd {
				skipSyntheticEnd = false
				continue
			}
			name := qxRawName(t.Name)
			if len(opened) == 0 {
				// quick-xml: UnmatchedEndTag error.
				return
			}
			expected := opened[len(opened)-1]
			opened = opened[:len(opened)-1]
			if expected != name {
				// quick-xml: EndEventMismatch error.
				return
			}
			if !fn(qxEvent{kind: qxEnd, name: name}) {
				return
			}
		}
	}
}

func qxRawName(n xml.Name) string {
	if n.Space != "" {
		return n.Space + ":" + n.Local
	}
	return n.Local
}

func qxIsWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

// eventAttr returns the raw (not unescaped) value of the first well-formed
// attribute whose raw key equals `key`, mirroring
// `e.attributes().flatten()` + `a.value` in the Rust code.
func eventAttr(raw []byte, key string) (string, bool) {
	body := raw
	if len(body) > 0 && body[0] == '<' {
		body = body[1:]
	}
	if bytes.HasSuffix(body, []byte("/>")) {
		body = body[:len(body)-2]
	} else if len(body) > 0 && body[len(body)-1] == '>' {
		body = body[:len(body)-1]
	}
	i := 0
	for i < len(body) && !qxIsWhitespace(body[i]) {
		i++
	}
	for {
		for i < len(body) && qxIsWhitespace(body[i]) {
			i++
		}
		if i >= len(body) {
			return "", false
		}
		keyStart := i
		for i < len(body) && !qxIsWhitespace(body[i]) && body[i] != '=' {
			i++
		}
		k := string(body[keyStart:i])
		j := i
		for j < len(body) && qxIsWhitespace(body[j]) {
			j++
		}
		if j >= len(body) || body[j] != '=' {
			// Attribute without value: error, skipped.
			continue
		}
		i = j + 1
		for i < len(body) && qxIsWhitespace(body[i]) {
			i++
		}
		if i >= len(body) {
			return "", false
		}
		q := body[i]
		if q != '"' && q != '\'' {
			// Unquoted value: error, skipped.
			for i < len(body) && !qxIsWhitespace(body[i]) {
				i++
			}
			continue
		}
		i++
		valStart := i
		for i < len(body) && body[i] != q {
			i++
		}
		val := body[valStart:i]
		if i < len(body) {
			i++
		}
		if k == key {
			if !utf8.Valid(val) {
				return "", false
			}
			return string(val), true
		}
	}
}

func localName(name string) string {
	if pos := strings.IndexByte(name, ':'); pos >= 0 {
		return name[pos+1:]
	}
	return name
}

// extReadUtf8File mirrors `std::fs::read_to_string` (fails on invalid UTF-8).
func extReadUtf8File(path string) ([]byte, bool) {
	content, err := fsutil.ReadFile(path)
	if err != nil || !utf8.Valid(content) {
		return nil, false
	}
	return content, true
}

func extPathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// ---------------------------------------------------------------------------

func findExtensionAttributesFiles(magentoRoot string, modulePaths []string, moduleOrder map[string]int) []string {
	// Magento composes XML by module load order (app/etc/config.php), not by
	// filesystem path order. Preserve that so generated Extension* method order
	// matches PHP compile output.
	type orderedFile struct {
		order        uint64
		discoveryIdx int
		file         string
	}
	var orderedFiles []orderedFile
	for discoveryIdx, modulePath := range modulePaths {
		file := modJoinPath(modulePath, "etc/extension_attributes.xml")
		if extPathExists(file) {
			order := uint64(math.MaxUint64/2) + uint64(discoveryIdx)
			if name, ok := readModuleNameFromModuleXml(modulePath); ok {
				if o, ok := moduleOrder[name]; ok {
					order = uint64(o)
				}
			}
			orderedFiles = append(orderedFiles, orderedFile{order, discoveryIdx, file})
		}
	}
	sort.SliceStable(orderedFiles, func(i, j int) bool {
		a, b := orderedFiles[i], orderedFiles[j]
		if a.order != b.order {
			return a.order < b.order
		}
		if a.discoveryIdx != b.discoveryIdx {
			return a.discoveryIdx < b.discoveryIdx
		}
		return a.file < b.file
	})

	files := []string{}
	seen := map[string]struct{}{}
	for _, of := range orderedFiles {
		if _, dup := seen[of.file]; !dup {
			seen[of.file] = struct{}{}
			files = append(files, of.file)
		}
	}
	appEtc := modJoinPath(magentoRoot, "app/etc/extension_attributes.xml")
	if extPathExists(appEtc) {
		if _, dup := seen[appEtc]; !dup {
			seen[appEtc] = struct{}{}
			files = append(files, appEtc)
		}
	}
	return files
}

func parseExtensionAttributesFiles(files []string) map[string][]codegen.ExtensionAttributeSpec {
	out := map[string][]codegen.ExtensionAttributeSpec{}
	for _, file := range files {
		content, ok := extReadUtf8File(file)
		if !ok {
			continue
		}

		var currentFor *string
		qxReadEvents(content, func(ev qxEvent) bool {
			switch ev.kind {
			case qxStart:
				switch localName(ev.name) {
				case "extension_attributes":
					if v, ok := eventAttr(ev.raw, "for"); ok {
						s := strings.TrimLeft(strings.TrimSpace(v), `\`)
						currentFor = &s
					} else {
						currentFor = nil
					}
				case "attribute":
					maybeCollectExtensionAttribute(ev.raw, currentFor, out)
				}
			case qxEmpty:
				if localName(ev.name) == "attribute" {
					maybeCollectExtensionAttribute(ev.raw, currentFor, out)
				}
			case qxEnd:
				if localName(ev.name) == "extension_attributes" {
					currentFor = nil
				}
			}
			return true
		})
	}

	for k, attrs := range out {
		out[k] = dedupeAttributesKeepLast(attrs)
	}

	return out
}

func maybeCollectExtensionAttribute(
	e []byte,
	currentFor *string,
	out map[string][]codegen.ExtensionAttributeSpec,
) {
	if currentFor == nil {
		return
	}
	sourceInterface := *currentFor
	code, ok := eventAttr(e, "code")
	if !ok {
		return
	}
	phpType, ok := eventAttr(e, "type")
	if !ok {
		return
	}
	if strings.TrimSpace(code) == "" || strings.TrimSpace(phpType) == "" {
		return
	}
	out[sourceInterface] = append(out[sourceInterface], codegen.ExtensionAttributeSpec{
		Code:    strings.TrimSpace(code),
		PhpType: strings.TrimSpace(phpType),
	})
}

func dedupeAttributesKeepLast(attrs []codegen.ExtensionAttributeSpec) []codegen.ExtensionAttributeSpec {
	seen := map[string]struct{}{}
	out := []codegen.ExtensionAttributeSpec{}
	for i := len(attrs) - 1; i >= 0; i-- {
		attr := attrs[i]
		if _, dup := seen[attr.Code]; !dup {
			seen[attr.Code] = struct{}{}
			out = append(out, attr)
		}
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

func collectExtensionSpecs(
	classMap map[string]*phpextract.ClassInfo,
	xmlAttrs map[string][]codegen.ExtensionAttributeSpec,
) []codegen.ExtensionSpec {
	specsByInterface := map[string]*codegen.ExtensionSpec{}
	cloneAttrs := func(a []codegen.ExtensionAttributeSpec) []codegen.ExtensionAttributeSpec {
		return append([]codegen.ExtensionAttributeSpec{}, a...)
	}

	// Path 1: extension_attributes.xml declarations.
	xmlKeys := make([]string, 0, len(xmlAttrs))
	for k := range xmlAttrs {
		xmlKeys = append(xmlKeys, k)
	}
	sort.Strings(xmlKeys)
	for _, sourceInterface := range xmlKeys {
		if _, ok := classMap[sourceInterface]; !ok {
			continue
		}
		extInterface, extClass, ok := deriveExtensionNamesFromSourceInterface(sourceInterface)
		if !ok {
			continue
		}
		specsByInterface[extInterface] = &codegen.ExtensionSpec{
			SourceInterfaceFqcn:    sourceInterface,
			ExtensionInterfaceFqcn: extInterface,
			ExtensionClassFqcn:     extClass,
			Attributes:             cloneAttrs(xmlAttrs[sourceInterface]),
		}
	}

	// Path 2: PHP interface method pattern (getExtensionAttributes return type).
	// Rust iterates FxHashMap values here (first owner wins on collisions);
	// iterate in sorted key order for determinism.
	classKeys := make([]string, 0, len(classMap))
	for k := range classMap {
		classKeys = append(classKeys, k)
	}
	sort.Strings(classKeys)
	for _, key := range classKeys {
		info := classMap[key]
		if info == nil || info.Kind != phpextract.KindInterface {
			continue
		}
		var getExt *phpextract.MethodSignature
		for i := range info.PublicMethods {
			if info.PublicMethods[i].Name == "getExtensionAttributes" {
				getExt = &info.PublicMethods[i]
				break
			}
		}
		if getExt == nil {
			continue
		}

		var extInterface string
		var fromSig, fromDoc bool
		var sigVal, docVal string
		if getExt.ReturnType != nil {
			if t, ok := firstNonNullTypeHintArm(*getExt.ReturnType); ok && strings.HasSuffix(t, "ExtensionInterface") {
				sigVal, fromSig = t, true
			}
		}
		if r, ok := parseGetExtensionAttributesReturnFromDocblock(info.Path); ok {
			if t, ok := firstNonNullTypeHintArm(r); ok && strings.HasSuffix(t, "ExtensionInterface") {
				docVal, fromDoc = t, true
			}
		}
		switch {
		case fromSig:
			extInterface = sigVal
		case fromDoc:
			extInterface = docVal
		default:
			continue
		}
		if !strings.HasSuffix(extInterface, "Interface") {
			continue
		}
		extClass := extInterface[:len(extInterface)-len("Interface")]
		sourceInterface := info.Fqcn

		if spec, ok := specsByInterface[extInterface]; ok {
			// Keep the first resolved owner by default (XML path is already
			// deterministic and should remain authoritative). Only replace
			// when we can enrich an empty-attributes spec from XML.
			if len(spec.Attributes) == 0 {
				if attrs, ok := xmlAttrs[sourceInterface]; ok {
					spec.SourceInterfaceFqcn = sourceInterface
					spec.ExtensionClassFqcn = extClass
					spec.Attributes = cloneAttrs(attrs)
				}
			}
		} else {
			specsByInterface[extInterface] = &codegen.ExtensionSpec{
				SourceInterfaceFqcn:    sourceInterface,
				ExtensionInterfaceFqcn: extInterface,
				ExtensionClassFqcn:     extClass,
				Attributes:             cloneAttrs(xmlAttrs[sourceInterface]),
			}
		}
	}

	specs := make([]codegen.ExtensionSpec, 0, len(specsByInterface))
	for _, s := range specsByInterface {
		specs = append(specs, *s)
	}
	sort.SliceStable(specs, func(i, j int) bool {
		if specs[i].ExtensionInterfaceFqcn != specs[j].ExtensionInterfaceFqcn {
			return specs[i].ExtensionInterfaceFqcn < specs[j].ExtensionInterfaceFqcn
		}
		return specs[i].ExtensionClassFqcn < specs[j].ExtensionClassFqcn
	})
	return specs
}

func deriveExtensionNamesFromSourceInterface(sourceInterface string) (string, string, bool) {
	const suffix = "Interface"
	if !strings.HasSuffix(sourceInterface, suffix) {
		return "", "", false
	}
	base := sourceInterface[:len(sourceInterface)-len(suffix)]
	return base + "ExtensionInterface", base + "Extension", true
}

func firstNonNullTypeHintArm(typeHint string) (string, bool) {
	for _, arm := range strings.Split(typeHint, "|") {
		arm = strings.TrimSpace(arm)
		arm = strings.TrimLeft(strings.TrimLeft(arm, "?"), `\`)
		if arm != "" && arm != "null" && arm != "false" && arm != "true" {
			return arm, true
		}
	}
	return "", false
}

// extRsLines mirrors Rust `str::lines` (split on '\n', strip a trailing '\r',
// no trailing empty line).
func extRsLines(s string) []string {
	if s == "" {
		return nil
	}
	lines := strings.Split(s, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	for i, l := range lines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	return lines
}

func parseGetExtensionAttributesReturnFromDocblock(path string) (string, bool) {
	raw, ok := extReadUtf8File(path)
	if !ok {
		return "", false
	}
	content := string(raw)
	funcPos := strings.Index(content, "function getExtensionAttributes")
	if funcPos < 0 {
		return "", false
	}
	docStart := strings.LastIndex(content[:funcPos], "/**")
	if docStart < 0 {
		return "", false
	}
	rel := strings.LastIndex(content[docStart:funcPos], "*/")
	if rel < 0 {
		return "", false
	}
	docEnd := rel + docStart
	if docEnd <= docStart {
		return "", false
	}
	doc := content[docStart:docEnd]
	for _, rawLine := range extRsLines(doc) {
		line := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(rawLine), "*"))
		if rest, ok := strings.CutPrefix(line, "@return"); ok {
			fields := strings.Fields(rest)
			if len(fields) == 0 {
				return "", false
			}
			token := strings.TrimSpace(fields[0])
			if token != "" {
				return token, true
			}
		}
	}
	return "", false
}
