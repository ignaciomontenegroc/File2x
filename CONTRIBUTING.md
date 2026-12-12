# Contributing

Use Go 1.27.5 or newer. Implement conversions in this repository using only first-party code and the Go standard library. Each route needs a probe, a direct conversion plan, output validation, tests, security review, and documentation. Test successful conversions with an empty executable search path and cover unsupported variants.

Before submitting a change:

```text
go run ./tools/testsuite full
go run ./tools/testsuite race
go run ./tools/testsuite release
go run ./tools/testsuite live -require-live
```

`go run ./tools/testsuite all` runs all four suite layers in one command. The runner is code-only and has no Codex or AI dependency. It writes an ignored JSON report and coverage profile under `.verification`. The full layer enforces formatting, whitespace, module integrity, vet, deterministic tests, a statement-coverage floor, and a production build. The release layer runs the pinned vulnerability scanner, validates the release and license contracts, and cross-builds the five supported release targets. The live layer is explicitly enabled and never installs missing software.

The race-enabled command requires a working C compiler.

GitHub Actions runs the CI workflow on every pull request and every push to `main`, testing natively on Windows, macOS, and Linux. Run the same checks locally before pushing: `sh scripts/check.sh` runs the checks in `.github/workflows/ci.yml`, in the same order: the pinned vulnerability scan, the full suite, the race suite, CGO-free cross-builds for Windows amd64, macOS amd64/arm64, and Linux amd64/arm64, and a gitleaks 8.30.1 scan of the full history. It needs gitleaks 8.30.1 and a C compiler. Activate the tracked hooks once per clone with `git config core.hooksPath .githooks` (the check script also does this): `pre-commit` runs fast checks on staged changes and `pre-push` runs the full check. Never bypass them with `--no-verify`. The local check covers only the platform you run it on, so the hosted CI run remains the cross-platform record. The workflow also runs by hand (`workflow_dispatch`) and as the gate inside every release.

Keep built-in conversion tests in the deterministic suite. External reference tests must remain behind `FILE2X_LIVE_TEST=1`, skip with a specific capability reason when optional, and fail on missing programs when `FILE2X_LIVE_REQUIRED=1`. Do not weaken a failing assertion into a skip. Before describing a route as live-tested, exercise it through the public CLI and record the exact environment in `docs/IMPLEMENTATION_LOG.md`.

Documentation changes should keep the command surface in `README.md`, the runtime route policy in `docs/SUPPORTED_FORMATS.md`, architecture and trust boundaries in their focused documents, dependency schema and workflow in `docs/DEPENDENCIES.md`, and third-party licensing in `THIRD_PARTY_NOTICES.md` synchronized with code and manifests.

Do not add raw engine-argument passthrough, shell execution, telemetry, network conversion, or implicit system-package mutation. Package-manager changes must remain behind an explicit `deps install` command. A new production dependency should have a clear security and maintenance justification.

## Maintainer releases

Create release tags only from a fully synchronized, CI-green `main` branch. Tags use three-part semantic versions such as `v1.0.0`. Pushing a version tag runs the release workflow's semantic-tag check and the reusable CI workflow before any release archive is built. Publishing depends on that complete graph succeeding. The workflow derives the compact public version, cross-builds the supported targets, validates the exact public version outputs, keeps only the semantic tag and private dirty-build flag needed for self-update safety, packages the MIT license, README, third-party notice, and complete dependency license texts, generates SHA-256 checksums, signs the checksum manifest with Sigstore, and creates the corresponding GitHub release.

The release workflow and `internal/update` form one compatibility contract. Keep the five supported OS and architecture targets, archive names, package root, executable, `LICENSE`, `README.md`, `THIRD_PARTY_NOTICES.md`, `LICENSES/Apache-2.0.txt`, `LICENSES/BSD-3-Clause.txt`, `LICENSES/Go.txt`, and `SHA256SUMS` synchronized with `internal/update/release_contract_test.go`. All third-party actions must use immutable full commit SHAs with a version comment. Resolve updates from the action publisher's upstream Git tag before changing a pin. Run the full deterministic suite on Windows as well as Unix when changing release YAML or updater parsing because checkout line endings are platform-dependent.
