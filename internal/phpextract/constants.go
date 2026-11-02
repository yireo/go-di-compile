package phpextract

// Minimal PHP class-constant extractor.
//
// Scans a PHP source file for string-literal class constants:
//
//	const CONST_NAME = 'value';
//	const CONST_NAME = "value";
//
// Used to resolve `xsi:type="init_parameter"` references in di.xml that
// contain PHP constant expressions like `ClassName::CONST_NAME`.

import (
	"unicode/utf8"

	"github.com/yireo/go-di-compile/internal/fsutil"
)

// ExtractStringConstants extracts all string-literal class constants from a
// PHP source file. Returns a map of `CONST_NAME → resolved_string_value`.
func ExtractStringConstants(path string) map[string]string {
	bytes, err := fsutil.ReadFile(path)
	if err != nil {
		return map[string]string{}
	}
	result := map[string]string{}
	s := newConstScanner(bytes)
	s.scan(result)
	return result
}

type constScanner struct {
	src []byte
	pos int
}

func newConstScanner(src []byte) *constScanner {
	return &constScanner{src: src}
}

func (s *constScanner) peek() byte { return s.at(0) }

func (s *constScanner) at(offset int) byte {
	i := s.pos + offset
	if i < len(s.src) {
		return s.src[i]
	}
	return 0
}

func (s *constScanner) advance(n int) {
	s.pos += n
	if s.pos > len(s.src) {
		s.pos = len(s.src)
	}
}

func (s *constScanner) isEOF() bool { return s.pos >= len(s.src) }

func (s *constScanner) skipWs() {
	for !s.isEOF() {
		switch s.peek() {
		case ' ', '\t', '\n', '\r':
			s.advance(1)
		default:
			return
		}
	}
}

func (s *constScanner) skipLineComment() {
	for !s.isEOF() && s.peek() != '\n' {
		s.advance(1)
	}
}

func (s *constScanner) skipBlockComment() {
	for !s.isEOF() {
		if s.peek() == '*' && s.at(1) == '/' {
			s.advance(2)
			return
		}
		s.advance(1)
	}
}

func (s *constScanner) skipSqString() {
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

func (s *constScanner) skipDqString() {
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

func (s *constScanner) readIdent() []byte {
	start := s.pos
	for !s.isEOF() {
		b := s.peek()
		if isASCIIAlnum(b) || b == '_' {
			s.advance(1)
		} else {
			break
		}
	}
	return s.src[start:s.pos]
}

// readSqString reads a single-quoted PHP string value (without the surrounding
// quotes). pos is already past the opening quote.
func (s *constScanner) readSqString() (string, bool) {
	var out []byte
	for {
		if s.isEOF() {
			return "", false
		}
		switch b := s.peek(); b {
		case '\\':
			s.advance(1)
			switch other := s.peek(); other {
			case '\'':
				out = append(out, '\'')
				s.advance(1)
			case '\\':
				out = append(out, '\\')
				s.advance(1)
			default:
				out = append(out, '\\', other)
				s.advance(1)
			}
		case '\'':
			s.advance(1)
			if !utf8.Valid(out) {
				return "", false
			}
			return string(out), true
		default:
			out = append(out, b)
			s.advance(1)
		}
	}
}

// readDqString reads a double-quoted PHP string value (without the surrounding
// quotes). Only handles simple strings without interpolation.
func (s *constScanner) readDqString() (string, bool) {
	var out []byte
	for {
		if s.isEOF() {
			return "", false
		}
		switch b := s.peek(); b {
		case '\\':
			s.advance(1)
			switch other := s.peek(); other {
			case '"':
				out = append(out, '"')
				s.advance(1)
			case '\\':
				out = append(out, '\\')
				s.advance(1)
			case 'n':
				out = append(out, '\n')
				s.advance(1)
			case 't':
				out = append(out, '\t')
				s.advance(1)
			case 'r':
				out = append(out, '\r')
				s.advance(1)
			default:
				out = append(out, '\\', other)
				s.advance(1)
			}
		case '$', '{':
			// Interpolated string constants are unsupported; fast-forward
			// to the closing quote so scanning can continue.
		ff:
			for !s.isEOF() {
				switch s.peek() {
				case '\\':
					s.advance(2)
				case '"':
					s.advance(1)
					break ff
				default:
					s.advance(1)
				}
			}
			return "", false
		case '"':
			s.advance(1)
			if !utf8.Valid(out) {
				return "", false
			}
			return string(out), true
		default:
			out = append(out, b)
			s.advance(1)
		}
	}
}

func (s *constScanner) scan(result map[string]string) {
	for !s.isEOF() {
		b := s.peek()
		switch {
		case b == '\'':
			s.advance(1)
			s.skipSqString()
		case b == '"':
			s.advance(1)
			s.skipDqString()
		case b == '/':
			if s.at(1) == '/' {
				s.advance(2)
				s.skipLineComment()
			} else if s.at(1) == '*' {
				s.advance(2)
				s.skipBlockComment()
			} else {
				s.advance(1)
			}
		case b == '#':
			s.advance(1)
			s.skipLineComment()
		case isASCIIAlpha(b) || b == '_':
			start := s.pos
			ident := s.readIdent()
			if string(ident) == "const" {
				s.tryReadConst(start, result)
			}
		default:
			s.advance(1)
		}
	}
}

func (s *constScanner) tryReadConst(_ int, result map[string]string) {
	// Skip whitespace after `const`
	s.skipWs()
	// Read constant name
	if !isASCIIAlpha(s.peek()) && s.peek() != '_' {
		return
	}
	nameBytes := s.readIdent()
	constName := string(nameBytes)
	s.skipWs()
	if s.peek() != '=' {
		return
	}
	s.advance(1) // consume '='
	s.skipWs()
	var value string
	ok := false
	switch s.peek() {
	case '\'':
		s.advance(1)
		value, ok = s.readSqString()
	case '"':
		s.advance(1)
		value, ok = s.readDqString()
	}
	if ok {
		result[constName] = value
	}
}
