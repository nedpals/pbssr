# PBSSR security

## Reporting a vulnerability

PBSSR is a pre-release project without a designated private reporting channel.
Keep vulnerability details, credentials, and personal data out of public issues,
pull requests, and logs.

## Supported versions

A supported-version and backport policy is pending the initial release.

## Running JavaScript

PBSSR runs trusted application code inside your Go process. A fresh Goja VM gives each call its own JavaScript state. Go memory and services remain shared. The [security model](docs/security-model.md) describes current limits and proposed changes that still need review and verification. The [security traceability matrix](docs/security-traceability.md) records tested evidence, release blockers and [open maintainer questions](docs/security-traceability.md#open-maintainer-questions).
