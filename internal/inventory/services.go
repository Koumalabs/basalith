package inventory

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/basalith/basalith/internal/cachesetup"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

// showProps: the properties read, in one command for all the units.
const showProps = "Id,LoadState,ActiveState,SubState,NRestarts,ActiveEnterTimestamp,ExecMainExitTimestamp,Result,NextElapseUSecRealtime,LastTriggerUSec"

// cmdEnv: English output, dates from systemd in UTC (the
// time zone abbreviation of another zone cannot be read back reliably).
var cmdEnv = []string{"LC_ALL=C", "LANG=C", "LANGUAGE=C", "TZ=UTC"}

// Containers: the tracked containers of the active modules, in display
// order; Valkey only with the cache module.
func Containers(set modules.Set) []string {
	names := []string{pgsetup.Container, poolersetup.Container}
	if set.On(modules.Cache) {
		names = append(names, cachesetup.Container)
	}
	return names
}

// Units: the tracked units, in display order (units.Names, which
// carries the inventory's).
func Units() []string { return units.Names() }

func moduleOf(unit string) (modules.Name, bool) {
	for _, n := range modules.All() {
		if slices.Contains(units.ModuleUnits(n), unit) {
			return n, true
		}
	}
	return "", false
}

// usesUFW: the firewall goes through UFW. Read only when the firewall
// unit is missing; an unreadable UFW counts as "no" (unit missing).
func usesUFW(ctx context.Context, r system.Runner) bool {
	cctx, cancel := context.WithTimeout(ctx, cmdTimeout)
	defer cancel()
	mode, err := firewall.Mode(cctx, r)
	return err == nil && mode == "ufw"
}

func run(ctx context.Context, r system.Runner, name string, args ...string) (system.Result, error) {
	cctx, cancel := context.WithTimeout(ctx, cmdTimeout)
	defer cancel()
	return r.Run(cctx, system.Cmd{Name: name, Args: args, Env: cmdEnv})
}

// collectServices returns the containers then the units, and fills logs for
// each of those that are present (or whose log is unreadable).
func collectServices(ctx context.Context, d Deps, m *system.Masker, logs map[string]Log) []Service {
	out := containers(ctx, d.Runner, d.ModuleSet, m, logs)
	return append(out, unitServices(ctx, d, m, logs)...)
}

func containers(ctx context.Context, r system.Runner, set modules.Set, m *system.Masker, logs map[string]Log) []Service {
	names := Containers(set)
	args := append([]string{"inspect", "-f", "{{.Name}} {{.State.Status}} {{.RestartCount}} {{.State.StartedAt}}"}, names...)
	res, err := run(ctx, r, "docker", args...)
	found := map[string][]string{}
	for _, line := range strings.Split(string(res.Stdout), "\n") {
		f := strings.Fields(line)
		if len(f) >= 4 {
			found[strings.TrimPrefix(f[0], "/")] = f[1:]
		}
	}
	// docker inspect also fails when a single container is missing: it then
	// writes the others, and "No such object" for that one.
	missing := ErrAbsent
	var ee *system.ExitError
	if err != nil && !(errors.As(err, &ee) && strings.Contains(ee.Stderr, "No such")) {
		missing = ErrDockerUnreachable
	}

	out := make([]Service, 0, len(names))
	for _, n := range names {
		s := Service{ID: n, Label: units.Label(n), Kind: "container"}
		if n == cachesetup.Container {
			s.Module = string(modules.Cache)
		}
		f, ok := found[n]
		if !ok {
			s.Error = missing
			if missing == ErrDockerUnreachable {
				logs[n] = Log{Lines: []LogLine{}, Filtered: true, Error: ErrDockerUnreachable}
			}
			out = append(out, s)
			continue
		}
		s.Present = true
		s.Active = f[0]
		s.Restarts, _ = strconv.Atoi(f[1])
		if s.Active == "running" {
			if t, err := time.Parse(time.RFC3339Nano, f[2]); err == nil {
				s.Since = &t
			}
		}
		logs[n] = containerLog(ctx, r, m, n)
		out = append(out, s)
	}
	return out
}

func unitServices(ctx context.Context, d Deps, m *system.Masker, logs map[string]Log) []Service {
	all := Units()
	var query []string
	for _, u := range all {
		if n, ok := moduleOf(u); !ok || d.ModuleSet.On(n) {
			query = append(query, u)
		}
	}
	// nftables.service is read, not listed: it tells whether the unit that
	// runs after it is waiting or stopped.
	if slices.Contains(query, firewall.NftablesUnitName) {
		query = append(query, nftablesService)
	}
	props, err := showUnits(ctx, d.Runner, query)
	// UFW is read at most once per collection, and only when a firewall
	// unit is missing.
	ufw := sync.OnceValue(func() bool { return usesUFW(ctx, d.Runner) })

	out := make([]Service, 0, len(all))
	for _, u := range all {
		s := Service{ID: u, Label: units.Label(u), Kind: "service"}
		if strings.HasSuffix(u, ".timer") {
			s.Kind = "timer"
		}
		n, inModule := moduleOf(u)
		if inModule {
			s.Module = string(n)
			if !d.ModuleSet.On(n) {
				// Disabled with its module: no unit, no log.
				out = append(out, s)
				continue
			}
		}
		p := props[u]
		switch {
		case err != nil:
			s.Error = ErrSystemdUnreadable
		case p == nil || p["LoadState"] == "not-found":
			if slices.Contains(firewall.UnitNames(), u) && ufw() {
				s.Note = NoteUFW
			} else {
				s.Error = ErrAbsent
			}
		default:
			fillUnit(&s, p, props)
			if u == firewall.NftablesUnitName && s.Active == "inactive" && !running(props[nftablesService]) {
				s.Note = NoteNftables
			}
			logs[u] = unitLog(ctx, d.Runner, m, u)
		}
		out = append(out, s)
	}
	return out
}

