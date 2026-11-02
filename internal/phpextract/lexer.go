package phpextract

import (
	"strings"
	"unicode/utf8"

	"github.com/yireo/go-di-compile/internal/fsutil"
)

// Tier 1 custom state-machine PHP lexer.
//
// Extracts ClassInfo from a PHP file without a full parse tree.
// Handles ~99% of Magento PHP files. Returns an Unsupported LexError for
// intersection types or unsupported patterns, triggering escalation to the
// next tier.

// LexerExtract is the Go equivalent of Rust `Lexer::extract(path)`.
// LexerExtractBytes runs the Tier 1 lexer on in-memory source. path is only
// recorded in the resulting ClassInfo.
func LexerExtractBytes(path string, src []byte) (*ClassInfo, *LexError) {
	return newScanner(src).extractClass(path)
}

func LexerExtract(path string) (*ClassInfo, *LexError) {
	bytes, err := fsutil.ReadFile(path)
	if err != nil {
		return nil, &LexError{Kind: LexIO, IOErr: err}
	}
	s := newScanner(bytes)
	return s.extractClass(path)
}

func lexUnsupported(reason string) *LexError {
	return &LexError{Kind: LexUnsupported, Reason: reason}
}

type scanner struct {
	src []byte
	pos int
	// Current file namespace (populated when `namespace` keyword is parsed).
	namespace string
	// File-level `use` imports: short alias (lowercased) → fully-qualified class name.
	useMap map[string]string
}

func newScanner(src []byte) *scanner {
	return &scanner{src: src, useMap: map[string]string{}}
}

func (s *scanner) at(offset int) byte {
	i := s.pos + offset
	if i < len(s.src) {
		return s.src[i]
	}
	return 0
}

func (s *scanner) peek() byte { return s.at(0) }

func (s *scanner) advance(n int) {
	s.pos += n
	if s.pos > len(s.src) {
		s.pos = len(s.src)
	}
}

func (s *scanner) isEOF() bool { return s.pos >= len(s.src) }

func (s *scanner) skipWs() {
	for !s.isEOF() {
		switch s.peek() {
		case ' ', '\t', '\n', '\r':
			s.advance(1)
		default:
			return
		}
	}
}

func (s *scanner) skipLineComment() {
	for !s.isEOF() && s.peek() != '\n' {
		s.advance(1)
	}
}

func (s *scanner) skipBlockComment() {
	for !s.isEOF() {
		if s.peek() == '*' && s.at(1) == '/' {
			s.advance(2)
			return
		}
		s.advance(1)
	}
}

func (s *scanner) skipSqString() {
	for !s.isEOF() {
		switch s.peek() {
		case '\\':
			s.advance(2)
		case '\'':
			s.advance(1)
			return
		default:
			s.advance(1)
		}
	}
}

func (s *scanner) skipDqString() {
	for !s.isEOF() {
		switch s.peek() {
		case '\\':
			s.advance(2)
		case '"':
			s.advance(1)
			return
		default:
			s.advance(1)
		}
	}
}

func (s *scanner) skipHeredoc() {
	s.skipWs()
	quote := byte(0)
	if s.peek() == '\'' || s.peek() == '"' {
		quote = s.peek()
		s.advance(1)
	}
	labelStart := s.pos
	for !s.isEOF() && isIdentChar(s.peek()) {
		s.advance(1)
	}
	label := s.src[labelStart:s.pos]
	if quote != 0 && s.peek() == quote {
		s.advance(1)
	}
	if len(label) == 0 {
		return
	}
	for !s.isEOF() && s.peek() != '\n' {
		s.advance(1)
	}
	// PHP 7.3+ flexible heredoc: the closing label may be indented and may be
	// followed by any non-identifier character (`;`, `,`, `)`, ...). The
	// terminator after the label is left for the caller.
	for {
		if s.isEOF() {
			return
		}
		if s.peek() == '\n' {
			s.advance(1)
		}
		lineStart := s.pos
		for !s.isEOF() && (s.peek() == ' ' || s.peek() == '\t') {
			s.advance(1)
		}
		if len(s.src) >= s.pos+len(label) && string(s.src[s.pos:s.pos+len(label)]) == string(label) {
			after := s.pos + len(label)
			if after >= len(s.src) || !isIdentChar(s.src[after]) {
				s.advance(len(label))
				return
			}
		}
		s.pos = lineStart
		for !s.isEOF() && s.peek() != '\n' {
			s.advance(1)
		}
	}
}

