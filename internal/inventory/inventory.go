// Package inventory takes the server inventory that the console shows on its
// "Server" page: doctor checks, modules, state of the units and
// containers, their logs, and the configuration without secrets. The inventory is
// taken as root by "basalith inventory" and written to units.InventoryPath
// (0640 root:basalith); the console reads it without ever running anything.
//
// Any text coming from the machine (check detail and fix,
// log lines) goes through the masker before entering the inventory:
// the file already holds no secret.
package inventory

import (
	"context"
	"time"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/ports"
	"github.com/basalith/basalith/internal/system"
)

// Phases of Upgrade.
const (
	// UpgradeRunning: a command that changes the server holds the common lock.
	UpgradeRunning     = "running"
	UpgradeInterrupted = "interrupted" // an update was cut in the middle
	UpgradeUnknown     = "unknown"     // the state of the updates is unreadable
)

// Upgrade is what only root can read of an update: the console offers none
// while it is there.
type Upgrade struct {
	Phase string `json:"phase"`
}

// Snapshot is the complete inventory. All slices are emitted as "[]",
// never "null".
type Snapshot struct {
	At         time.Time `json:"at"`
	Version    string    `json:"version"`
	DurationMs int64     `json:"durationMs"`
	Checks     []Check   `json:"checks"`
	Modules    []Module  `json:"modules"`
	Services   []Service `json:"services"`
	Config     []Group   `json:"config"`
	// Ports: the Ports page; nil (JSON null) when they could not be read.
	Ports *Ports `json:"ports"`
	// Upgrade: the update in progress or cut on this server; nil: none (or
	// written by a version that does not say it).
	Upgrade *Upgrade `json:"upgrade,omitempty"`
	// Logs: key = Service.ID; nothing for a missing or disabled service.
	Logs map[string]Log `json:"logs"`
}

// Check is a doctor check. Status is ok, failed or skipped
// (a pending check is returned as skipped).
type Check struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Status   string `json:"status"`
	Detail   string `json:"detail"`
	Fix      string `json:"fix"`
	Blocking bool   `json:"blocking"`
}

// Module describes a module and its texts. UserMustDo is empty when
// turning it off asks for nothing (modules.NothingToDo). Channels: names of the
// alert channels, only for the active alerts module.
type Module struct {
	Name       string   `json:"name"`
	On         bool     `json:"on"`
	Title      string   `json:"title"`
	WhenOn     string   `json:"whenOn"`
	WhenOff    string   `json:"whenOff"`
	UserMustDo string   `json:"userMustDo"`
	Units      []string `json:"units"`
	Channels   []string `json:"channels"`
	// Error: modules_unreadable if modules.json could not be read (unknown
	// alert channels).
	Error string `json:"error,omitempty"`
}

// Service is a systemd unit or a container. Kind is service, timer
// or container; Module is empty for the core. Present is false for a
// unit of a disabled module (Error empty) or missing from the machine (Error
// "missing"). For a timer, LastRun and LastResult are those of its
// service.
type Service struct {
	ID         string     `json:"id"`
	Label      string     `json:"label"`
	Kind       string     `json:"kind"`
	Module     string     `json:"module"`
	Present    bool       `json:"present"`
	Active     string     `json:"active"`
	Sub        string     `json:"sub"`
	Since      *time.Time `json:"since"`
	Restarts   int        `json:"restarts"`
	LastRun    *time.Time `json:"lastRun"`
	LastResult string     `json:"lastResult"`
	NextRun    *time.Time `json:"nextRun"`
	Error      string     `json:"error,omitempty"`
	// Note: missing or inactive without being an error (NoteUFW,
	// NoteNftables).
	Note string `json:"note,omitempty"`
}

// NoteUFW: basalith-firewall.service does not exist because the firewall
// goes through UFW; the installation then removes it (install/steps.go).
const NoteUFW = "ufw"

// NoteNftables: basalith-firewall-nftables.service is inactive because
// nftables.service is inactive or absent (the default on Ubuntu and Debian):
// it only runs after nftables, so it is waiting, not stopped.
const NoteNftables = "nftables"

