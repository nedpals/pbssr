# PBSSR security

## Reporting a vulnerability

Maintainers still need to verify a private reporting channel. Keep sensitive details, credentials and personal data out of public issues, pull requests and logs.

The triage and coordinated disclosure policy awaits maintainer approval. There is no confirmed timeline for a response or disclosure.

## Supported versions

Maintainers haven't confirmed which versions will receive security fixes or backports. The draft contract version and the planned release don't establish support.

## Running JavaScript

PBSSR runs trusted application code inside your Go process. A fresh Goja VM gives each call its own JavaScript state. Go memory and services remain shared. The [security model](docs/security-model.md) describes current limits and proposed changes that still need review and verification.