func (s *scanner) skipNoise() {
	for {
		s.skipWs()
		if s.isEOF() {
			return
		}
		switch {
		case s.peek() == '/' && s.at(1) == '/':
			s.advance(2)
			s.skipLineComment()
		case s.peek() == '/' && s.at(1) == '*':
			s.advance(2)
			s.skipBlockComment()
		case s.peek() == '#' && s.at(1) != '[':
			s.advance(1)
			s.skipLineComment()
		case s.peek() == '\'':
			s.advance(1)
			s.skipSqString()
		case s.peek() == '"':
			s.advance(1)
			s.skipDqString()
		case s.peek() == '<' && s.at(1) == '<' && s.at(2) == '<':
			s.advance(3)
			s.skipHeredoc()
		default:
			return
		}
	}
}

func (s *scanner) readWord() []byte {
	start := s.pos
	for !s.isEOF() && isWordChar(s.peek()) {
		s.advance(1)
	}
	return s.src[start:s.pos]
}

func (s *scanner) peekWordEq(keyword string) bool {
	saved := s.pos
	s.skipNoise()
	if !isWordStart(s.peek()) {
		s.pos = saved
		return false
	}
	w := s.readWord()
	eq := asciiEqualFold(w, keyword)
	s.pos = saved
	return eq
}

func (s *scanner) extractClass(path string) (*ClassInfo, *LexError) {
	s.findPhpOpenTag()

	namespace := ""
	var className *string
	kind := KindClass
	isAbstract := false
	isFinal := false
	var extends *string
	implements := []string{}

loop:
	for {
		s.skipNoise()
		if s.isEOF() {
			break
		}
		b := s.peek()
		if !isWordStart(b) {
			s.advance(1)
			continue
		}
		word := s.readWord()
		switch string(word) {
		case "namespace":
			ns, err := s.readNamespaceDecl()
			if err != nil {
				return nil, err
			}
			namespace = ns
			s.namespace = namespace
		case "use":
			// File-level use statement (before the class keyword).
			// Class-level `use TraitName;` cannot appear here since we
			// haven't entered the class body yet.
			s.readUseStmt()
		case "abstract":
			s.skipNoise()
			if s.peekWordEq("class") {
				s.readWord()
				isAbstract = true
				kind = KindAbstractClass
				n, err := s.readClassHeader(&extends, &implements)
				if err != nil {
					return nil, err
				}
				className = &n
				break loop
			}
		case "final":
			isFinal = true
			s.skipNoise()
			if s.peekWordEq("abstract") {
				s.readWord()
				s.skipNoise()
			}
			if s.peekWordEq("readonly") {
				s.readWord()
				s.skipNoise()
			}
			if s.peekWordEq("class") {
				s.readWord()
				kind = KindClass
				n, err := s.readClassHeader(&extends, &implements)
				if err != nil {
					return nil, err
				}
				className = &n
				break loop
			}
		case "readonly":
			s.skipNoise()
			if s.peekWordEq("class") {
				s.readWord()
				kind = KindClass
				n, err := s.readClassHeader(&extends, &implements)
				if err != nil {
					return nil, err
				}
				className = &n
				break loop
			}
		case "class":
			kind = KindClass
			n, err := s.readClassHeader(&extends, &implements)
			if err != nil {
				return nil, err
			}
			className = &n
			break loop
		case "interface":
			kind = KindInterface
			n, err := s.readClassHeader(&extends, &implements)
			if err != nil {
				return nil, err
			}
			className = &n
			break loop
		case "trait":
			kind = KindTrait
			n, err := s.readClassHeader(&extends, &implements)
			if err != nil {
				return nil, err
			}
			className = &n
			break loop
		case "enum":
			return nil, lexUnsupported("enum")
		}
	}

	if className == nil {
		return nil, lexUnsupported("no_class")
	}
	name := *className

	fqcn := name
	if namespace != "" {
		fqcn = namespace + "\\" + name
	}

	constructor, publicMethods, err := s.parseClassBody()
	if err != nil {
		return nil, err
	}

	return &ClassInfo{
		Path:          path,
		Namespace:     namespace,
		Name:          name,
		Fqcn:          fqcn,
		Kind:          kind,
		Extends:       extends,
		Implements:    implements,
		Constructor:   constructor,
		IsAbstract:    isAbstract,
		IsFinal:       isFinal,
		PublicMethods: publicMethods,
	}, nil
}

