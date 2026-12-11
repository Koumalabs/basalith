package firewall

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/basalith/basalith/internal/system"
)

// UFWComment marks the Basalith UFW rules: it never touches the
// others.
const UFWComment = "basalith"

// ufwRule is a line of "ufw status numbered".
type ufwRule struct {
	num     int
	to      string // "80/tcp", "3000", "OpenSSH", "Nginx Full", "6000:6010/tcp"
	dest    string // destination address ("10.0.0.5 9100/tcp")
	iface   string // "80/tcp on eth0"
	v6      bool
	action  string // "ALLOW IN", "LIMIT IN", "DENY IN"
	from    string // "Anywhere", "203.0.113.4", without "(v6)"
	comment string
}

var portSpec = regexp.MustCompile(`^(\d+)(/(tcp|udp))?$`)

// protoPort returns the port of a destination "N/proto" or "N" (all
// protocols). Profiles, ranges, lists and the other protocol: false.
func protoPort(to, proto string) (int, bool) {
	m := portSpec.FindStringSubmatch(to)
	if m == nil || (m[3] != "" && m[3] != proto) {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	return n, err == nil
}

// tcpPort returns the port of a destination "N/tcp" or "N" (all
// protocols). Profiles, ranges, lists and "/udp": false.
func tcpPort(to string) (int, bool) { return protoPort(to, "tcp") }

// ours says whether the rule was added by Basalith: the comment, and the
// exact form that "ufw allow N/tcp comment basalith" (or N/udp) produces.
// A rule of another form commented "basalith" is not ours.
func (u ufwRule) ours() bool {
	m := portSpec.FindStringSubmatch(u.to)
	return u.comment == UFWComment && m != nil && m[3] != "" &&
		u.dest == "" && u.iface == "" && u.action == "ALLOW IN" && u.from == "Anywhere"
}

// is says whether the rule is the Basalith rule (e.g. "80/tcp") of this family.
func (u ufwRule) is(rule string, v6 bool) bool { return u.ours() && u.to == rule && u.v6 == v6 }

// onPort says whether the rule is about one of these ports, in tcp.
func (u ufwRule) onPort(ports []int) bool {
	n, ok := tcpPort(u.to)
	return ok && slices.Contains(ports, n)
}

// on says whether the rule is about this port and protocol ("N" covers both).
func (u ufwRule) on(pp PortProto) bool {
	n, ok := protoPort(u.to, pp.Proto)
	return ok && n == pp.Port
}

// userAllows says whether this is a user rule that lets traffic in on
// port, in tcp, whatever the source, interface or destination.
func (u ufwRule) userAllows(port int) bool { return u.userAllowsPP(PortProto{port, "tcp"}) }

func (u ufwRule) userAllowsPP(pp PortProto) bool {
	return !u.ours() && u.on(pp) && (u.action == "ALLOW IN" || u.action == "ALLOW" ||
		u.action == "LIMIT IN" || u.action == "LIMIT")
}

// denies says whether this is a user rule that refuses inbound traffic on
// the port (DENY or REJECT, not OUT), whatever the source.
func (u ufwRule) denies(pp PortProto) bool {
	return !u.ours() && u.on(pp) && (u.action == "DENY IN" || u.action == "DENY" ||
		u.action == "REJECT IN" || u.action == "REJECT")
}

// deniedFirst says whether, in a family, the first rule on the port (UFW
// stops at the first one that matches) is a user refusal.
func deniedFirst(rules []ufwRule, pp PortProto, families []bool) bool {
	for _, v6 := range families {
		first := ufwRule{}
		for _, u := range rules {
			if u.v6 != v6 || !(u.denies(pp) || u.userAllowsPP(pp) || (u.ours() && u.on(pp))) {
				continue
			}
			if first.num == 0 || u.num < first.num {
				first = u
			}
		}
		if first.num != 0 && first.denies(pp) {
			return true
		}
	}
	return false
}

// openToAll says whether the rule lets traffic in from everywhere, on any interface.
func (u ufwRule) openToAll() bool { return u.from == "Anywhere" && u.iface == "" && u.dest == "" }

// "[ 3] 6432/tcp (v6)   ALLOW IN    Anywhere (v6)   # basalith"
var ufwLine = regexp.MustCompile(`^\[\s*(\d+)\]\s+(.*)$`)

var ufwActions = []string{"ALLOW", "DENY", "REJECT", "LIMIT"}

// parseUFW reads the output of "ufw status numbered" (locale C). The lines
// without a number (title, headers) or without an action are ignored.
func parseUFW(out string) []ufwRule {
	var rules []ufwRule
	for _, line := range strings.Split(out, "\n") {
		m := ufwLine.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		num, err := strconv.Atoi(m[1])
		if err != nil {
			continue
		}
		body, comment, _ := strings.Cut(m[2], "#")
		f := strings.Fields(body)
		ai := slices.IndexFunc(f, func(s string) bool { return slices.Contains(ufwActions, s) })
		if ai < 1 {
			continue
		}
		u := ufwRule{num: num, comment: strings.TrimSpace(comment), v6: slices.Contains(f, "(v6)")}
		to := slices.DeleteFunc(slices.Clone(f[:ai]), func(s string) bool { return s == "(v6)" })
		if k := slices.Index(to, "on"); k >= 0 && k+1 < len(to) {
			u.iface = to[k+1]
			to = to[:k]
		}
		if isPort := portSpec.MatchString(lastOf(to)); len(to) == 2 && isPort {
			u.dest, u.to = to[0], to[1]
		} else {
			u.to = strings.Join(to, " ")
		}
		rest := f[ai:]
		u.action = rest[0]
		rest = rest[1:]
		if len(rest) > 0 && (rest[0] == "IN" || rest[0] == "OUT" || rest[0] == "FWD") {
			u.action += " " + rest[0]
			rest = rest[1:]
		}
		u.from = strings.Join(slices.DeleteFunc(slices.Clone(rest), func(s string) bool { return s == "(v6)" }), " ")
		rules = append(rules, u)
	}
	return rules
}

func lastOf(s []string) string {
	if len(s) == 0 {
		return ""
	}
	return s[len(s)-1]
}

// readUFW reads the UFW rules, numbered: all the IPv4, then all the
// IPv6.
func readUFW(ctx context.Context, r system.Runner) ([]ufwRule, error) {
	res, err := r.Run(ctx, system.Cmd{Name: "ufw", Args: []string{"status", "numbered"}, Env: cLocale})
	if err != nil {
		return nil, fail("Could not read the UFW rules.",
			"Check UFW with \"sudo ufw status numbered\", then run sudo basalith install again.")
	}
	return parseUFW(string(res.Stdout)), nil
}

// ufwKey designates a Basalith rule: "80/tcp" in IPv4 or IPv6.
type ufwKey struct {
	to string
	v6 bool
}

func (k ufwKey) String() string {
	if k.v6 {
		return k.to + " (v6)"
	}
	return k.to
}

// deleteOurs deletes a Basalith rule. The numbers change at each addition
// or deletion (an added IPv4 rule shifts all the IPv6 ones): we reread
// the list just before, and we only delete the rule that, at this number, is
// indeed the expected "basalith" rule. Missing: nothing is deleted.
func deleteOurs(ctx context.Context, r system.Runner, k ufwKey) error {
	rules, err := readUFW(ctx, r)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(descending(rules), func(u ufwRule) bool { return u.is(k.to, k.v6) })
	if i < 0 {
		return nil
	}
	n := strconv.Itoa(rules[i].num)
	if _, err := r.Run(ctx, system.Cmd{Name: "ufw", Args: []string{"--force", "delete", n}}); err != nil {
		return fmt.Errorf("removing UFW rule %s (number %s): %w", k, n, err)
	}
	return nil
}

// staleKeys returns the Basalith rules that keep refuses, from the highest number to the
// lowest.
func staleKeys(rules []ufwRule, keep func(u ufwRule) bool) []ufwKey {
	var out []ufwKey
	for _, u := range descending(slices.Clone(rules)) {
		if u.ours() && !keep(u) {
			out = append(out, ufwKey{u.to, u.v6})
		}
	}
	return out
}

// descending sorts the rules from the highest number to the lowest.
func descending(rules []ufwRule) []ufwRule {
	slices.SortFunc(rules, func(a, b ufwRule) int { return b.num - a.num })
	return rules
}

// UserRule is a user UFW rule on a port that Basalith
// wanted to open, limited (source, interface or destination): Basalith
// keeps it and does not add its own, open to all.
type UserRule struct {
	Port              int
	From, Iface, Dest string
	// UDP: the rule is about the UDP port (ExtraUDPPorts).
	UDP bool
}

func (u UserRule) String() string {
	port := strconv.Itoa(u.Port)
	if u.UDP {
		port += "/udp"
	}
	return fmt.Sprintf("%s: your UFW rule is kept (%s)", port, u.Limits())
}

// Limits says what the rule is limited to: "from 203.0.113.4, on eth0".
func (u UserRule) Limits() string {
	var limits []string
	if u.From != "" && u.From != "Anywhere" {
		limits = append(limits, "from "+u.From)
	}
	if u.Iface != "" {
		limits = append(limits, "on "+u.Iface)
	}
	if u.Dest != "" {
		limits = append(limits, "to "+u.Dest)
	}
	return strings.Join(limits, ", ")
}

// Report says what Apply did: the mode, the ports open to all (by
// Basalith or by a user rule), the limited user rules kept
// instead, and StaleKept when the old
// Basalith rules were kept for lack of known SSH ports (UFW only).
type Report struct {
	Mode  string
	Ports []int
	// UDPPorts: the UDP ports open to all (ExtraUDPPorts).
	UDPPorts  []int
	UserRules []UserRule
	StaleKept bool
	// Denied: the wanted ports that a user DENY or REJECT rule,
	// placed before any opening, refuses in a family (UFW only).
	// They are not in Ports. DeniedUDP: the same for the UDP ports.
	Denied    []int
	DeniedUDP []int
	// Loaded: the new rules are confirmed and stay loaded (nftables), even
	// if a later step (enabling the units) failed.
	Loaded bool
}

// UFWDefaults is the file where UFW says whether it manages IPv6 ("IPV6=no").
const UFWDefaults = "/etc/default/ufw"

// ufwIPv6 says whether UFW manages IPv6: only with "IPV6=yes" in
// UFWDefaults, like ufw. Unreadable file or without the key: yes (the file
// shipped with ufw says "yes"); a refused IPv6 addition then stops
// the install, without cutting anything.
func ufwIPv6(f system.Files) bool {
	data, err := f.Read(UFWDefaults)
	if err != nil {
		return true
	}
	on := true
	// The last "IPV6=" line wins, like for the shell that reads this
	// file; a comment at the end of the line is ignored.
	for _, l := range strings.Split(string(data), "\n") {
		l, _, _ = strings.Cut(l, "#")
		k, v, ok := strings.Cut(strings.TrimSpace(l), "=")
		if ok && strings.TrimSpace(k) == "IPV6" {
			// ufw only manages IPv6 with "yes": "false", "0" or empty, no.
			on = strings.ToLower(strings.Trim(strings.TrimSpace(v), `"' `)) == "yes"
		}
	}
	return on
}

// ufwWanted returns the TCP ports that Basalith wants to open in UFW. Never an SSH
// port: its rule stays the user's, which Basalith does not touch.
func (s Spec) ufwWanted() []int {
	return slices.DeleteFunc(s.OpenPorts(), func(p int) bool { return slices.Contains(s.SSHPorts, p) })
}

// ufwWantedPP returns the TCP ports of ufwWanted, then the UDP ports.
func (s Spec) ufwWantedPP() []PortProto {
	var out []PortProto
	for _, p := range s.ufwWanted() {
		out = append(out, PortProto{p, "tcp"})
	}
	for _, p := range s.UDPPorts() {
		out = append(out, PortProto{p, "udp"})
	}
	return out
}

// anySource is the "everywhere" source of a family, for an addition in
// this family only.
func anySource(v6 bool) string {
	if v6 {
		return "::/0"
	}
	return "0.0.0.0/0"
}

// applyUFW brings UFW back in line, family by family (IPv4, IPv6).
//
//   - If the user has, in one family or the other, an ALLOW or
//     LIMIT rule limited on the port (source, interface or destination), the port
//     is theirs in both families: nothing is added, the old
//     Basalith rules of the port are removed, and the report says so.
//   - Otherwise, a family where the user already opens the port to all is
//     theirs; in the others, the missing Basalith rule is added:
//     "ufw allow N/tcp comment basalith" when no family is the
//     user's (ufw skips a half that is already there), otherwise an addition limited to
//     the family.
//   - Only then, the Basalith rules no longer wanted are deleted one
//     by one, each after a reread (deleteOurs). Never on an SSH
//     port, and none when the SSH ports are only a guess.
//   - Finally, the nftables table of a previous install in nftables mode
//     is removed, with its files.
func applyUFW(ctx context.Context, r system.Runner, f system.Files, s Spec) (Report, error) {
	rep := Report{Mode: "ufw"}
	rules, err := readUFW(ctx, r)
	if err != nil {
		return rep, err
	}
	families := []bool{false}
	if ufwIPv6(f) {
		families = append(families, true)
	}
	var keep []ufwKey
	for _, pp := range s.ufwWantedPP() {
		p, w := pp.Port, pp.String()
		// A limited user rule, in one family or the other:
		// the port is theirs in both. Basalith adds nothing and removes
		// its old rules of the port (missing from keep).
		all := append(userRulesOnPP(rules, pp, false), userRulesOnPP(rules, pp, true)...)
		if i := slices.IndexFunc(all, func(u ufwRule) bool { return !u.openToAll() }); i >= 0 {
			u := all[i]
			rep.UserRules = append(rep.UserRules, UserRule{Port: p, From: u.from, Iface: u.iface, Dest: u.dest, UDP: pp.Proto == "udp"})
			continue
		}
		// Otherwise, a family where the user already opens the port to all is
		// theirs; Basalith fills in the others.
		var missing, owned []bool
		for _, v6 := range families {
			if len(userRulesOnPP(rules, pp, v6)) > 0 {
				owned = append(owned, v6)
				continue
			}
			keep = append(keep, ufwKey{w, v6})
			if !slices.ContainsFunc(rules, func(u ufwRule) bool { return u.is(w, v6) }) {
				missing = append(missing, v6)
			}
		}
		if pp.Proto == "udp" {
			rep.UDPPorts = append(rep.UDPPorts, p)
		} else {
			rep.Ports = append(rep.Ports, p)
		}
		var adds [][]string
		switch {
		case len(missing) == 0:
		case len(owned) == 0:
			adds = [][]string{{"allow", w, "comment", UFWComment}}
		default:
			for _, v6 := range missing {
				adds = append(adds, []string{"allow", "proto", pp.Proto, "from", anySource(v6), "to", "any", "port", strconv.Itoa(p), "comment", UFWComment})
			}
		}
		for _, args := range adds {
			if _, err := r.Run(ctx, system.Cmd{Name: "ufw", Args: args}); err != nil {
				cmd := "ufw " + strings.Join(args, " ")
				return rep, fail(fmt.Sprintf("UFW refused the rule \"%s\".", cmd),
					fmt.Sprintf("Open the port by hand with \"sudo %s\", then run sudo basalith install again.", cmd))
			}
		}
	}
	if rules, err = readUFW(ctx, r); err != nil {
		return rep, err
	}
	rep.Ports = slices.DeleteFunc(rep.Ports, func(p int) bool {
		if deniedFirst(rules, PortProto{p, "tcp"}, families) {
			rep.Denied = append(rep.Denied, p)
			return true
		}
		return false
	})
	rep.UDPPorts = slices.DeleteFunc(rep.UDPPorts, func(p int) bool {
		if deniedFirst(rules, PortProto{p, "udp"}, families) {
			rep.DeniedUDP = append(rep.DeniedUDP, p)
			return true
		}
		return false
	})
	stale := staleKeys(rules, func(u ufwRule) bool {
		return slices.Contains(keep, ufwKey{u.to, u.v6}) || u.onPort(s.SSHPorts)
	})
	if s.SSHGuessed {
		rep.StaleKept = len(stale) > 0
		stale = nil
	}
	for _, k := range stale {
		if err := deleteOurs(ctx, r, k); err != nil {
			return rep, fail(fmt.Sprintf("UFW refused to remove the old Basalith rule %s.", k),
				"Remove it by hand (sudo ufw status numbered, then sudo ufw delete <number>), then run sudo basalith install again.")
		}
	}
	if err := removeNft(ctx, r, f); err != nil {
		return rep, fail("The UFW rules are in place, but the old Basalith nftables table could not be removed.",
			"Run \"sudo nft delete table inet basalith\", then run sudo basalith install again.")
	}
	return rep, nil
}

// userRulesOn returns the user rules that let traffic in on port, in tcp,
// in this family.
func userRulesOn(rules []ufwRule, port int, v6 bool) []ufwRule {
	return userRulesOnPP(rules, PortProto{port, "tcp"}, v6)
}

// userRulesOnPP returns the user rules that let traffic in on the port,
// in this family.
func userRulesOnPP(rules []ufwRule, pp PortProto, v6 bool) []ufwRule {
	var out []ufwRule
	for _, u := range rules {
		if u.v6 == v6 && u.userAllowsPP(pp) {
			out = append(out, u)
		}
	}
	return out
}

// UFWUncovered returns, among the ports that Basalith opens in UFW for s (neither
// SSH nor closed ports), those that no user rule opens in
// one of the families managed by UFW: without the "basalith" rules, UFW would
// close them right away. A limited rule (source, interface) counts: it is the
// user's choice. Read-only.
func UFWUncovered(ctx context.Context, r system.Runner, f system.Files, s Spec) ([]int, error) {
	rules, err := readUFW(ctx, r)
	if err != nil {
		return nil, err
	}
	families := []bool{false}
	if ufwIPv6(f) {
		families = append(families, true)
	}
	var out []int
	for _, p := range s.ufwWanted() {
		for _, v6 := range families {
			if len(userRulesOn(rules, p, v6)) == 0 {
				out = append(out, p)
				break
			}
		}
	}
	return out, nil
}

// PortBlock says whether UFW closes a port over IPv4 (UFWPortClosed).
type PortBlock struct {
	Closed bool
	// DeniedFirst: a user refusal (DENY, REJECT) comes before
	// any opening; an "allow" rule added at the end changes nothing.
	DeniedFirst bool
	// Limited: the user rule that opens the port, but only to
	// a source, an interface or a destination; Basalith then does not
	// add its own (applyUFW). Nil with DeniedFirst.
	Limited *UserRule
}

// UFWPortClosed says, without changing anything, whether UFW is active and closes port to a
// part of the Internet over IPv4: inbound policy that refuses, and no
// ALLOW or LIMIT rule open to all on the port, or a user refusal
// placed before. UFW missing or inactive, or inbound policy unknown: nothing
// is said closed (the real test will decide).
func UFWPortClosed(ctx context.Context, r system.Runner, f system.Files, port int) (PortBlock, error) {
	mode, err := Mode(ctx, r)
	if err != nil || mode != "ufw" {
		return PortBlock{}, err
	}
	if denies, known := ufwInputDenies(ctx, r, f); !known || !denies {
		return PortBlock{}, nil
	}
	rules, err := readUFW(ctx, r)
	if err != nil {
		return PortBlock{}, err
	}
	if deniedFirst(rules, PortProto{port, "tcp"}, []bool{false}) {
		return PortBlock{Closed: true, DeniedFirst: true}, nil
	}
	var limited *UserRule
	for _, u := range rules {
		if u.v6 || !(u.userAllows(port) || (u.ours() && u.onPort([]int{port}))) {
			continue
		}
		if u.openToAll() {
			return PortBlock{}, nil
		}
		if limited == nil {
			limited = &UserRule{Port: port, From: u.from, Iface: u.iface, Dest: u.dest}
		}
	}
	return PortBlock{Closed: true, Limited: limited}, nil
}

// ufwDefault reads the inbound policy in "Default: deny (incoming), ...".
var ufwDefault = regexp.MustCompile(`(?m)^Default:\s*(\w+) \(incoming\)`)

// ufwInputDenies says whether the UFW inbound policy refuses what no
// rule opens. It is read in "ufw status verbose", otherwise in
// DEFAULT_INPUT_POLICY of UFWDefaults. known false: neither
// donne.
func ufwInputDenies(ctx context.Context, r system.Runner, f system.Files) (denies, known bool) {
	if res, err := r.Run(ctx, system.Cmd{Name: "ufw", Args: []string{"status", "verbose"}, Env: cLocale}); err == nil {
		if m := ufwDefault.FindSubmatch(res.Stdout); m != nil {
			switch strings.ToLower(string(m[1])) {
			case "allow":
				return false, true
			case "deny", "reject":
				return true, true
			}
		}
	}
	data, err := f.Read(UFWDefaults)
	if err != nil {
		return false, false
	}
	policy := ""
	for _, l := range strings.Split(string(data), "\n") {
		l, _, _ = strings.Cut(l, "#")
		k, v, ok := strings.Cut(strings.TrimSpace(l), "=")
		if ok && strings.TrimSpace(k) == "DEFAULT_INPUT_POLICY" {
			policy = strings.ToUpper(strings.Trim(strings.TrimSpace(v), `"' `))
		}
	}
	switch policy {
	case "ACCEPT":
		return false, true
	case "DROP", "REJECT":
		return true, true
	}
	return false, false
}

// SSHScope says where UFW lets SSH in (UFWSSHScope).
type SSHScope struct {
	// Public: UFW is inactive, or an IPv4 rule opens SSH without a limit
	// on interface or destination (a source limit leaves the public
	// address valid, from that source).
	Public bool
	// Iface, Dest: the first rule limited to an interface
	// ("22 on tailscale0") or to a destination address, otherwise empty.
	Iface, Dest string
}

// UFWSSHScope reads, without changing anything, the user UFW rules on the
// SSH ports (or the OpenSSH profile, port 22).
func UFWSSHScope(ctx context.Context, r system.Runner, ports []int) (SSHScope, error) {
	mode, err := Mode(ctx, r)
	if err != nil {
		return SSHScope{}, err
	}
	if mode != "ufw" {
		return SSHScope{Public: true}, nil
	}
	rules, err := readUFW(ctx, r)
	if err != nil {
		return SSHScope{}, err
	}
	var sc SSHScope
	for _, u := range rules {
		if !u.allowsSSH(ports) {
			continue
		}
		switch {
		case u.iface == "" && u.dest == "":
			if !u.v6 {
				sc.Public = true
			}
		case sc.Iface == "" && sc.Dest == "":
			sc.Iface, sc.Dest = u.iface, u.dest
		}
	}
	return sc, nil
}

// allowsSSH says whether the rule lets traffic in on one of the SSH ports, by its
// number, by the OpenSSH profile (port 22) or on all ports.
func (u ufwRule) allowsSSH(ports []int) bool {
	if !strings.HasPrefix(u.action, "ALLOW") && !strings.HasPrefix(u.action, "LIMIT") ||
		strings.HasSuffix(u.action, " OUT") || strings.HasSuffix(u.action, " FWD") {
		return false
	}
	switch u.to {
	case "OpenSSH":
		return slices.Contains(ports, 22)
	case "Anywhere":
		// All ports ("ufw allow in on tailscale0"): SSH included.
		return true
	}
	return u.onPort(ports)
}

// UFWAllowed reads, without changing anything, the ports that a UFW rule
// lets in (ALLOW or LIMIT, inbound, any source or interface, either
// family), and among them those of a Basalith rule. A rule "N" without
// protocol covers tcp and udp; profiles, ranges and lists are skipped.
// Sorted by port then protocol, without duplicates.
func UFWAllowed(ctx context.Context, r system.Runner) (allowed, basalith []PortProto, err error) {
	rules, err := readUFW(ctx, r)
	if err != nil {
		return nil, nil, err
	}
	allowed, basalith = ufwAllowed(rules)
	return allowed, basalith, nil
}

func ufwAllowed(rules []ufwRule) (allowed, basalith []PortProto) {
	add := func(list []PortProto, pp PortProto) []PortProto {
		if slices.Contains(list, pp) {
			return list
		}
		return append(list, pp)
	}
	for _, u := range rules {
		for _, proto := range []string{"tcp", "udp"} {
			n, ok := protoPort(u.to, proto)
			if !ok {
				continue
			}
			pp := PortProto{n, proto}
			switch {
			case u.ours():
				allowed, basalith = add(allowed, pp), add(basalith, pp)
			case u.userAllowsPP(pp):
				allowed = add(allowed, pp)
			}
		}
	}
	byPort := func(a, b PortProto) int {
		if a.Port != b.Port {
			return a.Port - b.Port
		}
		return strings.Compare(a.Proto, b.Proto)
	}
	slices.SortFunc(allowed, byPort)
	slices.SortFunc(basalith, byPort)
	return allowed, basalith
}

// UFWDefaultIncoming reads the inbound policy in "ufw status verbose":
// "allow", "deny" or "reject"; empty if the output does not say. The
// error is the runner's.
func UFWDefaultIncoming(ctx context.Context, r system.Runner) (string, error) {
	res, err := r.Run(ctx, system.Cmd{Name: "ufw", Args: []string{"status", "verbose"}, Env: cLocale})
	if err != nil {
		return "", fail("Could not read UFW's default policy.",
			"Check UFW with \"sudo ufw status verbose\".")
	}
	if m := ufwDefault.FindSubmatch(res.Stdout); m != nil {
		return strings.ToLower(string(m[1])), nil
	}
	return "", nil
}
