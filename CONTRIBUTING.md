# Contributing to Basalith

Thank you for your interest. Basalith is a project run by a single person:
a discussion before the code avoids wasted work.

## Before you start

1. **Open an issue first** (bug or idea) for any change that goes beyond an
   obvious fix. Basalith deliberately does few things: the database and the
   cache, done very well. A feature outside this scope will be refused, even
   if it is well written.
2. **Read the code of conduct**: [`CODE_OF_CONDUCT.md`](CODE_OF_CONDUCT.md).
3. **Do not report a security vulnerability in an issue**:
   see [`SECURITY.md`](SECURITY.md).

## The CLA

The code is published under AGPL-3.0 ([`LICENSE`](LICENSE)). To keep the
option of a hosted offering, each external contributor also accepts the
contributor agreement [`CLA.md`](CLA.md). You sign it once, with a comment on
your first *pull request*: a bot gives you the exact sentence. Without a
signature, the *pull request* cannot be merged.

## Set up the environment

You need Go (the version in `go.mod`), Node 24 for the interface, and Docker
for the integration tests (they start real Postgres and PgBouncer instances).

```sh
make build-go      # the binary, without building the interface
make build         # the interface (Node), then the binary
make test          # go test -race ./...
make test-short    # without the integration tests
make lint          # go vet ./...
make dev-stack     # Postgres and PgBouncer to try the console by hand
```

The interface is in `web/` (`npm ci`, `npm run lint`, `npm test`).

## Write a change

- **English** for displayed messages, comments, documentation and code
  identifiers.
- **No secrets** in logs, outputs or URLs. Errors that may contain a secret
  go through `system.Redact`.
- **A test with every behavior change.** A bug fix starts with a failing
  test.
- **An installer error message says three things**: what happened, what to
  do, where the log is. If you add or change a message, update
  the [troubleshooting pages](https://basalith.dev/docs/troubleshooting/) (`site/src/content/docs/docs/troubleshooting/`).
- A command or option added or changed: regenerate the [CLI reference](https://basalith.dev/docs/reference/cli/)
  with `UPDATE_CLI_DOC=1 go test ./internal/clidoc/` (the test fails otherwise).
- Docker images **pinned**, never `latest`.
- Changes to the installation (firewall, systemd, Docker, certificate) are not
  verified with tests alone: follow the checklist in
  [`docs/verify-installer.md`](docs/verify-installer.md) on a disposable
  virtual machine.

## The pull request

- one change, one *pull request*;
- describe the *why* (the *pull request* template guides you);
- add a line to `CHANGELOG.md`, in the "Unreleased" section;
- continuous integration (`go vet`, `go test -race`, lint and tests of the
  interface) must be green.