func (s *scanner) findPhpOpenTag() {
	for !s.isEOF() {
		if s.peek() == '<' && s.at(1) == '?' {
			s.advance(2)
			if strings.HasPrefix(string(s.src[s.pos:]), "php") {
				s.advance(3)
			} else if s.peek() == '=' {
				s.advance(1)
			}
			return
		}
		s.advance(1)
	}
}

func (s *scanner) readNamespaceDecl() (string, *LexError) {
	s.skipWs()
	var ns strings.Builder
	for !s.isEOF() {
		b := s.peek()
		if isWordChar(b) {
			ns.Write(s.readWord())
		} else if b == '\\' {
			ns.WriteByte('\\')
			s.advance(1)
		} else {
			break
		}
	}
	for !s.isEOF() {
		b := s.peek()
		if b == ';' || b == '{' {
			s.advance(1)
			break
		}
		s.advance(1)
	}
	return ns.String(), nil
}

// readUseStmt parses a file-level `use` statement and populates useMap.
//
// Handles:
//
//	use Foo\Bar;                       → Bar → Foo\Bar
//	use Foo\Bar as Baz;                → Baz → Foo\Bar
//	use Foo\Bar\{Baz, Qux as Q};       → Baz → Foo\Bar\Baz, Q → Foo\Bar\Qux
//	use function ...; use const ...;   → ignored
func (s *scanner) readUseStmt() {
	s.skipNoise()
	// Skip `use function` and `use const`
	saved := s.pos
	if isWordStart(s.peek()) {
		w := string(s.readWord())
		if w == "function" || w == "const" {
			s.skipToSemicolon()
			return
		}
		s.pos = saved
	}
	// Skip leading `\`
	if s.peek() == '\\' {
		s.advance(1)
	}
	// Read base FQCN parts
	base := ""
	for {
		b := s.peek()
		if isWordChar(b) || b == '_' {
			base += string(s.readWord())
		} else if b == '\\' {
			s.advance(1)
			// Group import: use Foo\Bar\{Baz, Qux as Q};
			if s.peek() == '{' {
				s.advance(1)
				for {
					s.skipNoise()
					if s.isEOF() || s.peek() == '}' {
						break
					}
					if s.peek() == ',' {
						s.advance(1)
						continue
					}
					// Read one entry in the group
					part := ""
					for {
						c := s.peek()
						if isWordChar(c) || c == '_' {
							part += string(s.readWord())
						} else if c == '\\' {
							part += "\\"
							s.advance(1)
						} else {
							break
						}
					}
					// Optional `as Alias`
					alias, ok := s.tryReadAsAlias()
					if !ok {
						alias = lastSegment(part)
					}
					if alias != "" && part != "" {
						s.useMap[asciiLower(alias)] = base + "\\" + part
					}
				}
				s.skipNoise()
				if s.peek() == '}' {
					s.advance(1)
				}
				s.skipNoise()
				if s.peek() == ';' {
					s.advance(1)
				}
				return
			}
			base += "\\"
		} else {
			break
		}
	}
	if base == "" {
		s.skipToSemicolon()
		return
	}
	// Optional `as Alias`
	alias, ok := s.tryReadAsAlias()
	if !ok {
		alias = lastSegment(base)
	}
	if alias != "" {
		s.useMap[asciiLower(alias)] = base
	}
	s.skipNoise()
	if s.peek() == ';' {
		s.advance(1)
	}
}

// lastSegment mirrors `s.split('\\').next_back().unwrap_or(s)`.
func lastSegment(s string) string {
	if i := strings.LastIndexByte(s, '\\'); i >= 0 {
		return s[i+1:]
	}
	return s
}

