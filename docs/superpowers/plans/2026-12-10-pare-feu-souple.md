# Flexible firewall and the Ports page: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Installing Basalith never closes a port already open to the outside, SSH is never lost, and the console shows a read-only Ports page with commands to copy.

**Architecture:** UDP ports join the existing extra-ports list. A pure `ports.Build` turns listeners + firewall state into three lists (open / published by Docker / blocked) used by the CLI, doctor and the inventory. The install keeps every open port whenever Basalith's table starts filtering. A visible `basalith firewall` command lists, opens and closes ports; a systemd path unit adds a new SSH port at once; Basalith's table is reloaded after `nftables.service` restarts.

**Tech Stack:** Go (internal/firewall, hostcheck, install, cli, tui, inventory, units, api), nftables, UFW, systemd, React/TypeScript (web/src/pages/server), Astro docs (site/).

**Spec:** docs/superpowers/specs/2026-12-10-pare-feu-souple-design.md

## Global Constraints

- User texts in English, plain; no emoji; never a coloured stripe on an element's side edge; icons from the app's existing set (lucide).
- The console never opens or closes a port: display and `CommandBlock` (copy) only.
- An update never opens or closes a port without a user action.
- No SSH port is ever removed automatically (install, update, refresh). `close` refuses a port sshd uses at the time of the command.
- basalith.conf is written only by `Settings.Put` under the common lock; a default value is never written.
- Conf format: `BASALITH_FIREWALL_EXTRA_PORTS=443,8080,51820/udp` (TCP bare, UDP with `/udp`; `/tcp` accepted on input, never written). A v0.2.0 binary refuses `/udp`: document it.
- Every load of rules by install, `open`, `close` keeps the current net (120 s revert timer, SSH probe, removal on failure). `boot` and `refresh` load without probe (they only add openings).
- UFW active: Basalith only adds/removes its own rules commented `basalith`; never touches the user's UFW rules.
- Commands shown: `sudo basalith firewall open <port>/<proto>`, `sudo basalith firewall close <port>/<proto>`, `sudo basalith firewall refresh`.

## Review Focus

1. A service listening only on a private address or `172.17.0.1` at install: kept (its port opened), and reachable from a container via `docker0`/`br-*`. Test in Task 1 (rules) and Task 3 (keep list).
2. sshd moved from 22 to 2222 after install, then sshd restarted: 2222 is in the rules before the restart (path unit + refresh), 22 stays and is shown as "SSH, no longer used by sshd"; `close 22` allowed, `close 2222` refused. Tests in Tasks 2, 4, 5.
3. `module enable firewall` on a running server (table not loaded): every open port kept, same as a first install. Test in Task 3.
4. `systemctl restart nftables` (flush ruleset): Basalith's table is back right after. Test in Task 5 (unit golden) and the e2e note.
5. UFW active with default incoming `allow`: the blocked list is empty and says why; with `deny`, a port covered by a user `allow` rule is listed as "your UFW rule" without command. Test in Task 2.

---

### Task 1: UDP ports and internal interfaces in the rules

**Files:**
- Modify: `internal/config/settings.go` (parse/Put/Validate of `KeyExtraPorts`), `internal/firewall/rules.go` (`Spec`, `Rules`, `Validate`), `internal/firewall/ufw.go` (UDP rules), `internal/install/health.go` (`nftAccept` regex ~1330, `expectedPorts`), `internal/install/steps.go` (`stepFirewall` fills the Spec)
- Test: `internal/config/settings_test.go`, `internal/firewall/rules_test.go` + `testdata/*.nft`, `internal/firewall/apply_test.go` (UFW), `internal/install/health_test.go`

**Interfaces:**
- Produces: `config.Settings.ExtraUDPPorts []int`; `firewall.Spec.ExtraUDPPorts []int` (json `extra_udp_ports,omitempty`); `type firewall.PortProto struct{ Port int; Proto string }` ("tcp"|"udp") with `String() string` ("443/tcp") and `func ParsePortProto(s string) (PortProto, error)` (bare = tcp; error text `"<s>: use a port between 1 and 65535, optionally followed by /tcp or /udp"`).

