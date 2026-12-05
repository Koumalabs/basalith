# Install without a domain, add it later from the console (implementation plan)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `basalith install` works without a domain (self-signed certificate on the public IP, `sslmode=require`, per-tool URLs that connect on the first try), the console warns until a domain is added, and a console page (plus `basalith domain set`) adds the domain and its Let's Encrypt certificate without cutting off applications.

**Architecture:** The address stays in `BASALITH_PUBLIC_HOST`; "IP mode" means that value is an IP and the certificate module is on. The certificate step generates a self-signed certificate (marker `selfsigned`) in IP mode, Let's Encrypt otherwise. Doctor swaps its DNS check for an "Address" check and pins the served certificate by fingerprint. The console adds per-tool URL parameters measured by a real client test. Adding a domain is one install-package function, called by a CLI command and by a root request service fed by the console, on the model of the pool requests.

**Tech Stack:** Go (cobra, testify, lego v5, testcontainers), React 19 + Vitest, Node (pg, postgres.js, Prisma 6 and 7, drizzle-kit) for the client test.

**Spec:** `docs/superpowers/specs/2026-12-04-sans-domaine-design.md` (in French).

## Global Constraints

- IP mode = `BASALITH_PUBLIC_HOST` parses as an IP (`net.ParseIP`) **and** the certificate module is on. With the module off and an IP, the provided certificate must cover the IP and nothing else changes (no self-signed certificate, `verify-full`, no warning).
- An IP must be public under `hostcheck.PublicIPs` rules; IPv6 stored canonical (`net.IP.String()`), without brackets.
- Self-signed certificate: ECDSA P-256, single SAN = the IP, validity 10 years (`10 * 365 * 24h`), written where Let's Encrypt certificates go (`poolersetup.CertFile`, `poolersetup.KeyFile`), marker `SourceSelfSigned = "selfsigned"` in `CertSourcePath`. Fingerprint = SHA-256 of the leaf DER, uppercase hex pairs joined by `:`.
- `BASALITH_SSLMODE` = `require` in IP mode, `verify-full` otherwise.
- No new key in `basalith.conf`.
- The domain page and `basalith domain set` only **add** a domain to an IP-mode server; they refuse otherwise.
- The IP-mode warning never fails doctor, never turns status red, never sends an alert.
- Existing domain installs: no behavior change. Every task that touches a shared path keeps its existing tests green unchanged.
- English for code, messages, docs; American English, direct, sentence case; no em dash in prose, no emoji or Unicode pictogram; no colored side border in the console. Doc examples use `vps-prod.exemple.fr`, `203.0.113.0/24`, `2001:db8::/32`; never a real server name, IP or SSH alias.
- An installer error message says what happened, what to do, where the log is; each new message goes into `docs/troubleshooting.md`.
- Commits in English ending with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`; `git add` file by file; never commit `docs/design/maquettes/config-compte-v1.html` or `.DS_Store`.
- Checks after each task: `go build ./... && go vet ./... && test -z "$(gofmt -l .)"`, `go test -short ./...`; when `web/` is touched, from `web/`: `npm run lint && npx vitest run && npx tsc -b && npm run build`.

## Review Focus

- **Upgrade on an IP-mode server:** `upgrade apply` waits for doctor's blocking checks; with the DNS and TLS checks adapted, an upgrade goes through without `--allow-unhealthy`. Test in Task 4 (`Health` on an IP-mode fake: no blocking failure).
- **IP typed by hand behind NAT:** the typed IP is on no interface; the install passes, doctor passes, and the console's DNS check compares the A record with the stored IP, not with the interfaces. Tests in Tasks 2, 4 and 8.
- **Adding a domain fails halfway** (DNS good, Let's Encrypt refuses): `basalith.conf`, the certificate, the marker and `BASALITH_SSLMODE` are exactly as before; the console shows the cause and the action. Test in Task 7.
- **The pool page after a domain is added:** `pool set` and `module` commands still accept the settings (digest and `StateInputs` updated). Test in Task 7.
- **A libpq URL pasted into a Node app:** node-postgres fails with a certificate error (never a silent plain connection); the "Other" tab says which parameter to add; troubleshooting explains the error text. Tests in Task 5 (copy) and Task 10 (doc grep).

---

### Task 0: measure what each client needs against a self-signed server

Decides the per-tool parameters of Task 5. Test harness, kept in the repo.

**Files:**
- Create: `deploy/e2e/clients/package.json`, `deploy/e2e/clients/run.sh`, one script per client under `deploy/e2e/clients/`, `deploy/e2e/clients/RESULTS.md`

- [ ] **Step 1: Stand up a self-signed pooler.** Use `make dev-stack` (Postgres + PgBouncer from `deploy/dev/compose.yaml`) with PgBouncer serving a certificate made by `openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -days 3650 -subj /CN=basalith -addext subjectAltName=IP:127.0.0.1` (`client_tls_sslmode = require`). A database `app` and its `app_migrate` alias, as Basalith creates them (session mode for `_migrate`).
- [ ] **Step 2: One script per client**, each taking `DATABASE_URL` and `DIRECT_URL` and doing a real query (and a migration where the tool has one): `psql` and `pg_dump` (libpq); `pg` 8 (latest); `postgres` (postgres.js); Prisma 7 (`prisma migrate deploy` through `prisma.config.ts` with `DIRECT_URL`, then a query through `@prisma/adapter-pg` with `DATABASE_URL`); Prisma 6 (`migrate deploy` with `directUrl`, then a query); Drizzle with `pg` (`drizzle-kit migrate` with `DIRECT_URL`, then a query).
- [ ] **Step 3: Run the matrix** with these query strings on each URL: `sslmode=require`; `sslmode=require&uselibpqcompat=true`; `sslmode=no-verify`; `sslmode=require&sslaccept=accept_invalid_certs`. Also check that none connects with plain `sslmode=verify-full` (sanity: the certificate is not trusted).
- [ ] **Step 4: Record** in `RESULTS.md`, dated, with client versions: for each (tool, `DATABASE_URL` or `DIRECT_URL`) the shortest query string that connects, and the exact error text node-postgres prints with plain `sslmode=require` (Task 10 quotes it).
- [ ] **Step 5: Commit** `test(e2e): measure what each Postgres client needs against a self-signed pooler`.

### Task 1: the installer accepts no domain and an IP

**Files:**
- Modify: `internal/install/install.go` (`Inputs`, `normalize` ~719, `Validate` ~735, where `firstPublic` is used ~1401), `internal/hostcheck/dns.go` (export `isPublicIP` as `IsPublicIP`), `internal/cli/install.go` (flags ~86, ~157, missing-value error ~262), `internal/tui/prepare.go` (domain field ~33/121/416/425/937; new IP field), `internal/tui/model.go` (~441, ~461), tests (`install_test.go`, `cli/install_test.go`, `tui/model_test.go`, `engine/credentials_test.go`)

**Interfaces:**
- Produces: `install.IsIPHost(host string) bool`; `Inputs.IP string` (from `--ip` or the TUI field); after `normalize`, `Inputs.Domain` holds the resolved host (the domain if given, else the IP, else empty until `prepare` fills it with `firstPublic`); `install.IPMode(s config.Settings) bool` (host is an IP and the certificate module is on).

- [ ] **Step 1: Failing tests.**
  - `TestValidate_DomainOrIP`: domain `db.example.com` ok; no domain + IP `203.0.113.5` ok; IP `2001:db8::10` ok; `[2001:db8::10]` normalized; ` 203.0.113.5 ` trimmed; IP `10.0.0.4`, `100.64.1.1`, `127.0.0.1`, `fe80::1` → error containing "is not a public IP address"; IP `203.0.113.5:6432` → error containing "invalid IP address".
  - `TestInstallFlags_IP`: `--ip` fills `Inputs.IP`; `--domain` and `--ip` together → exit 1 "Give --domain or --ip, not both"; `--yes` without either and no public IP detected → exit 1 "No public IP address found on this server: give it with --ip <address>, or give a domain with --domain".
  - `TestIPMode`: IP + certificate module → true; IP + module off → false; domain → false.
  - `TestCredentials_IPv6Host`: `PublicHost = "2001:db8::10"` gives `@[2001:db8::10]:6432/`.
  - TUI: empty domain shows the "Public IP address" field prefilled with the detected IP; a domain hides it; hint copy below.
- [ ] **Step 2: Run** the packages' tests: FAIL.
- [ ] **Step 3: Implement.** Copy, verbatim: TUI domain hint "Optional. With a domain, applications can verify this server. Without one, connections are encrypted with a certificate made by this server, and you can add a domain later from the console."; IP hint "Detected on this server. Behind NAT (AWS, GCP, floating IP), type the public IP address instead."; `--ip` help "public IP address of the server, used when there is no --domain (default: the one detected)"; `--domain` help "domain name of the server (optional; A record pointing to this server)". Private-IP error: "%s is not a public IP address: applications could not reach it. Give this server's public IP address".
- [ ] **Step 4: Run** `go test -short ./...`: PASS. **Commit** `feat(install): install with a public IP address when there is no domain`.

### Task 2: the "Address" pre-check in IP mode

**Files:**
- Create: `internal/hostcheck/address.go`
- Modify: `internal/install/checks.go` (the DNS check ~117 and the port-80 / provided-cert check), tests in `hostcheck_test.go` and `checks_test.go`; the TUI if it keys on the `dns` or `port80` IDs (grep in `internal/tui`)

**Interfaces:**
- Produces: `func (h Host) Address(ctx context.Context, ip net.IP) Result`, `ID "address"`, `Title "Address"`.

- [ ] **Step 1: Failing tests.** `TestAddress_OnInterface` → `OK`, detail "203.0.113.5 is this server's public address". `TestAddress_BehindNAT` → `OK`, detail exactly "203.0.113.5 is not on any network interface: normal behind NAT. Nothing here proves it reaches this server: test a connection after the installation". `TestChecks_IPMode`: the install checks call `Address`, never `DNS`; the port-80 check is `Skipped` with detail "no domain: not needed".
- [ ] **Step 2-4:** run (FAIL), implement, `go test -short ./...` (PASS).
- [ ] **Step 5: Commit** `feat(install): check the address instead of DNS and port 80 when there is no domain`.

### Task 3: the self-signed certificate

**Files:**
- Create: `internal/certself/certself.go`, `internal/certself/certself_test.go`
- Modify: `internal/install/steps.go` (`stepCert` ~293), `internal/install/reload.go` (marker constants ~24-36), `internal/install/renew.go` (`RenewCert`), `internal/install/install.go` (~1243: `BASALITH_SSLMODE`; the final summary), `internal/config/env.go` (`CertMode`), `internal/cli/status.go` (fingerprint line), tests (`steps` tests, `renew_test.go`, `config/env_test.go`, `status_test.go`)

**Interfaces:**
- Produces: `certself.Generate(ip net.IP, now time.Time) (certPEM, keyPEM []byte, err error)`; `certself.Fingerprint(certPEM []byte) (string, error)`; `certself.Covers(certPEM []byte, ip net.IP, now time.Time) bool` (parses, SAN contains the IP, valid now with more than 30 days left); `install.SourceSelfSigned = "selfsigned"`; `config.Config.CertMode()` may return `"selfsigned"`.

- [ ] **Step 1: Failing tests.**
  - `TestGenerate`: one SAN of type IP equal to the input, no DNS SAN, ECDSA P-256 key, `NotAfter - NotBefore` = 10 × 365 days, `IsCA` false, key usage includes digital signature and ext key usage server auth; `tls.X509KeyPair(cert, key)` succeeds.
  - `TestFingerprint`: format `^([0-9A-F]{2}:){31}[0-9A-F]{2}$`, stable for the same PEM.
  - `TestStepCert_IPMode`: writes cert and key with the same owners and modes as `acme.Install` (`fullchain.pem` 0644 root:root, `privkey.pem` 0640 root:basalith-pgbouncer), marker `selfsigned`, no ACME call; rerun keeps the same certificate (`Covers` true) and reports it unchanged; the renewal timer is still installed.
  - `TestRenewCert_SelfSigned`: returns no error, `Renewed` false, and the CLI prints "Self-signed certificate: nothing to renew."
  - `TestCertMode_SelfSigned`: IP host + certificate module → `"selfsigned"`; domain → `"letsencrypt"` as before.
  - `TestReconcile_SSLMode`: IP mode writes `BASALITH_SSLMODE=require`; domain writes `verify-full`.
  - Summary and `status`: a line "Certificate: self-signed, fingerprint <FP>".
- [ ] **Step 2-4:** run (FAIL), implement, `go test -short ./...` (PASS).
- [ ] **Step 5: Commit** `feat(cert): self-signed certificate on the IP when there is no domain`.

### Task 4: doctor, status and the update gate in IP mode

**Files:**
- Modify: `internal/install/health.go` (`checkDNS` ~1595, `checkTLS` ~901, the certificate block ~815), `internal/tlsprobe` (return the served leaf certificate), `internal/cli/status.go`, tests (`health_test.go`, `status_test.go`, `tlsprobe` tests)

**Interfaces:**
- Consumes: `hostcheck.Host.Address` (Task 2), `certself.Fingerprint` (Task 3).
- Produces: a doctor result `ID "domain"`, `Title "Domain"`, shown as a note (same rendering path as the `updates` note: `noteSymbol`), detail "none: connections are encrypted, but applications cannot verify this server", fix "Add a domain: console, Server > Domain and certificate, or sudo basalith domain set <domain>."

- [ ] **Step 1: Failing tests.**
  - `TestHealth_IPMode_NoBlockingFailure`: IP-mode fake with a served certificate equal to the file → no `Failed` result with `Blocking`; the `dns` result is replaced by `address`; a `domain` note is present.
  - `TestCheckTLS_SelfSignedPinned`: served fingerprint equals the file → OK, detail "self-signed certificate served (fingerprint <first 8 hex pairs>…)"; different → Failed, detail "PgBouncer serves another certificate than " + `poolersetup.CertFile`, fix "Run sudo basalith cert reload.".
  - `TestStatus_IPMode`: ⚠ line "Domain  none (connections encrypted, server not verified)" and no "run doctor" line when everything else is fine.
  - Domain installs: existing `checkTLS` and `checkDNS` tests unchanged and green.
- [ ] **Step 2-4:** run (FAIL), implement, `go test -short ./...` (PASS).
- [ ] **Step 5: Commit** `feat(health): doctor and status understand a server without a domain`.

### Task 5: per-tool connection URLs and the certificate download

**Files:**
- Modify: `internal/api/api.go` (`CertInfo`: add `Fingerprint string json:"fingerprint,omitempty"`; mode `selfsigned`), `internal/api/server.go`, a new route serving the certificate PEM (follow how the API registers its read-only routes), `web/src/api-types.ts`, `web/src/snippets.ts`, `web/src/connect/ConnectPanel.tsx`, `web/src/pages/NewDatabase.tsx`, their tests

**Interfaces:**
- Consumes: Task 0 `RESULTS.md` (the parameters, per tool and per URL).
- Produces: `GET /api/server/certificate.pem` (200 with `Content-Type: application/x-pem-file`, `Content-Disposition: attachment; filename="basalith-server.pem"` in `selfsigned` mode; 404 otherwise); in TS, `withClientParams(url: string, tool: Orm | "other", which: "database" | "direct", mode: CertMode): string`.

- [ ] **Step 1: Failing tests.** Vitest: in `selfsigned` mode, each (tool, URL) gets exactly the query string from `RESULTS.md` appended to the base URL's `sslmode=require`; in `letsencrypt` mode the URLs are unchanged (`verify-full`, nothing added); "Other" shows the libpq URL plus the line "Node.js (pg, Prisma 7): add &uselibpqcompat=true to the URL." (adjust to `RESULTS.md` if it says otherwise); the Connect panel in `selfsigned` mode shows "Download the server certificate" and the line "To verify this server without a domain: sslmode=verify-full&sslrootcert=<path to basalith-server.pem>". Go: the certificate route returns the file in `selfsigned` mode and 404 in `letsencrypt` mode; it needs a session like the other API routes.
- [ ] **Step 2-4:** run (FAIL), implement, run web checks and `go test -short ./...` (PASS). The `pg_dump` command of restricted accounts keeps the libpq URL.
- [ ] **Step 5: Commit** `feat(console): connection URLs that work with each tool on a server without a domain`.

### Task 6: the console warning

**Files:**
- Modify: the Home page and the Connect panel (find where Home renders its top sentence and reuse the existing notice style; no new banner component if one exists), `web/src/api-types.ts` if needed, tests

- [ ] **Step 1: Failing tests.** In `selfsigned` mode, Home and the Connect panel show exactly "Connections are encrypted, but your applications cannot verify this server. Add a domain to fix it." with a link "Add a domain" to `/server/domain`; in `letsencrypt` and `provided` modes, nothing.
- [ ] **Step 2-4:** run (FAIL), implement, run web checks (PASS).
- [ ] **Step 5: Commit** `feat(console): warn while the server has no domain`.

### Task 7: add a domain (`install.AddDomain` and `basalith domain set`)

**Files:**
- Create: `internal/install/domain.go`, `internal/install/domain_test.go`, `internal/cli/domain.go`, `internal/cli/domain_test.go`
- Modify: `internal/cli/root.go` (register), command-list tests (`command_names_test.go`, `unit_commands_test.go`) if they list commands

**Interfaces:**
- Consumes: `acme.CheckReachable`, `acme.Obtain`, `acme.Install`, `acme.Explain`, `poolersetup.Reload`, the settings digest and `StateInputs` update used by `pool set` (`internal/cli/pool.go` ~291), the module-change machinery (`run` with `edit`, `module.go:264`) for writing `basalith.conf` and restarting the console.
- Produces: `func (i *Installer) AddDomain(ctx context.Context, domain string, o DomainOptions) ([]string, error)`; `type DomainOptions struct { ACMEDirectory string; ACMECACert []byte }`; `func CheckDomainDNS(ctx context.Context, h hostcheck.Host, domain, ip string) hostcheck.Result` (resolves A/AAAA, compares with the stored IP, Cloudflare proxy detection; texts without "press Enter").

- [ ] **Step 1: Failing tests.**
  - `TestAddDomain_RefusesOutsideIPMode`: domain install → error "This server already has a domain (<d>). Changing it is not supported."; certificate module off → error "The certificate module is off: your certificate is managed outside Basalith."
  - `TestCheckDomainDNS`: A record equal to the stored IP (not on any interface) → OK; different IP → Failed, fix "Point the A record of <domain> to <ip>, then check again."; Cloudflare IP → Failed with the grey-cloud fix.
  - `TestAddDomain_Success`: order of effects: DNS check, reachability (staging), obtain (production), install, `RELOAD`, then `basalith.conf` has `BASALITH_PUBLIC_HOST=<domain>` and `BASALITH_SSLMODE=verify-full`, marker `acme`, settings digest and `StateInputs.Domain` updated, console restarted; Postgres untouched.
  - `TestAddDomain_FailureLeavesIPMode`: obtain fails → `basalith.conf`, certificate files, marker and `BASALITH_SSLMODE` byte-identical to before; the error carries `acme.Explain`'s cause and fix.
  - `TestAddDomain_PoolStillWorks`: after success, the pool-settings digest check used by `pool set` and `module` passes.
  - CLI `domain set`: root required; prints each step; final lines exactly "Applications still using the IP address keep working (encrypted, not verified)." and "Update DATABASE_URL and DIRECT_URL in each application to verify the server (console, Connect page)." Hidden flags `--acme-directory`, `--acme-ca` like `cert renew`.
- [ ] **Step 2-4:** run (FAIL), implement, `go test -short ./...` (PASS).
- [ ] **Step 5: Commit** `feat(cli): basalith domain set adds a domain to a server without one`.

### Task 8: the console page and its root request service

**Files:**
- Create: `internal/install/domainrequest.go` (or next to the pool request code: follow `internal/poolsettings/request.go` and `internal/cli/spool.go`), `internal/cli/domain.go` (hidden `domain request` subcommand), `web/src/pages/server/Domain.tsx` and its test
- Modify: `internal/units/units.go` (new `DomainRequestPath = "basalith-domain-request.path"`, `DomainRequestService = "basalith-domain-request.service"`, `DomainDropDir = "/run/basalith/domain"`, added to the unit list and descriptions like the pool ones ~71/108/640-780), the console API (routes: `POST /api/server/domain/check` runs `CheckDomainDNS` unprivileged; `POST /api/server/domain` drops a request; `GET /api/server/domain` returns mode, host, request state and last result), the sidebar's Server group, tests in each package

**Interfaces:**
- Consumes: `install.AddDomain`, `CheckDomainDNS` (Task 7).

- [ ] **Step 1: Failing tests.**
  - Units: the `.path` unit watches `DomainDropDir`, the service runs `basalith domain request` as root with the same hardening as the pool service.
  - Request service: a request file with a domain calls `AddDomain` under the common lock and writes a result (success, or cause and fix); a stale or malformed request is dropped, like pool requests; a busy lock gives the pool's "busy" wording.
  - API: `check` returns the `CheckDomainDNS` result; `POST` refuses outside IP mode (409, same messages as Task 7); `GET` reports "pending" while the service is active (same `systemctl show` probe as `poolRequestActive`).
  - Page (Vitest): step 1 domain field; step 2 shows "A  <domain>  ->  <ip>" (and AAAA when the server has a public IPv6) with copy buttons and the grey-cloud note; "Check DNS" shows the result; "Get the certificate" is disabled until the check is OK; while pending, a progress line; on failure, cause and fix; on success, the new state and a link to the Connect page. Outside IP mode the page is read-only (host, certificate issuer, valid until).
- [ ] **Step 2-4:** run (FAIL), implement, run web checks and `go test -short ./...` (PASS).
- [ ] **Step 5: Commit** `feat(console): add a domain from the console`.

### Task 9: refuse a manual downgrade below IP mode

**Files:**
- Modify: `internal/upgrade/upgrade.go` (the preflight that runs before any change for `upgrade --file`), the version manifest or a constant holding the first release with IP mode (see `deploy/release/manifest`), tests in `upgrade_test.go`

- [ ] **Step 1: Failing test.** `TestUpgrade_RefusesDowngradeBelowIPMode`: IP-mode server, target version older than the IP-mode release → refused before any change, message exactly "This server has no domain: Basalith <version> cannot run it. Add a domain first (console, Server > Domain and certificate)."; same target on a domain server → allowed as today; automatic rollback to the previously installed binary is not affected.
- [ ] **Step 2-4:** run (FAIL), implement, `go test -short ./...` (PASS).
- [ ] **Step 5: Commit** `feat(upgrade): refuse a downgrade that cannot run a server without a domain`.

### Task 10: documentation and changelog

**Files:**
- Modify: `README.md` ("Before you start"), `docs/installation.md` ("What you need", "Prepare before you start", "Step 1: the checks", "Without the interface" with `--ip`, new "Add a domain later"), `docs/troubleshooting.md`, `docs/verify-installer.md`, `CHANGELOG.md` ("Unreleased")

- [ ] **Step 1: Write.** The README says the domain is optional and recommended; without one, connections are encrypted but applications cannot verify the server, and a domain can be added later from the console. `installation.md` says plainly what IP mode protects (eavesdropping) and does not (someone impersonating the server), and shows the per-tool parameters from `RESULTS.md`. Troubleshooting: every message from Tasks 1 to 9, the node-postgres certificate error text recorded in `RESULTS.md`, and the `~/.postgresql/root.crt` case.
- [ ] **Step 2: Check** each new message string appears in `troubleshooting.md` (`grep -F`), and relative links resolve.
- [ ] **Step 3: Commit** `docs: install without a domain and add it later`.

### Task 11: end-to-end check on a disposable VM

No code unless a defect appears (then: failing test first, fix, commit).

- [ ] **Step 1:** Install on the e2e VM without `--domain`. Expected: install green, summary shows the fingerprint, `doctor` has no failure and one Domain note, `status` shows ⚠ Domain.
- [ ] **Step 2:** From another machine, run the Task 0 client scripts with the URLs the console gives. Expected: every client connects; `verify-full` with `sslrootcert=basalith-server.pem` connects too.
- [ ] **Step 3:** `upgrade --file` to a newer build of the branch. Expected: goes through without `--allow-unhealthy`.
- [ ] **Step 4:** In the console, add the VM's nip.io name with Pebble (hidden ACME flags through the request, or `basalith domain set` if the request path cannot take them). Expected: certificate obtained, warning gone, Connect shows `verify-full` URLs; the old IP URLs still connect (Task 0 scripts); the pool page still saves a setting.
- [ ] **Step 5:** Record pass or fail per step, with output, in the branch's final report.
