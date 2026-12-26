// Package modules names the components that Basalith can install or leave to
// the user, and carries the texts that the TUI, "module list" and the
// step details display: they exist only here.
package modules

import (
	"fmt"
	"strings"
)

// Name is the name of a module, as typed on the command line. The
// names are in English and name the basalith.conf keys (Key).
type Name string

const (
	Certificate Name = "certificate"
	Firewall    Name = "firewall"
	Protection  Name = "protection"
	Backups     Name = "backups"
	Console     Name = "console"
	Alerts      Name = "alerts"
	Updates     Name = "updates"
	Cache       Name = "cache"
)

// DefaultUpdatesHour is the default slot of the updates module (HH:MM,
// server local time).
const DefaultUpdatesHour = "04:00"

// All gives the modules in display order.
func All() []Name {
	return []Name{Certificate, Firewall, Protection, Backups, Cache, Console, Alerts, Updates}
}

func names() string {
	var out []string
	for _, n := range All() {
		out = append(out, string(n))
	}
	return strings.Join(out, ", ")
}

// Parse recognizes a module name.
func Parse(s string) (Name, error) {
	for _, n := range All() {
		if string(n) == s {
			return n, nil
		}
	}
	return "", fmt.Errorf("unknown module: %s (modules: %s)", s, names())
}

// Key is the basalith.conf key that carries the state of the module, drawn
// from its name.
func (n Name) Key() string {
	return "BASALITH_MODULE_" + strings.ToUpper(strings.ReplaceAll(string(n), "-", "_"))
}

// Set says which modules are active.
type Set map[Name]bool

// Defaults: everything is active except alerts, which need a channel, and the
// cache, which is opt-in; the automatic security updates included (the owner's
// choice).
func Defaults() Set {
	s := Set{}
	for _, n := range All() {
		s[n] = n != Alerts && n != Cache
	}
	return s
}

// On says whether the module is active.
func (s Set) On(n Name) bool { return s[n] }

// Off lists the disabled modules, in the order of All.
func (s Set) Off() []Name {
	var out []Name
	for _, n := range All() {
		if !s[n] {
			out = append(out, n)
		}
	}
	return out
}

// Info describes a module in plain language.
type Info struct {
	Name Name
	// Title is the displayed name.
	Title string
	// WhenOn says what Basalith does when the module is active.
	WhenOn string
	// WhenOff says what happens when it is disabled.
	WhenOff string
	// UserMustDo says what the user takes care of when it is disabled.
	UserMustDo string
}

// NothingToDo is the UserMustDo of a module whose disabling asks
// nothing of the user.
const NothingToDo = "nothing"

// Describe gives the texts of a module, with the default slot of the
// module updates.
func Describe(n Name) Info { return DescribeAt(n, DefaultUpdatesHour) }

// DescribeAt gives the texts of a module; hour is the slot of the
// updates module (empty: the default one), no effect on the others.
func DescribeAt(n Name, hour string) Info {
	if hour == "" {
		hour = DefaultUpdatesHour
	}
	i := Info{Name: n}
	switch n {
	case Certificate:
		i.Title = "Certificate"
		i.WhenOn = "Let's Encrypt on port 80, renewed twice a day"
		i.WhenOff = "Basalith uses the certificate you provide"
		i.UserMustDo = "get and renew the domain's certificate yourself (for example with certbot), and add basalith cert reload to its renewal"
	case Firewall:
		i.Title = "Firewall"
		i.WhenOn = "Basalith rules: SSH, the pooler, Tailscale, and the ports of the list"
		i.WhenOff = "Basalith does not touch any firewall rule"
		i.UserMustDo = "open the pooler port and SSH yourself in your firewall or your hosting provider's"
	case Protection:
		i.Title = "Protection"
		i.WhenOn = "fail2ban on the pooler and the cache"
		i.WhenOff = "the pooler and the cache are not protected against repeated password attempts"
		i.UserMustDo = NothingToDo
	case Backups:
		i.Title = "Backups"
		i.WhenOn = "every night around 3:00"
		i.WhenOff = "no automatic backup"
		i.UserMustDo = "back up your databases yourself, if you want to"
	case Cache:
		i.Title = "Cache"
		i.WhenOn = "a shared Valkey cache, one user per database, over TLS"
		i.WhenOff = "no cache"
		i.UserMustDo = NothingToDo
	case Console:
		i.Title = "Console"
		i.WhenOn = "web interface, locally or over Tailscale"
		i.WhenOff = "no web interface"
		i.UserMustDo = NothingToDo
	case Alerts:
		i.Title = "Alerts"
		i.WhenOn = "Telegram or Discord"
		i.WhenOff = "no message when there is a problem"
		i.UserMustDo = NothingToDo
	case Updates:
		i.Title = "Automatic security updates"
		i.WhenOn = "installs Basalith security updates by itself every night at " + hour + "; never restarts the server unless you allow it"
		i.WhenOff = "only notifies you"
		i.UserMustDo = "run sudo basalith upgrade when Basalith reports it"
	}
	return i
}