func (s *scanner) tryReadAsAlias() (string, bool) {
	s.skipNoise()
	saved := s.pos
	if !isWordStart(s.peek()) {
		return "", false
	}
	w := string(s.readWord())
	if w == "as" {
		s.skipNoise()
		if isWordStart(s.peek()) {
			alias := s.readWord()
			return string(alias), true
		}
	}
	s.pos = saved
	return "", false
}

func (s *scanner) skipToSemicolon() {
	for !s.isEOF() && s.peek() != ';' {
		s.advance(1)
	}
	if s.peek() == ';' {
		s.advance(1)
	}
}

// resolveType resolves a bare (non-absolute) PHP type hint to a FQCN using
// the current namespace and file-level use imports.
func (s *scanner) resolveType(raw string) string {
	// Primitives stay as-is — they are never FQCNs.
	if isPrimitiveType(raw) {
		return raw
	}
	// The first segment determines whether there's a use-import match.
	first := raw
	if i := strings.IndexByte(raw, '\\'); i >= 0 {
		first = raw[:i]
	}
	if mapped, ok := s.useMap[asciiLower(first)]; ok {
		if strings.Contains(raw, "\\") {
			// e.g. `use Foo\Bar;` + type `Bar\Baz` → `Foo\Bar\Baz`
			rest := raw[len(first)+1:]
			return mapped + "\\" + rest
		}
		return mapped
	}
	// Relative to current namespace.
	if s.namespace == "" {
		return raw
	}
	return s.namespace + "\\" + raw
}

func (s *scanner) readClassHeader(extends **string, implements *[]string) (string, *LexError) {
	s.skipNoise()
	if !isWordStart(s.peek()) {
		return "", lexUnsupported("anonymous_class")
	}
	name := string(s.readWord())

	for {
		s.skipNoise()
		if s.isEOF() {
			return "", &LexError{Kind: LexUnexpectedEOF}
		}
		b := s.peek()
		if b == '{' {
			s.advance(1)
			break
		}
		if !isWordStart(b) {
			s.advance(1)
			continue
		}
		word := string(s.readWord())
		switch word {
		case "extends":
			fqn, err := s.readFqn()
			if err != nil {
				return "", err
			}
			if *extends == nil {
				*extends = StrPtr(fqn)
			} else if fqn != "" {
				*implements = append(*implements, fqn)
			}
			for {
				s.skipNoise()
				if s.peek() == ',' {
					s.advance(1)
					extra, err := s.readFqn()
					if err != nil {
						return "", err
					}
					if extra != "" {
						*implements = append(*implements, extra)
					}
				} else {
					break
				}
			}
		case "implements":
			if err := s.readFqnList(implements); err != nil {
				return "", err
			}
		}
	}

	return name, nil
}

func (s *scanner) readFqn() (string, *LexError) {
	s.skipNoise()
	absolute := s.peek() == '\\'
	if absolute {
		s.advance(1)
	}
	var b strings.Builder
	for {
		c := s.peek()
		if isWordChar(c) {
			b.Write(s.readWord())
		} else if c == '\\' {
			b.WriteByte('\\')
			s.advance(1)
		} else {
			break
		}
	}
	fqn := b.String()
	if !absolute && fqn != "" {
		fqn = s.resolveType(fqn)
	}
	return fqn, nil
}

func (s *scanner) readFqnList(list *[]string) *LexError {
	for {
		fqn, err := s.readFqn()
		if err != nil {
			return err
		}
		if fqn != "" {
			*list = append(*list, fqn)
		}
		s.skipNoise()
		if s.peek() == ',' {
			s.advance(1)
		} else {
			break
		}
	}
	return nil
}

