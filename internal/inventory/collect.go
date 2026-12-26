package inventory

import (
	"context"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/ports"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

// cmdTimeout caps each command of the inventory.
const cmdTimeout = 10 * time.Second

// Collect takes the inventory. It never returns an error: a read that
// fails leaves a code in the part concerned, and the rest is filled in.
func Collect(ctx context.Context, d Deps) Snapshot {
	now := time.Now
	if d.Now != nil {
		now = d.Now
	}
	m := d.Masker
	if m == nil {
		m = system.NewMasker(Secrets(d.Config))
	}
	start := now()
	s := Snapshot{At: start, Version: d.Version, Logs: map[string]Log{}}

	var results []hostcheck.Result
	if d.Health != nil {
		results = d.Health(ctx)
	}
	s.Checks = checks(results, m)
	s.Modules = moduleList(d)
	s.Services = collectServices(ctx, d, m, s.Logs)
	s.Config = configGroups(ctx, d, results, m)
	s.Ports = portLists(ctx, d, m)
	if d.Upgrade != nil {
		s.Upgrade = d.Upgrade()
	}
	s.DurationMs = now().Sub(start).Milliseconds()
	return s
}

// Secrets lists the secret values of basalith.conf, DSN passwords
// included, for the masker.
func Secrets(c config.Config) []string {
	out := []string{
		c.AdminDSN, c.AuthPassword, c.ExplorerPassword, c.PoolerAdminDSN,
		c.PostgresPassword, c.PoolerAdminPassword, c.ValkeyAdminPassword, c.S3.AccessKey, c.S3.SecretKey,
	}
	for _, dsn := range []string{c.AdminDSN, c.PoolerAdminDSN} {
		if u, err := url.Parse(dsn); err == nil && u.User != nil {
			if p, ok := u.User.Password(); ok {
				out = append(out, p)
			}
		}
	}
	return out
}

func checks(results []hostcheck.Result, m *system.Masker) []Check {
	out := make([]Check, 0, len(results))
	for _, r := range results {
		st := "skipped"
		switch r.Status {
		case hostcheck.OK:
			st = "ok"
		case hostcheck.Failed:
			st = "failed"
		}
		out = append(out, Check{
			ID: r.ID, Title: r.Title, Status: st, Blocking: r.Blocking,
			Detail: m.Mask(r.Detail), Fix: m.Mask(r.Fix),
		})
	}
	return out
}

func moduleList(d Deps) []Module {
	var channels []string
	var viewErr string
	if d.ModuleSet.On(modules.Alerts) && d.View != nil {
		if v, err := d.View(); err == nil {
			channels = v.AlertChannels
		} else {
			viewErr = ErrModulesUnreadable
		}
	}
	out := make([]Module, 0, len(modules.All()))
	for _, n := range modules.All() {
		info := modules.DescribeAt(n, d.Config.UpdatesHour)
		md := Module{
			Name: string(n), On: d.ModuleSet.On(n), Title: info.Title,
			WhenOn: info.WhenOn, WhenOff: info.WhenOff, UserMustDo: info.UserMustDo,
			Units: nonNil(units.ModuleUnits(n)), Channels: []string{},
		}
		if md.UserMustDo == modules.NothingToDo {
			md.UserMustDo = ""
		}
		if n == modules.Alerts && md.On {
			md.Channels = nonNil(channels)
			md.Error = viewErr
		}
		out = append(out, md)
	}
	return out
}

// portLists reads the port lists after Health: the production Deps.Ports
// returns the reading doctor's "ports" check has just made. The error text
// is never kept (it may quote a command's output).
func portLists(ctx context.Context, d Deps, m *system.Masker) *Ports {
	if d.Ports == nil {
		return nil
	}
	v, err := d.Ports(ctx)
	if err != nil {
		return nil
	}
	conv := func(es []ports.Entry) []Port {
		out := make([]Port, 0, len(es))
		for _, e := range es {
			out = append(out, Port{
				Port: e.Port, Proto: e.Proto, Program: truncate(m.Mask(e.Program)),
				Origin: string(e.Origin), Command: e.Command,
			})
		}
		return out
	}
	return &Ports{Mode: v.Mode, Open: conv(v.Open), Docker: conv(v.Docker), Blocked: conv(v.Blocked), Note: v.Note, NoteCommand: v.NoteCommand}
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// truncate returns s as valid UTF-8, cut to at most MaxLineBytes without cutting
// a character. Always after masking: a cut in the middle of a secret
// would let it escape the mask.
func truncate(s string) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	if len(s) <= MaxLineBytes {
		return s
	}
	cut := MaxLineBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
