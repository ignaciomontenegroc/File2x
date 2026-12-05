# Support

File2X is maintained as an open-source project without a guaranteed response time. Please choose the path that matches the request so maintainers receive enough evidence to help.

## Before asking

Check the [README](README.md), [supported formats](docs/SUPPORTED_FORMATS.md), and [managed dependency guide](docs/DEPENDENCIES.md). These commands provide the most useful local evidence:

```text
file2x version
file2x formats --json
file2x doctor --json
file2x deps status --json
```

Redact usernames, private paths, document names, tokens, and other sensitive data before posting output. Do not upload a private or untrusted input file to demonstrate a problem.

## Usage questions

Use the [question form](https://github.com/ignaciomontenegroc/File2x/issues/new?template=question.yml) when the documentation does not explain how to complete a supported local conversion. Include the intended input and output formats, operating system and architecture, File2X version, exact command with sensitive paths replaced, and relevant diagnostic output.

## Bugs and feature proposals

Use the [bug form](https://github.com/ignaciomontenegroc/File2x/issues/new?template=bug_report.yml) for reproducible incorrect behavior. Search existing issues first and include the smallest safe reproduction you can provide.

Use the [feature form](https://github.com/ignaciomontenegroc/File2x/issues/new?template=feature_request.yml) to describe a user problem or propose a new route, engine, platform, or workflow. A format mentioned by an upstream engine is not automatically a File2X-supported route; new routes need runtime detection, a direct conversion plan, output validation, tests, security review, and documentation.

## Security vulnerabilities

Report suspected vulnerabilities only through GitHub's [private vulnerability report](https://github.com/ignaciomontenegroc/File2x/security/advisories/new). Do not open a public issue, discussion, or pull request containing vulnerability details or sensitive samples. If the private form is unavailable, do not disclose the details publicly; wait for the repository owner to enable GitHub private vulnerability reporting or provide another private contact method.

For the project's security boundaries and release verification instructions, see [Security](docs/SECURITY.md).
