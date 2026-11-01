// Package phpextract extracts class information from PHP source files.
package phpextract

import "fmt"

type ClassInfo struct {
	Path      string
	Namespace string
	Name      string
	// Fully qualified class name, e.g. `Magento\Framework\App\Action`
	Fqcn          string
	Kind          ClassKind
	Extends       *string
	Implements    []string
	Constructor   *Constructor
	IsAbstract    bool
	IsFinal       bool
	PublicMethods []MethodSignature
}

type ClassKind int

const (
	KindClass ClassKind = iota
	KindAbstractClass
	KindInterface
	KindTrait
	KindEnum
)

func (k ClassKind) String() string {
	switch k {
	case KindClass:
		return "Class"
	case KindAbstractClass:
		return "AbstractClass"
	case KindInterface:
		return "Interface"
	case KindTrait:
		return "Trait"
	case KindEnum:
		return "Enum"
	}
	return "Unknown"
}

type Constructor struct {
	Params []ConstructorParam
}

type ConstructorParam struct {
	Name         string
	TypeHint     *string
	IsOptional   bool
	DefaultValue *string
	IsPrimitive  bool
	IsVariadic   bool
	// Constructor promotion: visibility keyword present
	IsPromoted bool
}

// MethodSignature is a public non-final method signature needed for interceptor codegen.
type MethodSignature struct {
	Name             string
	Params           []MethodParam
	ReturnType       *string
	IsStatic         bool
	ReturnsReference bool
}

type MethodParam struct {
	Name         string
	TypeHint     *string
	HasDefault   bool
	DefaultValue *string
	IsVariadic   bool
	IsByRef      bool
}

type ExtractStatus int

const (
	// ExtractOK means Info holds the extracted class.
	ExtractOK ExtractStatus = iota
	// ExtractNoClass means the file contains no class declaration.
	ExtractNoClass
	// ExtractLexError means the Tier 1 lexer failed.
	ExtractLexError
	// ExtractParseFailure means a parser tier failed.
	ExtractParseFailure
	// ExtractPhpFallbackFailed means the PHP shell fallback also failed.
	ExtractPhpFallbackFailed
)

type ExtractResult struct {
	Status ExtractStatus
	Info   *ClassInfo
	// Err holds the failure reason for LexError/ParseFailure/PhpFallbackFailed.
	Err string
}

type LexErrorKind int

const (
	LexUnsupported LexErrorKind = iota
	LexUnexpectedEOF
	LexIO
)

type LexError struct {
	Kind   LexErrorKind
	Reason string
	IOErr  error
}

func (e *LexError) Error() string {
	switch e.Kind {
	case LexUnsupported:
		return "unsupported syntax: " + e.Reason
	case LexUnexpectedEOF:
		return "unexpected EOF"
	case LexIO:
		return fmt.Sprintf("io error: %v", e.IOErr)
	}
	return "lex error"
}

// StrPtr returns a pointer to s.
func StrPtr(s string) *string { return &s }

// StrOr dereferences p or returns def when nil.
func StrOr(p *string, def string) string {
	if p == nil {
		return def
	}
	return *p
}
