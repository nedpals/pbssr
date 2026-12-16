# Security policy

## Reporting a vulnerability

There is no designated private vulnerability reporting channel at this time. Do not include exploit details, credentials, or personal data in a public issue or pull request. Check the repository's GitHub Security tab for a private reporting option before submitting sensitive details. If none is available, do not publish the details publicly; contact the project owner through an established private channel.

## Supported versions

PBSSR is pre-release and has no published version support or backport policy. Report the affected version or commit and the environment where you observed the issue.

## Runtime security

PBSSR executes trusted application JavaScript inside the Go process. A fresh Goja VM isolates JavaScript state for a render; Go memory, host functions, and services remain shared. This is not an isolation boundary for untrusted code. Read the [security guide](guides/security.md) for the runtime boundary and configuration guidance.