- [ ] **Step 1: Failing tests**
  - settings: `"443,51820/udp,8080/tcp"` → `ExtraPorts [443 8080]`, `ExtraUDPPorts [51820]`; Put writes `443,8080,51820/udp`; empty both → key absent; `5432/udp` accepted (UDP never reserved); `5432` refused as today; `1/xyz` refused.
  - nft golden: new rule `iifname { "wg*", "tailscale0", "docker0", "br-*" } accept` placed after `ct state invalid drop`, replacing `iifname "tailscale0" accept`; `udp dport { 51820 } accept` when UDP ports; `udp dport 41641 accept` still only with Tailscale; `TestNft_Syntax` passes on the new golden.
  - UFW: UDP port → `ufw allow 51820/udp comment basalith`; removal of a dropped UDP port.
  - health: `nftPorts`/regex recognises `udp dport`; an UDP extra port missing from the table fails like a TCP one.
- [ ] **Step 2: Run** `go test ./internal/config/ ./internal/firewall/` — FAIL.
- [ ] **Step 3: Implement.** `PortProto` and `ParsePortProto` in `internal/firewall/ports.go`.
- [ ] **Step 4: Run** `go test ./internal/config/ ./internal/firewall/ ./internal/cli/ && go test -timeout 9m ./internal/install/` — PASS (≈220 s for install; slow, not hung).
- [ ] **Step 5: Commit** `feat(firewall): UDP ports and traffic from VPN and Docker networks`

### Task 2: Listeners and the three lists

**Files:**
- Modify: `internal/hostcheck/net.go` (TCP+UDP listeners)
- Create: `internal/ports/ports.go`, `internal/ports/ports_test.go`

**Interfaces:**
- Consumes: `firewall.PortProto`, `firewall.Spec`.
- Produces:
  - `type hostcheck.Listener struct{ Port int; Proto string; Addr string; Program string; Loopback bool }` and `func (h Host) Listeners(ctx context.Context) ([]Listener, error)` (`ss -ltnupH`, both protocols; reuse `parseSS`).
  - `type ports.Origin string` with constants `OriginSSH="SSH"`, `OriginSSHOld="SSH, no longer used by sshd"`, `OriginBasalith="Basalith"`, `OriginKept="kept open"`, `OriginUFWUser="your UFW rule"`, `OriginDocker="published by Docker"`.
  - `type ports.Entry struct{ Port int; Proto string; Program string; Origin Origin; Command string }`.
  - `type ports.View struct{ Mode string /* "nftables"|"ufw"|"off" */; Open, Docker, Blocked []Entry; Note string }`.
  - `type ports.UFWState struct{ DefaultIncoming string; Allowed []firewall.PortProto /* user + basalith */; Basalith []firewall.PortProto }`.
  - `func ports.Build(ls []hostcheck.Listener, s firewall.Spec, mode string, sshNow []int, ufw ports.UFWState) ports.View` — pure.
  - `func ports.Collect(ctx context.Context, h hostcheck.Host, r system.Runner, f system.Files, moduleOn bool) (ports.View, error)` — reads listeners, mode (`firewall.Mode`), saved spec (`/etc/basalith/firewall.json`), SSH ports now (`hostcheck.FindSSHPorts`), `ufw status verbose`; then `Build`.
- Rules of `Build`:
  - Open: SSH ports of the spec (`OriginSSH` if in `sshNow`, else `OriginSSHOld` with command `close`), `s.OpenPorts()` as `OriginBasalith` (no command), `ExtraPorts`/`ExtraUDPPorts` not already listed as `OriginKept` with command `sudo basalith firewall close <p>/<proto>`. Program from listeners when known.
  - Docker: listeners whose program is `docker-proxy`, no command.
  - Blocked: non-loopback listeners not open and not Docker, command `sudo basalith firewall open <p>/<proto>`. Postgres and console ports never offered (listed without command if they listen publicly).
  - UFW: Open = Basalith's rules + user `allow` rules (`OriginUFWUser`, no command); Blocked computed only when `DefaultIncoming` is `deny`/`reject`; otherwise empty and `Note = "UFW lets every port in by default: nothing is blocked."`.
  - Off: `Mode="off"`, every non-loopback listener in Open with origin empty, `Note = "The firewall is managed outside Basalith: these ports are not filtered by Basalith. To let Basalith manage it: sudo basalith module enable firewall"`.

