#!/bin/sh
# Local replacement for the GitHub Actions CI workflow (.github/workflows/ci.yml).
# Runs the same checks in the same order and exits nonzero on the first failure.
#
#   sh scripts/check.sh            full check (the pre-push hook runs this)
#
# Works under Git Bash on Windows, Linux and macOS. Requires Go, a C compiler
# for the race detector, and gitleaks at the pinned version below.

set -eu

GITLEAKS_VERSION=8.30.1
GOVULNCHECK_VERSION=v1.9.0

root=$(git rev-parse --show-toplevel)
cd "$root"

fail() {
	printf '\nCHECK FAILED: %s\n' "$*" >&2
	exit 1
}

step() {
	printf '\n==> %s\n' "$*"
}

# Activate the tracked hooks for this clone if nothing else is configured.
if [ -z "$(git config --local --get core.hooksPath 2>/dev/null || true)" ]; then
	git config --local core.hooksPath .githooks
	echo "Activated git hooks: core.hooksPath=.githooks"
fi

command -v go >/dev/null 2>&1 || fail "go is not installed. Install Go 1.27.4 or newer from https://go.dev/dl/"

require_gitleaks() {
	if ! command -v gitleaks >/dev/null 2>&1; then
		fail "gitleaks is not installed. Install version $GITLEAKS_VERSION:
  Windows: winget install --id Gitleaks.Gitleaks --version $GITLEAKS_VERSION
  macOS/Linux/any: download the archive for your platform from
    https://github.com/gitleaks/gitleaks/releases/tag/v$GITLEAKS_VERSION
  and put the gitleaks binary on your PATH."
	fi
	found=$(gitleaks version 2>/dev/null | tr -d 'v\r' | head -n 1)
	if [ "$found" != "$GITLEAKS_VERSION" ]; then
		fail "gitleaks $GITLEAKS_VERSION is required, found '$found'. Install the pinned release from
  https://github.com/gitleaks/gitleaks/releases/tag/v$GITLEAKS_VERSION"
	fi
}

require_c_compiler() {
	cc=$(go env CC)
	cc=${cc:-gcc}
	if [ "$(go env CGO_ENABLED)" != "1" ] || ! command -v "$cc" >/dev/null 2>&1; then
		fail "the race detector needs cgo and a C compiler ('$cc' not found or CGO_ENABLED=0).
  Windows: scoop install gcc   (or install MSYS2 mingw-w64 gcc)
  macOS:   xcode-select --install
  Linux:   install gcc with your package manager"
	fi
}

# Check prerequisites up front so a missing tool fails in seconds, not after the tests.
require_gitleaks
require_c_compiler

started=$(date +%s)

# 1. Same as CI job "test": vulnerability scan.
step "Vulnerability scan (govulncheck $GOVULNCHECK_VERSION)"
go run "golang.org/x/vuln/cmd/govulncheck@$GOVULNCHECK_VERSION" ./... || fail "govulncheck"

# 2. Same as CI job "test": deterministic regression suite
#    (gofmt, whitespace, go mod verify, go mod tidy -diff, vet, tests, coverage floor, build).
step "Deterministic regression suite"
go run ./tools/testsuite full || fail "deterministic regression suite"

# 3. Same as CI job "test" (CI ran it on macOS and Linux): race-enabled tests.
step "Race-enabled tests"
go run ./tools/testsuite race || fail "race-enabled tests"

# 4. Same as CI job "cross-build": CGO-free builds for the five release targets.
step "Cross-build release targets"
out=.verification/check-dist
mkdir -p "$out"
for target in windows/amd64/.exe darwin/amd64/ darwin/arm64/ linux/amd64/ linux/arm64/; do
	goos=${target%%/*}
	rest=${target#*/}
	goarch=${rest%%/*}
	suffix=${rest#*/}
	echo "build $goos/$goarch"
	GOOS=$goos GOARCH=$goarch CGO_ENABLED=0 \
		go build -trimpath -o "$out/file2x-$goos-$goarch$suffix" ./cmd/file2x ||
		fail "cross-build $goos/$goarch"
done

# 5. Same as CI job "gitleaks": secrets scan of the full git history (.gitleaksignore applies).
step "Secrets scan (gitleaks $GITLEAKS_VERSION, full history)"
gitleaks git --no-banner --redact . || fail "gitleaks found secrets (see findings above)"

elapsed=$(($(date +%s) - started))
printf '\nAll checks passed in %ss.\n' "$elapsed"
