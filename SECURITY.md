# Security policy

## Reporting a vulnerability

PBSSR is a pre-release v0.1.0 candidate. Report vulnerabilities privately through [GitHub private vulnerability reporting](https://github.com/nedpals/pbssr/security/advisories/new) in the `pbssr` repository. Do not include exploit details, credentials, or personal data in a public issue or pull request.

Maintainers will acknowledge reports, triage them, and coordinate disclosure with the reporter according to impact. No response-time or disclosure SLA is promised.

## Supported versions

PBSSR has no published version yet. This security support policy applies to future published releases:

- Security fixes target the latest minor series. Older minor series do not receive backports by default.
- No 1.0 stability or long-term support is promised.
- Coordinated Go/npm versioning, pre-1.0 change and migration expectations, and artifact ABI ownership are recorded in [release maintenance](reports/maintenance/releasing.md).
- Tested toolchains, declared peer ranges and upstream support are recorded in [compatibility and limits](guides/compatibility.md).

Report the affected version or commit and the environment where you observed the issue.

## Runtime security

PBSSR executes trusted application JavaScript inside the Go process. A fresh Goja VM isolates JavaScript state for a render; Go memory, host functions, and services remain shared. HTTP, direct runtime calls and email use fresh VMs by default. Fresh and pooled execution share equivalent request, result, cancellation and capability contracts. Pooled VMs run reset hooks and can retain VM/native resources and closures until disposal. See the [security guide](guides/security.md) and the [security model](reports/verification/security-model.md). Goja is not an isolation boundary for untrusted code.
