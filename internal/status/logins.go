package status

import (
	"context"
	"errors"
	"io"
	"maps"
	"net/netip"
	"strings"
	"time"

	"github.com/basalith/basalith/internal/cache"
	"github.com/basalith/basalith/internal/cacheaccess"
	"github.com/basalith/basalith/internal/guard"
	"github.com/basalith/basalith/internal/store"
)

const (
	// maxRefusals: lines written per address in a round. Five are what the
	// jail needs to ban it (maxretry).
	maxRefusals = 5
	// namesTimeout bounds the read of the recent names in Postgres: the round
	// that finds a blocking script must come in time.
	namesTimeout = time.Second
)

// CacheNames gives the names of the accesses that existed lately
// (store.Store).
type CacheNames interface {
	// RecentCacheNames: complete is false while an access deleted lately may
	// be missing from names.
	RecentCacheNames(ctx context.Context) (names []string, complete bool, err error)
}

// UseNames gives the watchdog the memory of the recent accesses, once Postgres
// is open. Until then it reports no refused login.
func (w *CacheWatchdog) UseNames(n CacheNames) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.names = n
}

// SeenNames returns the accesses this process has seen, with the date each was
// last seen. The minute pass writes them to the store.
func (w *CacheWatchdog) SeenNames() map[string]time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	return maps.Clone(w.seen)
}

// see notes the accesses that exist now and forgets those gone for more than
// store.CacheNamesKept.
func (w *CacheWatchdog) see(accesses []string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.seen == nil {
		w.seen = map[string]time.Time{}
	}
	now := time.Now()
	for _, a := range accesses {
		w.seen[a] = now
	}
	maps.DeleteFunc(w.seen, func(_ string, at time.Time) bool { return now.Sub(at) > store.CacheNamesKept })
}

// checkLogins reports to fail2ban the logins refused since the last round, on
// a name that is not an access: default, basalith-admin, an invented name.
//
// A wrong password on an access that exists, or existed lately, is almost
// always an app left with an old URL: banning it would cut an address that a
// hosting provider shares between many apps. The cache-auth alert tells it.
//
// Doubt bans nobody: when the names of the recent accesses cannot be read,
// the refused logins of the round are dropped. So are those of the first read
// of a connection: they piled up while nobody was reading, for days maybe,
// each entry merging a minute of refusals.
func (w *CacheWatchdog) checkLogins(ctx context.Context) {
	accesses, refused, err := w.conn.RefusedLogins(ctx)
	if cache.IsBusy(err) {
		return // a script started meanwhile: the next round deals with it
	}
	if err != nil {
		w.loginsFail("acl_log", err)
		return
	}
	w.loginsWork("acl_log")
	w.see(accesses)
	if w.fresh {
		w.fresh = false
		return
	}
	refused, err = w.unknown(ctx, refused)
	if err != nil {
		w.loginsFail("names", err)
		return
	}
	if len(refused) == 0 {
		return
	}
	var b strings.Builder
	perClient := map[netip.Addr]int{}
	for _, r := range refused {
		if perClient[r.Client]++; perClient[r.Client] <= maxRefusals {
			b.WriteString(guard.CacheRefusalLine(r.Client))
		}
	}
	if _, err := io.WriteString(w.refusals, b.String()); err != nil {
		w.loginsFail("write", err)
		return
	}
	w.loginsWork("write")
}

// unknown keeps the logins refused to a remote client on a name that is not
// an access and was not one lately. Postgres is asked only when needed.
func (w *CacheWatchdog) unknown(ctx context.Context, refused []cache.RefusedLogin) ([]cache.RefusedLogin, error) {
	w.mu.Lock()
	names := w.names
	var out []cache.RefusedLogin
	for _, r := range refused {
		if _, ok := w.seen[r.User]; !ok && r.Client.IsValid() && !r.Client.IsLoopback() {
			out = append(out, r)
		}
	}
	w.mu.Unlock()
	if len(out) == 0 {
		return nil, nil
	}
	if names == nil {
		return nil, errors.New("Postgres is not open yet")
	}
	ctx, cancel := context.WithTimeout(ctx, namesTimeout)
	defer cancel()
	list, complete, err := names.RecentCacheNames(ctx)
	if err != nil {
		return nil, err
	}
	w.loginsWork("names")
	recent := make(map[string]bool, len(list))
	for _, n := range list {
		recent[n] = true
	}
	kept := out[:0]
	for _, r := range out {
		// default, basalith* and what no access can be called are never in
		// doubt, even while the memory is young.
		if !recent[r.User] && (complete || cacheaccess.ValidateName(r.User) != nil) {
			kept = append(kept, r)
		}
	}
	return kept, nil
}

// loginsFail logs that the refused logins could not be reported, once until
// the action that failed succeeds: a round with nothing to report proves
// nothing about Postgres.
func (w *CacheWatchdog) loginsFail(action string, err error) {
	if w.loginsFailed == "" {
		w.loginsFailed = action
		w.log.Warn("collector: refused cache logins not reported to fail2ban", "step", "cache_logins", "action", action, "cause", cause(err))
	}
}

func (w *CacheWatchdog) loginsWork(action string) {
	if w.loginsFailed == action {
		w.loginsFailed = ""
	}
}