- [ ] **Step 1: Failing tests** (`ports_test.go`, table-driven, one per rule above) plus: `Review Focus 2` (spec SSH [22 2222], sshNow [2222] → 22 `OriginSSHOld` with `close 22/tcp`, 2222 `OriginSSH` without command); `Review Focus 5` (UFW allow/deny cases); a UDP listener `51820/udp` blocked → command `open 51820/udp`; listeners parse test for `ss -ltnupH` sample with udp lines.
- [ ] **Step 2: Run** `go test ./internal/ports/ ./internal/hostcheck/` — FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** same — PASS; `go vet`.
- [ ] **Step 5: Commit** `feat(ports): the open, Docker and blocked port lists`

### Task 3: Keep every open port when the table starts filtering

**Files:**
- Modify: `internal/install/checks.go` (`exposed`, `Exposed`, `ExposedQuestion`), `internal/install/install.go` (`Inputs`), `internal/install/module.go` (`PlanModule`, `AddPorts`), `internal/install/steps.go` (`stepFirewall`: merge saved SSH ports), `internal/cli/install.go` (`askExposed`, `exposedYesLine`), `internal/cli/module.go` (enable firewall), `internal/tui/prepare.go` (`fetchExposed`, `updateExposed`)
- Create: `internal/firewall/state.go`
- Test: matching `_test.go`, `internal/tui/model_test.go` and goldens

**Interfaces:**
- Consumes: `hostcheck.Host.Listeners`, `firewall.PortProto`.
- Produces:
  - `func firewall.Filtering(ctx context.Context, r system.Runner) (bool, error)` — true when `nft list table inet basalith` succeeds.
  - `func (i *Installer) KeepCandidates(ctx context.Context, in Inputs) ([]Keep, error)` with `type install.Keep struct{ firewall.PortProto; Program string }`: non-loopback listeners (TCP+UDP) minus SSH, Basalith's ports, Postgres, console, DHCP client (udp 68), `docker-proxy`; empty when UFW is active or when `Filtering` is true.
  - `Inputs.ClosePorts []firewall.PortProto` (ports the user chose to close); every other candidate is added to the extra lists.
  - Texts: list line `"These ports stay open: " + "443/tcp (nginx), 51820/udp (wireguard)"`; question `"Type the ports to close (for example 8080/tcp 51820/udp), or press Enter to keep them all:"`.
- `stepFirewall` merges `hostcheck.FindSSHPorts` with the saved spec's SSH ports (never drops one).

- [ ] **Step 1: Failing tests**
  - first install, listeners nginx 0.0.0.0:443/tcp, wireguard 0.0.0.0:51820/udp, app 10.0.0.5:5000/tcp, docker-proxy 8080 → candidates 443/tcp, 51820/udp, 5000/tcp; Docker info line unchanged; `--yes` keeps all; typing `51820/udp` closes it.
  - `Filtering` true (re-install) → no candidates, no question.
  - Review Focus 3: `module enable firewall` with table absent → same candidates, same keep-all default.
  - UFW active → no candidates.
  - TUI: checklist all checked, unchecking one adds it to `ClosePorts`.
  - SSH merge: saved [22], detected [2222] → spec [22 2222].
- [ ] **Step 2: Run** `go test ./internal/install/ ./internal/cli/ ./internal/tui/ ./internal/firewall/` — FAIL.
- [ ] **Step 3: Implement**; remove the old "will be closed. Add it to the list?" flow and its texts.
- [ ] **Step 4: Run** `go test ./internal/cli/ ./internal/tui/ ./internal/firewall/ && go test -timeout 9m ./internal/install/` — PASS; regenerate goldens and say which.
- [ ] **Step 5: Commit** `feat(install): keep every open port when the firewall starts filtering`

### Task 4: `basalith firewall` list, open, close, refresh

**Files:**
- Modify: `internal/cli/firewall.go` (visible group), `internal/install/` (a service method applying a new extra-port list, like `ApplyPool`), `cmd/basalith/` wiring
- Test: `internal/cli/firewall_test.go`, install test for the apply method; regenerate CLI reference: `UPDATE_CLI_DOC=1 go test ./internal/clidoc/` then `go test ./internal/clidoc/`

