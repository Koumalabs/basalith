# Report a security vulnerability

Basalith installs a database server reachable from the Internet: a
vulnerability matters. Please report it privately, without opening a public
issue.

## How to report

- **By email**: `security@basalith.dev`.
- **Or through GitHub private reporting**: *Security* tab, then *Report a
  vulnerability*, on the repository.

Give the version (`basalith version`), the system (Ubuntu or Debian and its
version), what you observed and, if possible, the steps to reproduce it. Do
not send any password, key or database content.

## What you can expect

- an acknowledgment within 7 days;
- a first assessment (vulnerability confirmed or not, severity) within 14 days;
- a fix published in a signed release, then an announcement in
  `CHANGELOG.md` that credits the person who reported the vulnerability, if
  they wish.

Basalith is a project run by a single person: these delays are goals, not a
contract.

## Supported versions

Only the latest published version receives fixes.

## What is in scope

- exposure of what should not be exposed (Postgres, the console, a secret);
- bypassing the pooler, the firewall or the protection against password
  guessing;
- privilege escalation from the console or from a project role;
- verification of the signatures of `basalith upgrade` and of the install
  script.

Vulnerabilities in software that Basalith installs (Postgres, PgBouncer,
Docker) should be reported to their projects; let us know if Basalith exposes
them in a way that its default settings should have prevented.