// nftablesService: the host's nftables unit, after which
// basalith-firewall-nftables.service runs.
const nftablesService = "nftables.service"

// running: the unit is loaded and active (or starting).
func running(p map[string]string) bool {
	if p == nil || p["LoadState"] != "loaded" {
		return false
	}
	switch p["ActiveState"] {
	case "active", "activating", "reloading":
		return true
	}
	return false
}

func fillUnit(s *Service, p map[string]string, props map[string]map[string]string) {
	s.Present = true
	s.Active = p["ActiveState"]
	s.Sub = p["SubState"]
	s.Restarts, _ = strconv.Atoi(p["NRestarts"])
	if s.Active == "active" {
		s.Since = parseSystemdTime(p["ActiveEnterTimestamp"])
	}
	last := p
	if s.Kind == "timer" {
		s.NextRun = parseSystemdTime(p["NextElapseUSecRealtime"])
		// The last run of a timer is that of its service.
		last = props[strings.TrimSuffix(s.ID, ".timer")+".service"]
	}
	if last != nil {
		s.LastRun = parseSystemdTime(last["ExecMainExitTimestamp"])
		// Result is "success" even for a service that never ran: it only
		// counts if an execution ended.
		if s.LastRun != nil {
			s.LastResult = last["Result"]
		}
	}
	if s.Kind == "timer" && s.LastRun == nil {
		s.LastRun = parseSystemdTime(p["LastTriggerUSec"])
	}
}

// showUnits reads the properties of the units: Id → property → value.
// systemctl separates the units with an empty line without guaranteeing the order of
// properties inside a block: we split on blocks, then index by Id.
func showUnits(ctx context.Context, r system.Runner, names []string) (map[string]map[string]string, error) {
	out := map[string]map[string]string{}
	if len(names) == 0 {
		return out, nil
	}
	res, err := run(ctx, r, "systemctl", append([]string{"show", "-p", showProps}, names...)...)
	if err != nil {
		return nil, err
	}
	block := map[string]string{}
	flush := func() {
		if id := block["Id"]; id != "" {
			out[id] = block
		}
		block = map[string]string{}
	}
	for _, line := range strings.Split(string(res.Stdout), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			flush()
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			block[k] = v
		}
	}
	flush()
	return out, nil
}

// parseSystemdTime reads a date from "systemctl show" ("Sat 2026-11-14
// 03:00:00 UTC", TZ=UTC) or a number of microseconds since 1970; nil if
// it is empty or unreadable.
func parseSystemdTime(v string) *time.Time {
	v = strings.TrimSpace(v)
	if v == "" || v == "n/a" || v == "0" || v == "infinity" {
		return nil
	}
	for _, layout := range []string{"Mon 2006-01-02 15:04:05 MST", "Mon 2006-01-02 15:04:05.000000 MST"} {
		if t, err := time.Parse(layout, v); err == nil {
			return &t
		}
	}
	if us, err := strconv.ParseInt(v, 10, 64); err == nil && us > 0 {
		t := time.UnixMicro(us).UTC()
		return &t
	}
	return nil
}

// unitLog reads the last lines of a unit's log, masked.
func unitLog(ctx context.Context, r system.Runner, m *system.Masker, unit string) Log {
	res, err := run(ctx, r, "journalctl", "-u", unit, "-n", strconv.Itoa(MaxLines), "--output=short-iso", "--no-pager")
	if err != nil {
		return Log{Lines: []LogLine{}, Error: ErrJournalUnreadable}
	}
	lines := []LogLine{}
	for _, raw := range strings.Split(string(res.Stdout), "\n") {
		if strings.TrimSpace(raw) == "" || strings.HasPrefix(raw, "-- ") {
			continue // "-- No entries --", "-- Boot … --"
		}
		at, text, _ := strings.Cut(raw, " ")
		lines = append(lines, LogLine{At: at, Text: truncate(m.Mask(text))})
	}
	return Log{Lines: lastN(lines)}
}

// containerLog reads the last lines of a container (output and error,
// put back in order), masked and filtered like a database log.
func containerLog(ctx context.Context, r system.Runner, m *system.Masker, name string) Log {
	res, err := run(ctx, r, "docker", "logs", "--tail", strconv.Itoa(MaxLines), "--timestamps", name)
	if err != nil {
		return Log{Lines: []LogLine{}, Filtered: true, Error: ErrJournalUnreadable}
	}
	type stamped struct {
		t    time.Time
		line LogLine
	}
	var all []stamped
	for _, stream := range [][]byte{res.Stdout, res.Stderr} {
		for _, raw := range strings.Split(string(stream), "\n") {
			if strings.TrimSpace(raw) == "" {
				continue
			}
			at, text, _ := strings.Cut(raw, " ")
			text, keep := m.MaskDBLog(text)
			if !keep {
				continue
			}
			t, _ := time.Parse(time.RFC3339Nano, at)
			all = append(all, stamped{t, LogLine{At: at, Text: truncate(text)}})
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].t.Before(all[j].t) })
	lines := make([]LogLine, 0, len(all))
	for _, s := range all {
		lines = append(lines, s.line)
	}
	return Log{Lines: lastN(lines), Filtered: true}
}

func lastN(lines []LogLine) []LogLine {
	if len(lines) > MaxLines {
		return lines[len(lines)-MaxLines:]
	}
	return lines
}
