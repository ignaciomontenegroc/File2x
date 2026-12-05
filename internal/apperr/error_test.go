package apperr

import (
	"errors"
	"strings"
	"testing"
)

func TestWrappedErrorIncludesActionableCause(t *testing.T) {
	err := Wrap(KindInvalidInput, "invalid command invocation", errors.New("unknown command example"))
	if !strings.Contains(err.Error(), "unknown command example") {
		t.Fatalf("wrapped cause was hidden: %v", err)
	}
}

func TestExitCodesRemainStable(t *testing.T) {
	cases := map[Kind]int{
		KindInvalidInput: 2, KindMissingCapability: 3, KindUnsupported: 4,
		KindEngine: 5, KindTimeout: 6, KindOutputValidation: 7,
		KindDependency: 8, KindOutputConflict: 9, KindInternal: 1,
		KindUnsupportedEPUB: 10, KindUnsafeEPUB: 11, KindEPUBDRM: 12,
		KindCalibreMissing: 13, KindCalibreOld: 14, KindCalibreUntrusted: 15,
		KindLimitExceeded: 16, KindConverterFailure: 17, KindInvalidPDF: 18,
		KindContainment: 19,
	}
	for kind, expected := range cases {
		if actual := ExitCode(New(kind, "test")); actual != expected {
			t.Errorf("%s exit code: got %d want %d", kind, actual, expected)
		}
	}
}
