package cache

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"github.com/valkey-io/valkey-go"
)

// refusedMax bounds one read of ACL LOG: above the entries Valkey keeps
// (acllog-max-len, 128). Without a count, ACL LOG returns only 10.
const refusedMax = "1000"

// RefusedLogin is an entry of Valkey's ACL LOG for a login it refused. Valkey
// merges the refusals of a same user name over 60 seconds and keeps the
// address of the last one only: the earlier ones may have come from elsewhere,
// so an entry stands for one refusal, whatever its count.
type RefusedLogin struct {
	// User is the name the client sent: any bytes, never to be written to a
	// log as is.
	User string
	// Client is the address of the last refusal; invalid when it came through
	// the Unix socket.
	Client netip.Addr
}

// RefusedLogins returns the logins Valkey refused since the last call, and
// clears them (ACL LOG RESET), with the names of the accesses at that very
// moment: one transaction, so an access created or deleted meanwhile cannot
// be taken for an unknown name. The counters of INFO are left alone.
func (a *Admin) RefusedLogins(ctx context.Context) (accesses []string, refused []RefusedLogin, err error) {
	b := a.c.B
	res := a.c.DoMulti(ctx,
		b().Multi().Build(),
		b().Arbitrary("ACL", "USERS").Build(),
		b().Arbitrary("ACL", "LOG", refusedMax).Build(),
		b().Arbitrary("ACL", "LOG", "RESET").Build(),
		b().Exec().Build())
	for _, r := range res {
		if err := r.Error(); err != nil {
			return nil, nil, fmt.Errorf("read the refused logins of Valkey: %w", err)
		}
	}
	replies, err := res[len(res)-1].ToArray()
	if err != nil {
		return nil, nil, fmt.Errorf("read the refused logins of Valkey: %w", err)
	}
	if len(replies) != 3 {
		return nil, nil, fmt.Errorf("read the refused logins of Valkey: %d replies instead of 3", len(replies))
	}
	for i := range replies {
		// An error reply inside EXEC does not fail EXEC itself.
		if err := replies[i].Error(); err != nil {
			return nil, nil, fmt.Errorf("read the refused logins of Valkey: %w", err)
		}
	}
	users, err := replies[0].AsStrSlice()
	if err != nil {
		return nil, nil, fmt.Errorf("list the Valkey users: %w", err)
	}
	for _, u := range users {
		if !reserved(u) {
			accesses = append(accesses, u)
		}
	}
	entries, err := replies[1].ToArray()
	if err != nil {
		return nil, nil, fmt.Errorf("read the refused logins of Valkey: %w", err)
	}
	for i := range entries {
		r, ok, err := readRefused(&entries[i])
		if err != nil {
			return nil, nil, fmt.Errorf("read the refused logins of Valkey: %w", err)
		}
		if ok {
			refused = append(refused, r)
		}
	}
	return accesses, refused, nil
}

// readRefused reads an entry of ACL LOG; false when it is not a refused login
// but a command, a key or a channel denied to a logged-in client.
func readRefused(entry *valkey.ValkeyMessage) (RefusedLogin, bool, error) {
	m, err := entry.AsMap()
	if err != nil {
		return RefusedLogin{}, false, err
	}
	str := func(field string) (string, error) {
		v, ok := m[field]
		if !ok {
			return "", errors.New("ACL LOG has no " + field)
		}
		return v.ToString()
	}
	reason, err := str("reason")
	if err != nil || reason != "auth" {
		return RefusedLogin{}, false, err
	}
	user, err := str("username")
	if err != nil {
		return RefusedLogin{}, false, err
	}
	info, err := str("client-info")
	if err != nil {
		return RefusedLogin{}, false, err
	}
	return RefusedLogin{User: user, Client: clientAddr(info)}, true, nil
}

// clientAddr returns the IP address of a client-info line of Valkey
// ("id=4 addr=203.0.113.7:51022 laddr=... name=..."), invalid when there is
// none (Unix socket). addr comes before every field the client chooses (name,
// lib-name), and those hold no space: the first one is Valkey's own.
func clientAddr(info string) netip.Addr {
	for _, f := range strings.Fields(info) {
		if v, ok := strings.CutPrefix(f, "addr="); ok {
			ap, err := netip.ParseAddrPort(v)
			if err != nil {
				return netip.Addr{}
			}
			return ap.Addr().Unmap()
		}
	}
	return netip.Addr{}
}
