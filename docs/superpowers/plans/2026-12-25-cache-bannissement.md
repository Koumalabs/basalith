# Cache Login Bans Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** fail2ban bans an address from the cache port after 5 refused logins in 10 minutes, but never for a wrong password on an existing or recent access.

**Architecture:** the collector's 2 s watchdog reads and clears Valkey's `ACL LOG`, keeps the refusals on names that are not (and were not lately) an access, and writes one fixed line per refusal to its journal. A second jail, in the file Basalith already manages, reads that journal and bans on the cache port only.

**Tech Stack:** Go, valkey-go, pgx, fail2ban (systemd backend), testcontainers.

**Spec:** `docs/superpowers/specs/2026-12-25-cache-bannissement-design.md`

## Global Constraints

- Jail `basalith-valkey`: cache port only, 5 failures, `findtime = 10m`, `bantime = 1h`, doubled each time, `1w` at most; same other settings as the pooler's.
- Only `reason=auth` counts; one entry is **one** failure whatever its `count`; 5 lines at most per address and per read.
- The name tried never appears in the journal line.
- Doubt (list of accesses or of recent names unreadable) = nothing reported.
- A name seen among the accesses in the last 30 days counts as existing.
- The watchdog's first duty is to stop blocking scripts: the login watch must never delay it past its 2 s round.
- Code, comments and docs in English; no emoji.
- The jail needs both modules `cache` and `protection`. The journal lines only need `cache`: switching `protection` restarts nothing.

## Review Focus

1. Collector restarted while `ACL LOG` holds days-old entries: no line (Task 3).
2. Postgres down or slow during an attack: no ban, one log line, scripts still stopped in time (Task 3).
3. An access deleted, or the module turned off then on, while an app still uses it: not banned (Tasks 2, 3).
4. A name forged to look like a refusal of someone else's address: no ban (Tasks 1, 4).
5. Rollback to an older binary: the jail goes away with the file that binary rewrites (Task 4).

---

### Task 1: Read the refused logins from Valkey

**Files:** Create `internal/cache/logins.go`, `internal/cache/logins_test.go`; Test `internal/cache/integration_test.go`

**Interfaces — Produces:**
```go
type RefusedLogin struct { User string; Client netip.Addr } // Client is invalid for the Unix socket
func (a *Admin) RefusedLogins(ctx context.Context) (accesses []string, refused []RefusedLogin, err error)
func clientAddr(info string) netip.Addr
```

- [ ] Unit test `TestClientAddr`: `id=4 addr=203.0.113.7:51022 laddr=…` gives `203.0.113.7`; `addr=[2001:db8::5]:1` gives `2001:db8::5`; `addr=[::ffff:203.0.113.7]:1` gives `203.0.113.7`; `addr=/run/valkey.sock:0`, no `addr=`, and `id=4 name=addr=6.6.6.6:1` give an invalid address.
- [ ] Integration test `TestRefusedLogins`: failures on `default`, `nobody`, the access `myapp` and a name holding a newline and a fake `addr=` come back with the client's address; a second call returns none; `NOPERM` refusals are left out; accesses are `myapp`, `other`; `Info().AuthFailures` still counts every failure.
- [ ] Implement: one pipeline `MULTI`, `ACL USERS`, `ACL LOG 1000` (the default returns 10), `ACL LOG RESET`, `EXEC`, so that the accesses are those of the moment of the read. Accesses are the users that are not `reserved`.
- [ ] `go test ./internal/cache -run 'ClientAddr|RefusedLogins'`, commit.

### Task 2: Remember the recent accesses

**Files:** Modify `internal/store/schema.sql`, `internal/store/cacheaccess.go`; Test `internal/store/cacheaccess_test.go`

**Interfaces — Produces:**
```go
const CacheNamesKept = 30 * 24 * time.Hour
func (s *Store) SeeCacheNames(ctx context.Context, seen map[string]time.Time) error // keeps the latest date, drops those past CacheNamesKept
func (s *Store) RecentCacheNames(ctx context.Context) ([]string, error)
```

- [ ] Test `TestCacheNames`: a name seen 29 days ago is recent, 31 days ago is not and its row is gone; an older date never replaces a newer one; `PruneCacheAccesses(nil)` leaves the names in place.
- [ ] Implement with a table `cache_names (name text PRIMARY KEY, seen_at timestamptz NOT NULL)`, apart from `cache_accesses`, which is pruned.
- [ ] `go test ./internal/store -run CacheNames`, commit.

