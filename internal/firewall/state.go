package firewall

import (
	"context"
	"errors"
	"io/fs"
	"regexp"
	"strconv"
	"strings"

	"github.com/basalith/basalith/internal/system"
)

// Filtering says whether the inet basalith table is loaded: true when
// "nft list table inet basalith" succeeds. A missing table, or nft missing,
// is false without an error; any other failure is returned. Read only.
func Filtering(ctx context.Context, r system.Runner) (bool, error) {
	_, err := r.Run(ctx, system.Cmd{Name: "nft", Args: []string{"list", "table", "inet", "basalith"}})
	return FilteringFrom(err)
}

// FilteringFrom reads the error of an "nft [-n] list table inet basalith"
// that was already run (doctor lists the table itself): nil, the table is
// loaded; table absent, it is not; any other error is returned.
func FilteringFrom(err error) (bool, error) {
	switch {
	case err == nil:
		return true, nil
	case tableAbsent(err):
		return false, nil
	}
	return false, err
}

// Saved says whether Basalith was filtering in nftables mode: firewall.json
// is there. It is written by every nftables load and removed when the
// module is disabled and when UFW takes over, so a table missing while
// firewall.json is there was flushed (systemctl restart nftables, a failed
// load at boot), not never loaded. An unreadable file counts as there: an
// update must not add ports on a doubt.
func Saved(f system.Files) bool {
	_, err := f.Read(SpecPath)
	return err == nil || !errors.Is(err, fs.ErrNotExist)
}

var nftAccept = regexp.MustCompile(`(tcp|udp) dport (?:\{([^}]*)\}|([\w-]+)) accept`)

// nftServices: "nft -n" writes numbers; these names are only used if a
// version writes services after all.
var nftServices = map[string]int{"ssh": 22, "http": 80, "https": 443}

// AcceptPorts reads the "<proto> dport … accept" ports of an "nft -n list
// table" output (single ports, sets and ranges).
func AcceptPorts(out, proto string) map[int]bool {
	open := map[int]bool{}
	for _, m := range nftAccept.FindAllStringSubmatch(out, -1) {
		if m[1] != proto {
			continue
		}
		list := m[2]
		if list == "" {
			list = m[3]
		}
		for _, tok := range strings.Split(list, ",") {
			tok = strings.TrimSpace(tok)
			if p, named := nftServices[tok]; named {
				open[p] = true
				continue
			}
			lo, hi, isRange := strings.Cut(tok, "-")
			a, err := strconv.Atoi(lo)
			if err != nil {
				continue
			}
			b := a
			if isRange {
				if b, err = strconv.Atoi(hi); err != nil || b < a || b-a > 65535 {
					continue
				}
			}
			for p := a; p <= b; p++ {
				open[p] = true
			}
		}
	}
	return open
}