func (s *scanner) parseClassBody() (*Constructor, []MethodSignature, *LexError) {
	var constructor *Constructor
	publicMethods := []MethodSignature{}
	depth := 1

	for {
		if s.isEOF() || depth == 0 {
			break
		}

		if depth != 1 {
			switch {
			case s.peek() == '\'':
				s.advance(1)
				s.skipSqString()
			case s.peek() == '"':
				s.advance(1)
				s.skipDqString()
			case s.peek() == '/' && s.at(1) == '/':
				s.advance(2)
				s.skipLineComment()
			case s.peek() == '/' && s.at(1) == '*':
				s.advance(2)
				s.skipBlockComment()
			case s.peek() == '#' && s.at(1) != '[':
				s.advance(1)
				s.skipLineComment()
			case s.peek() == '<' && s.at(1) == '<' && s.at(2) == '<':
				s.advance(3)
				s.skipHeredoc()
			case s.peek() == '{':
				depth++
				s.advance(1)
			case s.peek() == '}':
				depth--
				s.advance(1)
			default:
				s.advance(1)
			}
			continue
		}

		// depth == 1
		s.skipNoise()
		if s.isEOF() {
			break
		}

		b := s.peek()
		if b == '{' {
			depth++
			s.advance(1)
			continue
		}
		if b == '}' {
			depth--
			s.advance(1)
			continue
		}
		if b == '#' && s.at(1) == '[' {
			s.skipPhpAttribute()
			continue
		}

		if !isWordStart(b) {
			s.advance(1)
			continue
		}

		isFinalMethod := false
		isPublic := false
		isStatic := false
		sawFunction := false

		firstWord := string(s.readWord())
		switch firstWord {
		case "abstract", "final", "public", "private", "protected", "static", "readonly", "function":
		default:
			s.skipToStmtEnd(&depth)
			continue
		}

		current := firstWord
	modifiers:
		for {
			switch current {
			case "abstract":
				// is_abstract_method is tracked but unused in the Rust implementation.
			case "final":
				isFinalMethod = true
			case "public":
				isPublic = true
			case "private", "protected":
			case "static":
				isStatic = true
			case "readonly":
			case "function":
				sawFunction = true
				break modifiers
			default:
				break modifiers
			}
			s.skipNoise()
			if isWordStart(s.peek()) {
				current = string(s.readWord())
			} else {
				break
			}
		}

		if !sawFunction {
			s.skipToStmtEnd(&depth)
			continue
		}

		returnsReference := false
		s.skipNoise()
		if s.peek() == '&' {
			returnsReference = true
			s.advance(1)
			s.skipNoise()
		}
		if !isWordStart(s.peek()) {
			s.skipToStmtEnd(&depth)
			continue
		}
		methodName := string(s.readWord())

		s.skipNoise()
		if s.peek() != '(' {
			s.skipToStmtEnd(&depth)
			continue
		}
		s.advance(1)

		if methodName == "__construct" {
			params, err := s.parseParamList()
			if err != nil {
				return nil, nil, err
			}
			constructor = &Constructor{Params: params}
			s.skipNoise()
			if s.peek() == ':' {
				s.advance(1)
				s.skipNoise()
				if err := s.skipTypeHint(); err != nil {
					return nil, nil, err
				}
			}
			s.skipMethodBodyBraces()
		} else if isPublic && !isFinalMethod {
			params, err := s.parseMethodParams()
			if err != nil {
				return nil, nil, err
			}
			s.skipNoise()
			var returnType *string
			if s.peek() == ':' {
				s.advance(1)
				s.skipNoise()
				rt, err := s.readReturnType()
				if err != nil {
					return nil, nil, err
				}
				returnType = StrPtr(rt)
			}
			s.skipMethodBodyBraces()
			publicMethods = append(publicMethods, MethodSignature{
				Name:             methodName,
				Params:           params,
				ReturnType:       returnType,
				IsStatic:         isStatic,
				ReturnsReference: returnsReference,
			})
		} else {
			s.skipToMatchingParen()
			s.skipNoise()
			if s.peek() == ':' {
				s.advance(1)
				s.skipNoise()
				if err := s.skipTypeHint(); err != nil {
					return nil, nil, err
				}
			}
			s.skipMethodBodyBraces()
		}
	}

	return constructor, publicMethods, nil
}

func (s *scanner) skipToStmtEnd(depth *int) {
	for {
		s.skipNoise()
		if s.isEOF() {
			break
		}
		switch s.peek() {
		case ';':
			s.advance(1)
			return
		case '{':
			*depth++
			s.advance(1)
			return
		case '}':
			if *depth > 0 {
				*depth--
			}
			s.advance(1)
			return
		default:
			s.advance(1)
		}
	}
}

