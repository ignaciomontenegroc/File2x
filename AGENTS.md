# Project Instructions

## Git commits

- Do not create, amend, or otherwise modify Git commits by default.
- Only commit when the user explicitly asks for a commit.
- A task may include an explicit instruction to commit after important changes. Follow that instruction only for the scope of that task.
- Do not treat completing a change, reaching a milestone, or considering a change important as implicit authorization to commit.
- When no commit was explicitly authorized, leave the changes uncommitted and report that state to the user.

## Local checks and CI

GitHub Actions runs CI on every pull request and every push to `main`. The same checks also run locally, and the local check is the gate before every push.

- Fresh clone setup (once): `git config core.hooksPath .githooks` (running `sh scripts/check.sh` also sets it).
- Run `sh scripts/check.sh` before committing. It runs the same checks as `.github/workflows/ci.yml`, in the same order: govulncheck, the deterministic suite, race tests, the five cross-builds, and a gitleaks history scan. It needs gitleaks 8.30.1 and a C compiler.
- The `pre-commit` hook runs fast checks (whitespace, gofmt, go vet on touched packages, gitleaks on staged changes). The `pre-push` hook runs `scripts/check.sh` and requires a clean working tree.
- When a commit is authorized (see above), commit directly to `main` with the usual `[TAG] Title` format and push. GitHub CI then runs on `main` as a record. Do not open pull requests unless the user asks for one.
- Never bypass the hooks with `--no-verify`. If a check fails, fix the cause; do not weaken the check.
