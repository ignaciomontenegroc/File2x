## Summary

Describe the user-visible problem and the focused change that addresses it.

## Related issue

Link the issue, or explain why no issue is needed.

## Verification

List the exact checks run and their results. If a check was not run, say why.

## Checklist

- [ ] The change stays within File2X's local file-conversion scope and contains no unrelated cleanup.
- [ ] I added or updated focused tests for behavior changes.
- [ ] I synchronized affected command, format, dependency, security, and notice documentation.
- [ ] I did not advertise a conversion route based only on upstream documentation; runtime detection, planning, and output validation support it.
- [ ] I preserved direct process execution, bounded inputs and outputs, source files, transactional publication, and existing JSON envelopes unless the change explicitly updates their contract.
- [ ] I reviewed third-party licensing, provenance, and maintenance ownership for any dependency or managed artifact change.
- [ ] I did not include credentials, private files, generated verification artifacts, or sensitive vulnerability details.
- [ ] I ran the relevant deterministic checks and listed any live, race, vulnerability, or platform checks that remain for maintainers.
- [ ] I have read and agree to follow the [Code of Conduct](https://github.com/ignaciomontenegroc/File2x/blob/main/CODE_OF_CONDUCT.md) and [Contributing guide](https://github.com/ignaciomontenegroc/File2x/blob/main/CONTRIBUTING.md).
