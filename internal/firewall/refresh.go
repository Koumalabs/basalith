package firewall

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"slices"

	"github.com/basalith/basalith/internal/system"
)

// Refresh adds to the saved rules the SSH ports of found that are not there
// yet ("basalith firewall refresh", started when the sshd configuration
// changes), and loads them. With nothing new, it still reloads the saved
// rules when the loaded table lacks one of their SSH ports, or is not loaded
// at all (as boot does). It never removes an SSH port. Like Boot, it
// loads without probe nor rollback timer: it only adds an opening, and sshd
// often listens on the new port only after its restart.
//
// No firewall.json (UFW mode, module disabled): nothing to do. A port that
// is the Postgres or console port is never added. Nothing new and every
// saved SSH port loaded: nothing is loaded nor written. If nft refuses the new rules, the old table stays
// loaded (nft -f is atomic), the old firewall.nft is put back and
// firewall.json is not changed. It returns the ports added.
func Refresh(ctx context.Context, r system.Runner, f system.Files, found []int) ([]int, error) {
	data, err := f.Read(SpecPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fail("Could not read "+SpecPath+": no SSH port was added.", diskFix)
	}
	var s Spec
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fail(SpecPath+" is unreadable: no SSH port was added.",
			"Run sudo basalith install again: it writes the file again.")
	}
	pg, console := s.closedPorts()
	var added []int
	for _, p := range uniqueSorted(found) {
		// Postgres and the console are never opened; the pooler and the cache
		// ports are Basalith's (the spec would refuse them as SSH ports, and
		// one bad candidate would block a real new SSH port).
		if p < 1 || p > 65535 || p == pg || p == console || p == s.PoolerPort || (s.CachePort != 0 && p == s.CachePort) ||
			slices.Contains(s.SSHPorts, p) {
			continue
		}
		added = append(added, p)
	}
	if len(added) == 0 {
		// Nothing new to save, but the loaded table may lack a saved SSH
		// port (edited, stale) or be gone (flushed): reload the saved rules.
		reload, err := sshMissingFromTable(ctx, r, s.SSHPorts)
		if err != nil || !reload {
			return nil, err
		}
	}
	s.SSHPorts = uniqueSorted(append(slices.Clone(s.SSHPorts), added...))
	if err := s.Validate(); err != nil {
		return nil, err
	}
	rules, err := s.Nft()
	if err != nil {
		return nil, err
	}
	specJSON, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return nil, err
	}
	old, oldErr := f.Read(NftPath)
	if err := f.Write(NftPath, rules, 0o644, "root", "root"); err != nil {
		return nil, fileErr(NftPath, err)
	}
	if _, err := r.Run(ctx, system.Cmd{Name: "nft", Args: []string{"-f", NftPath}}); err != nil {
		// Boot reloads firewall.nft: it must stay the one that is loaded.
		if oldErr == nil {
			_ = f.Write(NftPath, old, 0o644, "root", "root")
		}
		if len(added) == 0 {
			return nil, fail("nftables refused the saved rules: the loaded ones stay in place, without every SSH port.",
				"Run sudo basalith install again: it rebuilds the rules.")
		}
		return nil, fail("nftables refused the new rules: the old ones stay in place, without SSH "+sshWord(added)+".",
			"Run sudo basalith install again: it rebuilds the rules.")
	}
	if len(added) == 0 {
		return nil, nil
	}
	if err := f.Write(SpecPath, append(specJSON, '\n'), 0o644, "root", "root"); err != nil {
		return added, fail("SSH "+sshWord(added)+" is open, but "+SpecPath+" could not be written: it will not be reloaded at reboot until sudo basalith install has run.", diskFix)
	}
	return added, nil
}

// sshMissingFromTable says whether the loaded inet basalith table lacks one
// of the SSH ports, or is not loaded at all.
func sshMissingFromTable(ctx context.Context, r system.Runner, ssh []int) (bool, error) {
	res, err := r.Run(ctx, system.Cmd{Name: "nft", Args: []string{"-n", "list", "table", "inet", "basalith"}})
	switch {
	case err == nil:
	case tableAbsent(err):
		return true, nil
	default:
		return false, fail("Could not read the loaded firewall rules: no SSH port was added.",
			"Run sudo basalith install again: it rebuilds the rules.")
	}
	open := AcceptPorts(string(res.Stdout), "tcp")
	for _, p := range ssh {
		if !open[p] {
			return true, nil
		}
	}
	return false, nil
}

// sshWord writes "port 2222" or "ports 2222, 2223".
func sshWord(ports []int) string {
	if len(ports) == 1 {
		return "port " + JoinPorts(ports)
	}
	return "ports " + JoinPorts(ports)
}
