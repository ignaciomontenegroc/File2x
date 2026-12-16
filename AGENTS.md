# Project Instructions

## Git commits

- Do not create, amend, or otherwise modify Git commits by default.
- Only commit when the user explicitly asks for a commit.
- A task may include an explicit instruction to commit after important changes. Follow that instruction only for the scope of that task.
- Do not treat completing a change, reaching a milestone, or considering a change important as implicit authorization to commit.
- When no commit was explicitly authorized, leave the changes uncommitted and report that state to the user.

## CI

GitHub Actions runs CI on every pull request and every push to `main`. The release workflow requires CI to pass before building archives.

- Run focused tests locally as needed. The full CI suite runs on GitHub.
- Use signed commits with the usual `[TAG] Title` format on a branch. Changes to `main` require a pull request and passing CI. Only push or open a pull request when authorized.
- If a check fails, fix the cause without weakening the check.