func (s *scanner) parseParamList() ([]ConstructorParam, *LexError) {
	params := []ConstructorParam{}
	for {
		s.skipNoise()
		if s.isEOF() {
			break
		}
		if s.peek() == ')' {
			s.advance(1)
			break
		}
		if s.peek() == ',' {
			s.advance(1)
			continue
		}
		if s.peek() == '#' && s.at(1) == '[' {
			s.skipPhpAttribute()
			continue
		}
		p, err := s.parseOneCtorParam()
		if err != nil {
			return nil, err
		}
		if p != nil {
			params = append(params, *p)
		}
	}
	return params, nil
}

func (s *scanner) parseMethodParams() ([]MethodParam, *LexError) {
	params := []MethodParam{}
	for {
		s.skipNoise()
		if s.isEOF() {
			break
		}
		if s.peek() == ')' {
			s.advance(1)
			break
		}
		if s.peek() == ',' {
			s.advance(1)
			continue
		}
		if s.peek() == '#' && s.at(1) == '[' {
			s.skipPhpAttribute()
			continue
		}
		p, err := s.parseOneMethodParam()
		if err != nil {
			return nil, err
		}
		if p != nil {
			params = append(params, *p)
		}
	}
	return params, nil
}

func (s *scanner) parseOneCtorParam() (*ConstructorParam, *LexError) {
	s.skipNoise()
	isPromoted := false

	if isWordStart(s.peek()) {
		saved := s.pos
		word := s.readWord()
		switch {
		case string(word) == "public" || string(word) == "private" || string(word) == "protected":
			isPromoted = true
			s.skipNoise()
			if s.peekWordEq("readonly") {
				s.readWord()
			}
		case asciiEqualFold(word, "readonly"):
			// readonly without visibility (tracked but unused in Rust)
		default:
			s.pos = saved
		}
	}

	typeHint, err := s.tryReadTypeHint()
	if err != nil {
		return nil, err
	}

	s.skipNoise()
	if typeHint != nil && s.peek() == '&' && !s.ampersandIsByRef() {
		return nil, lexUnsupported("intersection_type")
	}

	isVariadic := false
	if s.peek() == '.' && s.at(1) == '.' && s.at(2) == '.' {
		isVariadic = true
		s.advance(3)
	}
	if s.peek() == '&' {
		s.advance(1)
		s.skipNoise()
		if s.peek() == '.' && s.at(1) == '.' && s.at(2) == '.' {
			isVariadic = true
			s.advance(3)
		}
	}

	s.skipNoise()
	if s.peek() != '$' {
		s.skipToParamEnd()
		return nil, nil
	}
	s.advance(1)
	name := string(s.readWord())

	s.skipNoise()
	isOptional := false
	var defaultValue *string
	if s.peek() == '=' {
		isOptional = true
		s.advance(1)
		value := s.readDefaultValue()
		if value != "" {
			defaultValue = StrPtr(value)
		}
	}

	isPrimitive := true
	if typeHint != nil {
		isPrimitive = isPrimitiveType(*typeHint)
	}

	return &ConstructorParam{
		Name:         name,
		TypeHint:     typeHint,
		IsOptional:   isOptional,
		DefaultValue: defaultValue,
		IsPrimitive:  isPrimitive,
		IsVariadic:   isVariadic,
		IsPromoted:   isPromoted,
	}, nil
}

func (s *scanner) parseOneMethodParam() (*MethodParam, *LexError) {
	s.skipNoise()
	if isWordStart(s.peek()) {
		saved := s.pos
		switch string(s.readWord()) {
		case "public", "private", "protected", "readonly":
		default:
			s.pos = saved
		}
	}
	typeHint, err := s.tryReadTypeHint()
	if err != nil {
		return nil, err
	}

	s.skipNoise()
	if typeHint != nil && s.peek() == '&' && !s.ampersandIsByRef() {
		return nil, lexUnsupported("intersection_type")
	}

	isByRef := false
	s.skipNoise()
	if s.peek() == '&' {
		isByRef = true
		s.advance(1)
		s.skipNoise()
	}

	isVariadic := false
	if s.peek() == '.' && s.at(1) == '.' && s.at(2) == '.' {
		isVariadic = true
		s.advance(3)
	}
	if s.peek() == '&' {
		isByRef = true
		s.advance(1)
	}

	s.skipNoise()
	if s.peek() != '$' {
		s.skipToParamEnd()
		return nil, nil
	}
	s.advance(1)
	name := string(s.readWord())

	s.skipNoise()
	hasDefault := false
	var defaultValue *string
	if s.peek() == '=' {
		hasDefault = true
		s.advance(1)
		value := s.readDefaultValue()
		if value != "" {
			defaultValue = StrPtr(value)
		}
	}

	return &MethodParam{
		Name:         name,
		TypeHint:     typeHint,
		HasDefault:   hasDefault,
		DefaultValue: defaultValue,
		IsVariadic:   isVariadic,
		IsByRef:      isByRef,
	}, nil
}