**Interfaces:**
- Consumes: `ports.Collect`, `ports.View`, `firewall.ParsePortProto`, `firewall.Filtering`.
- Produces: `func (i *Installer) SetFirewallPort(ctx context.Context, p firewall.PortProto, open bool) error` — Settings.Put under the existing settings digest rules (like `SetUpdatesReboot`/`ApplyPool`), then reload: nftables via `firewall.ApplyReport` with the SSH probe; UFW via adding/removing the `basalith` rule.
- Behaviour:
  - `sudo basalith firewall` prints the three lists (headings `Open to the outside`, `Published by Docker`, `Listening, blocked by the firewall`, each row `443/tcp  nginx  kept open` and the command under it), then `Note` if any. Needs root.
  - `open <p>`: refuses Postgres/console ports (`"<p> is the Postgres port: Postgres is never opened to the Internet."`, same style for the console); already open → `"<p> is already open."` exit 0.
  - `close <p>`: refuses a port in `FindSSHPorts` now (`"<p> is an SSH port in use: closing it would cut your access."`), a Basalith port (`"Basalith uses <p>."`); a stale SSH port is removed from the saved SSH ports; not open → `"<p> is not open."` exit 0.
  - Module off: both refuse with `"The firewall is managed outside Basalith. To let Basalith manage it: sudo basalith module enable firewall"`.
  - Lock: `takeLock` like `pool set`; busy → usual refusal.
  - `refresh` (hidden): re-detects SSH ports, adds new ones to the saved spec, reloads without probe (like `Boot`); nothing new → no reload, exit 0; failure → old table kept, error printed, exit 1.
  - `boot` stays hidden.
- [ ] **Step 1: Failing tests** for each behaviour above (fake services), Review Focus 2 (`close 22/tcp` allowed when sshd uses only 2222; `close 2222/tcp` refused), UFW mode open/close add/remove `basalith` rule.
- [ ] **Step 2: Run** `go test ./internal/cli/` — FAIL.
- [ ] **Step 3: Implement**; `firewall` group visible, `boot` and `refresh` hidden.
- [ ] **Step 4: Run** `go test ./internal/cli/ ./internal/clidoc/ ./cmd/basalith/ && go test -timeout 9m ./internal/install/` — PASS.
- [ ] **Step 5: Commit** `feat(cli): basalith firewall lists, opens and closes ports`

### Task 5: SSH watch and nftables restart

**Files:**
- Modify: `internal/firewall/rules.go` (`Unit`), `internal/units/` or `internal/firewall` (new path unit + service), `internal/install/steps.go` (install/remove with the module, not in UFW mode), `internal/uninstall/uninstall.go`
- Test: unit goldens, `internal/install/steps_test.go`, `internal/uninstall/uninstall_test.go`

**Interfaces:**
- Produces units:
  - `basalith-firewall-ssh.path`: `PathChanged=/etc/ssh/sshd_config`, `PathChanged=/etc/ssh/sshd_config.d`, `PathChanged=/etc/systemd/system/ssh.socket.d`, `Unit=basalith-firewall-ssh.service`, `WantedBy=paths.target`.
  - `basalith-firewall-ssh.service`: oneshot `ExecStart=/usr/local/bin/basalith firewall refresh`, `rootHardening`-style lines as other root units.
  - `basalith-firewall.service` gains `PartOf=nftables.service` and `After=nftables.service` plus `WantedBy=nftables.service` (keep `Before=network-pre.target`, `DefaultDependencies=no`; check with `systemd-analyze verify` style test or golden that no ordering cycle is introduced — if `After=nftables.service` conflicts with `Before=network-pre.target`, use a separate `basalith-firewall-reload.service` with `PartOf=`/`After=nftables.service` running `firewall boot`, and say which in the report).
- [ ] **Step 1: Failing tests:** goldens for the units; install writes and enables them in nftables mode, removes them when the module is disabled or in UFW mode; uninstall removes them.
- [ ] **Step 2: Run** — FAIL. **Step 3: Implement.** **Step 4: Run** `go test ./internal/firewall/ ./internal/units/ ./internal/uninstall/ && go test -timeout 9m ./internal/install/` — PASS.
- [ ] **Step 5: Commit** `feat(firewall): add a new SSH port at once, reload after nftables restarts`

### Task 6: doctor tells the truth about ports

**Files:**
- Modify: `internal/install/health.go` (`checkOtherPorts` ~1275-1326, new check), `internal/install/testdata/fix-commands.json` if fix texts change
- Test: `internal/install/health_test.go`, `internal/install/fix_commands_test.go`, `web` fix test if the table changes

