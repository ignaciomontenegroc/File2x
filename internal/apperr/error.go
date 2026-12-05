package apperr

import (
	"errors"
	"fmt"
)

type Kind string

const (
	KindInternal          Kind = "internal"
	KindInvalidInput      Kind = "invalid_input"
	KindMissingCapability Kind = "missing_capability"
	KindUnsupported       Kind = "unsupported_conversion"
	KindEngine            Kind = "engine_failure"
	KindTimeout           Kind = "timeout"
	KindOutputValidation  Kind = "output_validation_failure"
	KindDependency        Kind = "dependency_failure"
	KindOutputConflict    Kind = "output_conflict"
	KindUnsupportedEPUB   Kind = "unsupported_epub"
	KindUnsafeEPUB        Kind = "unsafe_epub"
	KindEPUBDRM           Kind = "epub_drm"
	KindCalibreMissing    Kind = "calibre_missing"
	KindCalibreOld        Kind = "calibre_old"
	KindCalibreUntrusted  Kind = "calibre_untrusted"
	KindLimitExceeded     Kind = "limit_exceeded"
	KindConverterFailure  Kind = "converter_failure"
	KindInvalidPDF        Kind = "invalid_pdf"
	KindContainment       Kind = "containment_unavailable"
)

type Error struct {
	Kind    Kind   `json:"kind"`
	Message string `json:"message"`
	Engine  string `json:"engine,omitempty"`
	Cause   error  `json:"-"`
}

func (e *Error) Error() string {
	detail := e.Message
	if e.Cause != nil {
		detail += ": " + e.Cause.Error()
	}
	if e.Engine != "" {
		return fmt.Sprintf("%s: %s: %s", e.Kind, e.Engine, detail)
	}
	return fmt.Sprintf("%s: %s", e.Kind, detail)
}

func (e *Error) Unwrap() error { return e.Cause }

func New(kind Kind, message string) error {
	return &Error{Kind: kind, Message: message}
}

func Wrap(kind Kind, message string, cause error) error {
	return &Error{Kind: kind, Message: message, Cause: cause}
}

func Engine(engine, message string, cause error) error {
	return &Error{Kind: KindEngine, Engine: engine, Message: message, Cause: cause}
}

func KindOf(err error) Kind {
	var target *Error
	if errors.As(err, &target) {
		return target.Kind
	}
	return KindInternal
}

func ExitCode(err error) int {
	switch KindOf(err) {
	case KindInvalidInput:
		return 2
	case KindMissingCapability:
		return 3
	case KindUnsupported:
		return 4
	case KindEngine:
		return 5
	case KindTimeout:
		return 6
	case KindOutputValidation:
		return 7
	case KindDependency:
		return 8
	case KindOutputConflict:
		return 9
	case KindUnsupportedEPUB:
		return 10
	case KindUnsafeEPUB:
		return 11
	case KindEPUBDRM:
		return 12
	case KindCalibreMissing:
		return 13
	case KindCalibreOld:
		return 14
	case KindCalibreUntrusted:
		return 15
	case KindLimitExceeded:
		return 16
	case KindConverterFailure:
		return 17
	case KindInvalidPDF:
		return 18
	case KindContainment:
		return 19
	default:
		return 1
	}
}