func (s *scanner) tryReadTypeHint() (*string, *LexError) {
	s.skipNoise()
	isNullable := false
	if s.peek() == '?' {
		isNullable = true
		s.advance(1)
		s.skipNoise()
	}

	b := s.peek()
	if b == '$' || b == ')' || b == ',' || b == '.' || b == '&' {
		return nil, nil
	}
	if !isWordStart(b) && b != '\\' {
		return nil, nil
	}
	absolute := s.peek() == '\\'
	if absolute {
		s.advance(1)
	}
	start := s.pos
	for !s.isEOF() && (isWordChar(s.peek()) || s.peek() == '\\') {
		s.advance(1)
	}
	rawType := string(s.src[start:s.pos])
	if rawType == "" {
		return nil, nil
	}

	first := rawType
	if !absolute {
		first = s.resolveType(rawType)
	}
	parts := []string{first}

	for s.peek() == '|' {
		s.advance(1)
		partAbs := s.peek() == '\\'
		if partAbs {
			s.advance(1)
		}
		pstart := s.pos
		for !s.isEOF() && (isWordChar(s.peek()) || s.peek() == '\\') {
			s.advance(1)
		}
		part := string(s.src[pstart:s.pos])
		if part != "" {
			resolved := part
			if !partAbs {
				resolved = s.resolveType(part)
			}
			parts = append(parts, resolved)
		}
	}

	resolved := strings.Join(parts, "|")
	if isNullable {
		resolved = "?" + resolved
	}
	return &resolved, nil
}

func (s *scanner) readReturnType() (string, *LexError) {
	t, err := s.tryReadTypeHint()
	if err != nil {
		return "", err
	}
	if t == nil {
		return "", nil
	}
	return *t, nil
}

func (s *scanner) skipTypeHint() *LexError {
	_, err := s.tryReadTypeHint()
	return err
}