### Task 3: Report the refusals

**Files:** Create `internal/status/logins.go`, `internal/status/logins_test.go`; Modify `internal/status/watchdog.go`, `internal/status/collector.go`, `internal/console/collect.go`, `internal/guard/fail2ban.go`

**Interfaces — Consumes:** Tasks 1 and 2. **Produces:**
```go
func guard.CacheRefusalLine(ip netip.Addr) string // "cache login refused: client=203.0.113.7\n"
type CacheNames interface { RecentCacheNames(ctx context.Context) ([]string, error) }
func NewCacheWatchdog(dial …, refusals io.Writer, log *slog.Logger) *CacheWatchdog
func (w *CacheWatchdog) UseNames(n CacheNames)            // once Postgres is open
func (w *CacheWatchdog) SeenNames() map[string]time.Time  // written by the minute pass
```
`CacheGuard` gains `RefusedLogins`; `CollectorStore` gains `SeeCacheNames`.

- [ ] Tests on a fake guard: refusals on `default`, `basalith-admin` and `nobody` give one line each; none for a current access, one seen earlier by this process, or one in `RecentCacheNames`; none on the first read of a connection, nor of the next one after a reconnection; none before `UseNames` or while `RecentCacheNames` fails, with one log line for the whole outage; loopback and Unix socket skipped; 8 entries from one address give 5 lines; no query to Postgres when nothing is refused; `RecentCacheNames` that hangs is cut at 1 s; a blocking script is still stopped.
- [ ] Test on the collector: a pass writes the watchdog's names, a failure is logged and the next pass writes them again.
- [ ] Implement; `cacheWatchdog` passes `os.Stderr`, `openCollector` calls `wd.UseNames(st)`.
- [ ] `go test ./internal/status ./internal/console`, commit.

### Task 4: The jail

**Files:** Modify `internal/guard/fail2ban.go`, `internal/install/{steps,module,health}.go`, `internal/uninstall/uninstall.go`; Tests beside them

**Interfaces — Produces:**
```go
type Ports struct{ Pooler, Cache int } // Cache 0: no cache jail
func Jail(p Ports) []byte
func CacheFilter() []byte
func Ensure(ctx, r, f, p Ports) ([]string, error)
const CacheFilterPath = "/etc/fail2ban/filter.d/basalith-valkey.conf"
```

- [ ] `TestJail_Exact`: `Jail(Ports{Pooler: 6432})` is byte for byte today's file; with `Cache: 6380` the `[basalith-valkey]` section follows. `CacheFilter` matches `CacheRefusalLine` with and without the journal prefix, IPv4 and IPv6, and nothing in a slog line that quotes it. Its unit is `units.CollectorService`.
- [ ] `TestEnsure_*`: with a cache port, waits for both jails and names the one that does not answer; without, removes the cache filter before the reload.
- [ ] Real `fail2ban-regex` on lines written by a real watchdog in front of a real Valkey, plus a forged name.
- [ ] Install: step 6 passes the port when `cache` is on; enabling or disabling `cache` replays step 6 when `protection` is on, after Valkey started, before the collector restarts. The plan of `module enable cache` announces it.
- [ ] Doctor checks both jails; `uninstall` and `Remove` take the filter away.
- [ ] `go test ./internal/guard ./internal/install ./internal/uninstall`, commit.

### Task 5: Texts

**Files:** `internal/modules/modules.go`, `internal/alerts/cache.go`, `web/src/demo/server.ts`, `site/src/content/docs/docs/{index,guides/valkey-cache,guides/alongside-other-services,getting-started/quickstart,troubleshooting/*}.md`, `site/src/components/Features.astro`, `skills/basalith-connect`, `CHANGELOG.md`

- [ ] Say who is banned and who never is, how to see and lift a ban (`sudo fail2ban-client set basalith-valkey unbanip <ip>`), and that an app without a user name logs in as `default` and gets banned.
- [ ] `go test ./...`, web and site tests and builds, commit.

### Task 6: Proof on a machine with systemd

- [ ] In a throwaway container with systemd, nftables and fail2ban: the generated jail and filter, a `basalith-collector.service` that prints five refusals; the address is banned on 6380 and not on 6432, and an Ensure without the cache lifts it.
