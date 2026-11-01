package dixml

import "fmt"

// ErrorKind distinguishes the variants of Error.
type ErrorKind int

const (
	// ErrXml is an XML parse error.
	ErrXml ErrorKind = iota
	// ErrIo is an IO error.
	ErrIo
	// ErrInvalid is an invalid di.xml error.
	ErrInvalid
)

// Error is the error type returned by the di.xml reader.
type Error struct {
	Kind ErrorKind
	// Err is the underlying error for ErrXml / ErrIo.
	Err error
	// Msg is the message for ErrInvalid.
	Msg string
}

func (e *Error) Error() string {
	switch e.Kind {
	case ErrXml:
		return fmt.Sprintf("XML parse error: %v", e.Err)
	case ErrIo:
		return fmt.Sprintf("IO error: %v", e.Err)
	default:
		return fmt.Sprintf("invalid di.xml: %s", e.Msg)
	}
}

func (e *Error) Unwrap() error { return e.Err }