func (s *scanner) readDefaultValue() string {
	start := s.pos
	paren := 0
	bracket := 0
loop:
	for {
		if s.isEOF() {
			break
		}
		c := s.peek()
		switch {
		case c == '\'':
			s.advance(1)
			s.skipSqString()
		case c == '"':
			s.advance(1)
			s.skipDqString()
		case c == '/' && s.at(1) == '/':
			// Line comment ends the meaningful part of the default value.
			// Break here leaving pos at `//`; the outer loop's skip_noise handles it.
			break loop
		case c == '/' && s.at(1) == '*':
			s.advance(2)
			s.skipBlockComment()
		case c == '#' && s.at(1) != '[':
			// Line comment — same treatment as `//`.
			break loop
		case c == '(':
			paren++
			s.advance(1)
		case c == ')' && paren == 0:
			break loop
		case c == ')':
			paren--
			s.advance(1)
		case c == '[':
			bracket++
			s.advance(1)
		case c == ']' && bracket > 0:
			bracket--
			s.advance(1)
		case c == ',' && paren == 0 && bracket == 0:
			break loop
		default:
			s.advance(1)
		}
	}
	raw := s.src[start:s.pos]
	if !utf8.Valid(raw) {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func (s *scanner) skipToParamEnd() {
	depth := 0
	for {
		if s.isEOF() {
			return
		}
		c := s.peek()
		switch {
		case c == '\'':
			s.advance(1)
			s.skipSqString()
		case c == '"':
			s.advance(1)
			s.skipDqString()
		case c == '(' || c == '[':
			depth++
			s.advance(1)
		case c == ')' && depth == 0:
			return
		case c == ')':
			depth--
			s.advance(1)
		case c == ']' && depth > 0:
			depth--
			s.advance(1)
		case c == ',' && depth == 0:
			return
		default:
			s.advance(1)
		}
	}
}

func (s *scanner) skipToMatchingParen() {
	depth := 1
	for {
		s.skipNoise()
		if s.isEOF() || depth == 0 {
			return
		}
		switch s.peek() {
		case '(':
			depth++
			s.advance(1)
		case ')':
			depth--
			s.advance(1)
		default:
			s.advance(1)
		}
	}
}

func (s *scanner) skipMethodBodyBraces() {
	s.skipNoise()
	if s.peek() == ';' {
		s.advance(1)
		return
	}
	if s.peek() != '{' {
		return
	}
	s.advance(1)
	depth := 1
	for {
		if s.isEOF() || depth == 0 {
			return
		}
		c := s.peek()
		switch {
		case c == '\'':
			s.advance(1)
			s.skipSqString()
		case c == '"':
			s.advance(1)
			s.skipDqString()
		case c == '/' && s.at(1) == '/':
			s.advance(2)
			s.skipLineComment()
		case c == '/' && s.at(1) == '*':
			s.advance(2)
			s.skipBlockComment()
		case c == '#' && s.at(1) != '[':
			s.advance(1)
			s.skipLineComment()
		case c == '<' && s.at(1) == '<' && s.at(2) == '<':
			s.advance(3)
			s.skipHeredoc()
		case c == '{':
			depth++
			s.advance(1)
		case c == '}':
			depth--
			s.advance(1)
		default:
			s.advance(1)
		}
	}
}

func (s *scanner) skipPhpAttribute() {
	s.advance(1) // `#`
	if s.peek() == '[' {
		s.advance(1)
		depth := 1
		for {
			if s.isEOF() || depth == 0 {
				return
			}
			switch s.peek() {
			case '[':
				depth++
				s.advance(1)
			case ']':
				depth--
				s.advance(1)
			default:
				s.advance(1)
			}
		}
	}
}

func isASCIIAlpha(b byte) bool { return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') }

func isASCIIAlnum(b byte) bool { return isASCIIAlpha(b) || (b >= '0' && b <= '9') }

func isWordStart(b byte) bool { return isASCIIAlpha(b) || b == '_' }

func isWordChar(b byte) bool { return isASCIIAlnum(b) || b == '_' }

func isIdentChar(b byte) bool { return isASCIIAlnum(b) || b == '_' }

func asciiLowerByte(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

// asciiLower mirrors Rust `to_ascii_lowercase`.
func asciiLower(s string) string {
	b := []byte(s)
	for i := range b {
		b[i] = asciiLowerByte(b[i])
	}
	return string(b)
}

// asciiEqualFold mirrors Rust `eq_ignore_ascii_case`.
func asciiEqualFold(a []byte, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if asciiLowerByte(a[i]) != asciiLowerByte(b[i]) {
			return false
		}
	}
	return true
}

func isPrimitiveType(t string) bool {
	t = strings.TrimLeft(t, "?")
	if strings.Contains(t, "|") {
		for _, p := range strings.Split(t, "|") {
			if !isPrimitiveBase(p) {
				return false
			}
		}
		return true
	}
	return isPrimitiveBase(t)
}

func isPrimitiveBase(t string) bool {
	switch t {
	case "int", "integer", "float", "double", "string", "bool", "boolean", "array",
		"callable", "iterable", "void", "null", "mixed", "never", "true", "false",
		"object", "self", "static", "parent":
		return true
	}
	return false
}

// ampersandIsByRef reports whether the '&' at the current position is a
// by-reference marker (`array & $x`, `T &...$x`) rather than an intersection
// type separator (`A&B $x`). Unlike the Rust lexer this tolerates whitespace
// between '&' and the parameter; Rust relied on tree-sitter for that case.
func (s *scanner) ampersandIsByRef() bool {
	j := 1
	for {
		c := s.at(j)
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			j++
			continue
		}
		return c == '$' || c == '&' || c == '.'
	}
}