**Interfaces:**
- Consumes: `ports.Build` (or its rules) so doctor and the page agree.
- Produces:
  - `checkOtherPorts` (non-blocking): Docker ports `"<p>/tcp (docker-proxy): published by Docker, reachable from outside, not filtered by Basalith"`; blocked ports with fix `sudo basalith firewall open <p>/<proto>`; module off `"not filtered by Basalith"`. UDP included.
  - New check id `"ssh-rules"`, title `"SSH in the firewall"`: blocking failure when a port from `FindSSHPorts` is missing from the loaded rules, detail `"sshd listens on <p>, which the firewall does not let in"`, fix `"Run sudo basalith firewall refresh."`; OK otherwise; skipped when the module is off or UFW is active.
- [ ] **Step 1: Failing tests** for each message and the new check (missing → failed blocking; present → ok; module off → skipped).
- [ ] **Step 2–4:** run `go test -timeout 9m ./internal/install/ && go test ./internal/cli/ ./internal/upgrade/` — FAIL then PASS. The new check must not block upgrade wrongly: an upgrade on a server where it already fails is handled by the existing "already failing" rule; add a test in internal/upgrade if behaviour differs.
- [ ] **Step 5: Commit** `fix(doctor): say Docker ports bypass the firewall, check SSH is let in`

### Task 7: The Ports page

**Files:**
- Modify: `internal/inventory/inventory.go` (`Snapshot.Ports`), `internal/inventory/collect.go` (fill it with `ports.Collect`), `web/src/api-types.ts`, `web/src/routes.tsx`, `web/src/layout/Sidebar.tsx`, `web/src/demo/server.ts` (and `state.ts` if needed)
- Create: `web/src/pages/server/PortsPage.tsx`, `web/src/pages/server/PortsPage.test.tsx`
- Test: `internal/inventory/collect_test.go`, `internal/api` inventory test

**Interfaces:**
- Consumes: `ports.View`, `ports.Entry`.
- Produces: JSON `ports: { mode: "nftables"|"ufw"|"off", open: Entry[], docker: Entry[], blocked: Entry[], note: string }` with Entry `{port:number, proto:"tcp"|"udp", program:string, origin:string, command:string}`; collection error → `ports` null and the page shows the inventory's usual error state.
- Page: route `/server/ports`, sidebar item "Ports" in the Server group (lucide icon already used in the app, e.g. `Network`), `ServerFrame` + `useInventory()` like `ServicesPage.tsx`. Three sections titled `Open to the outside`, `Published by Docker` (sub-line `Reachable from outside: Basalith's firewall does not filter Docker.`), `Listening, blocked by the firewall`; rows `port/proto`, program, origin; command via `CommandBlock` under rows that have one; empty section → one muted line `None.`; `note` shown under the title. No button, input or toggle.
- [ ] **Step 1: Failing tests:** inventory JSON includes `ports` (never null slices → `[]`); page renders the three sections from a fixture, the commands, the UFW note, the off mode, `None.` for empty lists, no `button`/`input` except CommandBlock's copy; demo returns a plausible view (one kept nginx 443/tcp, one Docker 8080, one blocked node 3000).
- [ ] **Step 2: Run** `go test ./internal/inventory/ ./internal/api/` and `cd web && npx vitest run src/pages/server` — FAIL.
- [ ] **Step 3: Implement**, matching the density and styles of the other Server pages.
- [ ] **Step 4: Run** Go tests above, `cd web && npx vitest run && npm run lint && npx tsc --noEmit` — PASS.
- [ ] **Step 5: Commit** `feat(console): Ports page, read-only`

### Task 8: Docs and changelog

**Files:** `site/src/content/docs/docs/guides/alongside-other-services.md` (firewall section: keep-all at install, UDP, internal networks, the commands, UFW behaviour, Docker), a "Ports" section in `guides/console.md` or the firewall section, `troubleshooting/installation-steps.md` (Step 2), `troubleshooting/after-installation.md` (new doctor messages), `CHANGELOG.md` `[Unreleased]` (Added: Ports page, `basalith firewall`; Changed: install keeps open ports, UDP, VPN/Docker networks, SSH watch, nftables restart; Fixed: doctor Docker message; Good to know: a v0.2.0 binary refuses a `/udp` entry in `BASALITH_FIREWALL_EXTRA_PORTS`). Do not edit `reference/cli.md` by hand.

- [ ] **Step 1:** Write; quote messages exactly as in the code. English, plain, no emoji.
- [ ] **Step 2: Run** `cd site && npm run check && npm test && npm run build`, `go test -short ./...`, `cd web && npx vitest run` — PASS.
- [ ] **Step 3: Commit** `docs: flexible firewall and the Ports page`
