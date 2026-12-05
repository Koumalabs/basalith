package inventory

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

// pgTimeout caps the reading of the Postgres settings.
const pgTimeout = 2 * time.Second

// httpPort serves Let's Encrypt's HTTP-01 challenge (certificate module).
const httpPort = 80

func mono(label, value string) Row  { return Row{Label: label, Value: value, Mono: true} }
func plain(label, value string) Row { return Row{Label: label, Value: value} }

// secret returns a row that only says whether the value exists.
func secret(label string, set bool, yes, no string) Row {
	v := no
	if set {
		v = yes
	}
	return Row{Label: label, Value: v, Secret: true}
}

func orNone(v, none string) string {
	if v == "" {
		return none
	}
	return v
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// servedCert: the certificate end date read by doctor's "tls" check,
// at its handshake with the pooler (nil: unknown).
func servedCert(results []hostcheck.Result) *time.Time {
	for _, r := range results {
		if r.ID == "tls" && !r.CertNotAfter.IsZero() {
			t := r.CertNotAfter
			return &t
		}
	}
	return nil
}

// configGroups formats the displayed configuration (spec § 5.4).
// results is used for the SSH rules doctor found and for the certificate
// date (servedCert).
func configGroups(ctx context.Context, d Deps, results []hostcheck.Result, m *system.Masker) []Group {
	c := d.Config
	s := c.Settings.WithDefaultPorts()
	set := d.ModuleSet

	server := Group{ID: "server", Title: "Server", Rows: []Row{
		mono("Basalith version", d.Version),
		mono("Public address", s.PublicHost),
	}}
	if c.VercelRegion != "" {
		v := c.VercelRegion
		if city, ok := config.VercelRegions[v]; ok {
			v += " (" + city + ")"
		}
		server.Rows = append(server.Rows, mono("Vercel region", v))
	}

	mode, notAfter := d.CertMode, servedCert(results)
	if notAfter == nil && mode != "none" && d.CertProbe != nil {
		notAfter = d.CertProbe(ctx)
	}

	pooler := Group{ID: "pooler", Title: "Pooler", Rows: []Row{
		mono("Port", strconv.Itoa(s.PoolerPort)),
		plain("TLS", certMode(mode)),
		plain("Mode", "transaction; migrations in session through the <project>"+engine.MigrateSuffix+" alias"),
		secret("Authentication password", c.AuthPassword != "", "set", "missing"),
	}}

	console := Group{ID: "console", Title: "Console", Rows: []Row{
		mono("Listening on", strings.Join(c.ConsoleListen, ", ")),
		mono("Port", strconv.Itoa(s.ConsolePort)),
		plain("Tailscale access", yesNo(s.Tailscale)),
		mono("Accepted hosts", orNone(strings.Join(c.ConsoleHosts, ", "), "none")),
		mono("Administrator email", orNone(s.AdminEmail, "none")),
	}}

	s3 := "no"
	if c.S3.Enabled() {
		s3 = c.S3.Endpoint + " · " + c.S3.Bucket
	}
	backups := Group{ID: "backups", Title: "Backups", Rows: []Row{
		mono("Folder", c.BackupDir),
		plain("Retention", strconv.Itoa(c.BackupRetentionDays)+" days"),
		mono("Time", units.BackupOnCalendarTime),
		mono("S3 copy", s3),
		secret("S3 keys", c.S3.AccessKey != "" || c.S3.SecretKey != "", "set", "missing"),
	}}

	var certErr string
	end := "unreadable"
	switch {
	case notAfter != nil:
		end = notAfter.UTC().Format("2006-01-02")
	case mode == "none":
		end = "no certificate"
	default:
		certErr = ErrCertUnreadable
	}
	cert := Group{ID: "certificate", Title: "Certificate", Error: certErr, Rows: []Row{
		plain("Mode", certMode(mode)),
		mono("ACME email", orNone(s.ACMEEmail, "none")),
		mono("End date", end),
	}}

	groups := []Group{
		server,
		postgresGroup(ctx, d, s),
		pooler,
		console,
		backups,
		firewallGroup(s, set, results, m),
		cert,
	}
	// Defense in depth: no displayed value escapes the masker
	// (an S3 endpoint with credentials, for example).
	for gi := range groups {
		for ri, r := range groups[gi].Rows {
			if !r.Secret {
				groups[gi].Rows[ri].Value = m.Mask(r.Value)
			}
		}
	}
	return groups
}

func certMode(mode string) string {
	switch mode {
	case "letsencrypt":
		return "Let's Encrypt"
	case "provided":
		return "provided"
	case "selfsigned":
		return "Self-signed"
	case "none":
		return "none"
	case "":
		return "unknown"
	}
	return mode
}

// postgresGroup reads the settings through d.PG; if it fails, the group carries
// postgres_unreachable and keeps what comes from basalith.conf.
func postgresGroup(ctx context.Context, d Deps, s config.Settings) Group {
	g := Group{ID: "postgres", Title: "Postgres"}
	port := mono("Port", strconv.Itoa(s.PostgresPort))
	locale := mono("Locale ICU", d.Config.ICULocale)
	var vals map[string]string
	var err error = errNoPG
	if d.PG != nil {
		cctx, cancel := context.WithTimeout(ctx, pgTimeout)
		vals, err = d.PG(cctx)
		cancel()
	}
	if err != nil {
		g.Error = ErrPostgresUnreachable
		g.Rows = []Row{port, locale}
		return g
	}
	stat := "inactive"
	if vals[PGStatStatements] == "on" {
		stat = "active"
	}
	g.Rows = []Row{
		mono("Version", vals[PGServerVersion]),
		port,
		mono("max_connections", vals[PGMaxConnections]),
		mono("shared_buffers", vals[PGSharedBuffers]),
		mono("effective_cache_size", vals[PGEffectiveCacheSize]),
		locale,
		plain("pg_stat_statements", stat),
	}
	return g
}

var errNoPG = errors.New("Postgres reading not provided")

// firewallGroup: the ports Basalith opens (the pooler, 80 with the
// certificate module, the list), and what doctor found.
func firewallGroup(s config.Settings, set modules.Set, results []hostcheck.Result, m *system.Masker) Group {
	g := Group{ID: "firewall", Title: "Firewall"}
	extra := "none"
	if len(s.ExtraPorts) > 0 {
		extra = firewall.JoinPorts(s.ExtraPorts)
	}
	open := "managed outside Basalith"
	if set.On(modules.Firewall) {
		seen := map[int]bool{}
		var ports []int
		add := func(p int) {
			if !seen[p] {
				seen[p] = true
				ports = append(ports, p)
			}
		}
		add(s.PoolerPort)
		if set.On(modules.Certificate) {
			add(httpPort)
		}
		for _, p := range s.ExtraPorts {
			add(p)
		}
		sort.Ints(ports)
		open = firewall.JoinPorts(ports)
	}
	ssh := "not checked"
	for _, r := range results {
		if r.ID == "firewall" && r.Detail != "" {
			ssh = truncate(m.Mask(r.Detail))
		}
	}
	g.Rows = []Row{
		mono("Open ports", open),
		mono("Extra ports", extra),
		plain("SSH rules found", ssh),
	}
	return g
}