// Ports are the three lists of the Ports page (ports.View), read only: the
// console shows them and never opens nor closes a port. Mode is nftables,
// ufw or off (firewall module disabled).
type Ports struct {
	Mode    string `json:"mode"`
	Open    []Port `json:"open"`
	Docker  []Port `json:"docker"`
	Blocked []Port `json:"blocked"`
	Note    string `json:"note"`
	// NoteCommand: the command the note ends on, empty when it has none.
	NoteCommand string `json:"noteCommand"`
}

// Port is a port of one of the lists (ports.Entry). Command is the command
// the owner may run on the server, empty when there is nothing to do.
type Port struct {
	Port    int    `json:"port"`
	Proto   string `json:"proto"`
	Program string `json:"program"`
	Origin  string `json:"origin"`
	Command string `json:"command"`
}

// Log is a service's log: the last lines, the most recent
// last. Filtered: detail lines removed (Postgres and pooler).
type Log struct {
	Lines    []LogLine `json:"lines"`
	Filtered bool      `json:"filtered"`
	Error    string    `json:"error,omitempty"`
}

// LogLine is a log line, masked and cut to MaxLineBytes.
type LogLine struct {
	At   string `json:"at"`
	Text string `json:"text"`
}

// Group is a group of the displayed configuration.
type Group struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Rows  []Row  `json:"rows"`
	Error string `json:"error,omitempty"`
}

// Row is a configuration row. Mono: technical value, in
// monospace. Secret: Value only says "set" or "missing".
type Row struct {
	Label  string `json:"label"`
	Value  string `json:"value"`
	Mono   bool   `json:"mono"`
	Secret bool   `json:"secret"`
}

// Deps gathers what Collect needs. Health, View, PG and CertProbe
// can be nil: the part concerned is then empty or carries an error.
type Deps struct {
	// Runner must log neither the commands nor their error output:
	// they carry log text (task 3 passes a silent logger).
	Runner system.Runner
	// Health returns doctor's checks (install.Health).
	Health    func(ctx context.Context) []hostcheck.Result
	Config    config.Config
	ModuleSet modules.Set
	// View reads modules.json (alert channels).
	View func() (modules.View, error)
	// PG reads the Postgres settings: the keys of PGSettings, and
	// PGStatStatements being "on" if the extension is installed.
	PG func(ctx context.Context) (map[string]string, error)
	// Ports reads the port lists (ports.Collect); nil or an error: Ports
	// is null.
	Ports func(ctx context.Context) (ports.View, error)
	// Upgrade returns the update in progress or cut; nil: not read.
	Upgrade func() *Upgrade
	// CertMode: the certificate mode (letsencrypt, provided, selfsigned, none).
	CertMode string
	// CertProbe reads the end date of the certificate served by the pooler (nil:
	// unreadable). It only runs if Health's "tls" result
	// has no date: doctor has just done this handshake.
	CertProbe func(ctx context.Context) *time.Time
	Version   string
	// Now is time.Now.
	Now func() time.Time
	// Masker: nil is system.NewMasker(Secrets(Config)).
	Masker *system.Masker
}

// Keys of Deps.PG.
const (
	PGServerVersion      = "server_version"
	PGMaxConnections     = "max_connections"
	PGSharedBuffers      = "shared_buffers"
	PGEffectiveCacheSize = "effective_cache_size"
	// PGStatStatements is "on" if the pg_stat_statements extension is
	// installed.
	PGStatStatements = "pg_stat_statements"
)

// PGSettings: the settings read by "SHOW", in display order.
var PGSettings = []string{PGServerVersion, PGMaxConnections, PGSharedBuffers, PGEffectiveCacheSize}

// Error codes carried by a part of the inventory.
const (
	ErrAbsent              = "missing"
	ErrDockerUnreachable   = "docker_unreachable"
	ErrSystemdUnreadable   = "systemd_unreadable"
	ErrJournalUnreadable   = "journal_unreadable"
	ErrPostgresUnreachable = "postgres_unreachable"
	ErrModulesUnreadable   = "modules_unreadable"
	ErrCertUnreadable      = "certificate_unreadable"
)

// Limits of the logs.
const (
	MaxLines     = 100
	MaxLineBytes = 500
)
