// Package units installs what runs Basalith on the machine: Docker, the
// system users, the folders and their permissions, and the systemd units
// of the console, certificate renewal and backups.
package units

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/basalith/basalith/internal/cachesetup"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/system"
)

// Error carries an explanation ready to display: Cause says what
// happened, Fix says what to do. Same shape as firewall.Error.
type Error struct {
	Cause string
	Fix   string
}

func (e *Error) Error() string { return e.Cause }

// Names of the units and the folder they are installed in.
const (
	UnitDir = "/etc/systemd/system"

	ConsoleService   = "basalith-console.service"
	CollectorService = "basalith-collector.service"
	CertRenewService = "basalith-cert-renew.service"
	CertRenewTimer   = "basalith-cert-renew.timer"
	BackupService    = "basalith-backup.service"
	BackupTimer      = "basalith-backup.timer"
	PoolerLogService = "basalith-pooler-log.service"
	LogTrimService   = "basalith-log-trim.service"
	LogTrimTimer     = "basalith-log-trim.timer"
	// Units of the alerts module (AlertsUnits), written only with it.
	AlertsService = "basalith-alerts.service"
	AlertsTimer   = "basalith-alerts.timer"
	// Server inventory for the console ("basalith inventory", as root).
	InventoryService = "basalith-inventory.service"
	InventoryTimer   = "basalith-inventory.timer"
	// InventoryPath: the inventory, 0640 root:basalith, read by the console.
	InventoryPath = "/var/lib/basalith/inventory.json"
	// Daily check for updates ("basalith updates check",
	// as root), part of the core.
	UpdatesCheckService = "basalith-updates-check.service"
	UpdatesCheckTimer   = "basalith-updates-check.timer"
	// Applying security updates ("basalith updates apply",
	// as root), part of the updates module: written only with it.
	UpdatesAutoService = "basalith-updates-auto.service"
	UpdatesAutoTimer   = "basalith-updates-auto.timer"
	// Console requests for alerts ("basalith alerts request",
	// as root), part of the core: this is how the console enables the module.
	AlertsRequestPath    = "basalith-alerts-request.path"
	AlertsRequestService = "basalith-alerts-request.service"
	// AlertsDropDir (alerts.TempDir): where the console writes its
	// temporary files, on tmpfs; the only path it can write here.
	// AlertsSpoolDir (alerts.SpoolDir), below it: the ready requests,
	// watched by the .path unit. Both created by SpoolTmpfilesPath.
	AlertsDropDir  = "/run/basalith/alerts"
	AlertsSpoolDir = AlertsDropDir + "/requests"
	// Console requests for the pool ("basalith pool request", as
	// root), part of the core: this is how the Pool page changes its settings.
	PoolRequestPath    = "basalith-pool-request.path"
	PoolRequestService = "basalith-pool-request.service"
	// PoolDropDir (poolsettings.TempDir) and PoolSpoolDir
	// (poolsettings.SpoolDir): like AlertsDropDir and AlertsSpoolDir,
	// for the pool requests. Created by the same tmpfiles rule.
	PoolDropDir  = "/run/basalith/pool"
	PoolSpoolDir = PoolDropDir + "/requests"
	// Console requests to add a domain ("basalith domain request", as
	// root), part of the core: this is how the Domain page gives a domain
	// to a server installed without one.
	DomainRequestPath    = "basalith-domain-request.path"
	DomainRequestService = "basalith-domain-request.service"
	// DomainDropDir (install.DomainTempDir) and DomainSpoolDir
	// (install.DomainSpoolDir): like PoolDropDir and PoolSpoolDir, for the
	// domain requests. Created by the same tmpfiles rule.
	DomainDropDir  = "/run/basalith/domain"
	DomainSpoolDir = DomainDropDir + "/requests"
	// Console requests to install an update ("basalith updates request", as
	// root), part of the core: the updates module only rules what is installed
	// without asking.
	UpdatesRequestPath    = "basalith-updates-request.path"
	UpdatesRequestService = "basalith-updates-request.service"
	// UpdatesDropDir (updates.RequestTempDir) and UpdatesSpoolDir
	// (updates.RequestDir): like PoolDropDir and PoolSpoolDir. Created by the
	// same tmpfiles rule.
	UpdatesDropDir  = "/run/basalith/updates"
	UpdatesSpoolDir = UpdatesDropDir + "/requests"
	// ValkeySocketDir (cachesetup.SocketDir): where Valkey creates its Unix
	// socket, 0750 basalith-valkey:basalith, by the same tmpfiles rule.
	ValkeySocketDir = "/run/basalith/valkey"
	// SpoolTmpfilesPath: the tmpfiles rule for the request folders
	// (alerts, pool, domain and updates).
	SpoolTmpfilesPath = "/etc/tmpfiles.d/basalith-requests.conf"
)

// labels: plain name of each unit and container, as the console
// displays it. A timer carries the name of its service.
var labels = map[string]string{
	pgsetup.Container:            "Postgres",
	poolersetup.Container:        "PgBouncer pooler",
	cachesetup.Container:         "Cache (Valkey)",
	ConsoleService:               "Console",
	CollectorService:             "Metrics collector",
	CertRenewService:             "Certificate renewal",
	CertRenewTimer:               "Certificate renewal",
	BackupService:                "Nightly backups",
	BackupTimer:                  "Nightly backups",
	PoolerLogService:             "Pooler log copy",
	LogTrimService:               "Log cleanup",
	LogTrimTimer:                 "Log cleanup",
	path.Base(firewall.UnitPath): "Firewall",
	firewall.NftablesUnitName:    "Firewall reload after nftables",
	firewall.SSHPathName:         "Firewall: new SSH port",
	firewall.SSHServiceName:      "Firewall: new SSH port",
	AlertsService:                "Alert check",
	AlertsTimer:                  "Alert check",
	InventoryService:             "Server inventory",
	InventoryTimer:               "Server inventory",
	UpdatesCheckService:          "Update check",
	UpdatesCheckTimer:            "Update check",
	UpdatesAutoService:           "Automatic security updates",
	UpdatesAutoTimer:             "Automatic security updates",
	AlertsRequestPath:            "Console requests for alerts",
	AlertsRequestService:         "Console requests for alerts",
	PoolRequestPath:              "Console requests for the pool",
	PoolRequestService:           "Console requests for the pool",
	DomainRequestPath:            "Console requests for the domain",
	DomainRequestService:         "Console requests for the domain",
	UpdatesRequestPath:           "Console requests for updates",
	UpdatesRequestService:        "Console requests for updates",
}

// Label returns the plain name of a Basalith unit or container; an unknown
// name is returned as is.
func Label(unit string) string {
	if l, ok := labels[unit]; ok {
		return l
	}
	return unit
}

// ModuleUnits lists the units that exist only with module n (none
// for a module without units, like protection).
func ModuleUnits(n modules.Name) []string {
	switch n {
	case modules.Certificate:
		return []string{CertRenewService, CertRenewTimer}
	case modules.Backups:
		return []string{BackupService, BackupTimer}
	case modules.Console:
		return []string{ConsoleService}
	case modules.Firewall:
		return firewall.UnitNames()
	case modules.Alerts:
		return []string{AlertsService, AlertsTimer}
	case modules.Updates:
		return []string{UpdatesAutoService, UpdatesAutoTimer}
	}
	return nil
}

// moduleOf returns the module the unit depends on; false for a core unit.
func moduleOf(unit string) (modules.Name, bool) {
	for _, n := range modules.All() {
		if slices.Contains(ModuleUnits(n), unit) {
			return n, true
		}
	}
	return "", false
}

// Pooler log: folder, file and journalctl read position.
const (
	LogsDir          = "/var/lib/basalith/logs"
	PoolerLogPath    = LogsDir + "/pgbouncer.log"
	PoolerStateDir   = "basalith-pooler-log" // StateDirectory=: /var/lib/<name>, outside LogsDir
	PoolerCursorPath = "/var/lib/" + PoolerStateDir + "/pooler.cursor"

	// LogTrimRecordPath: what "basalith logs trim" emptied (root, 0644; the
	// console reads it to count the lost bytes).
	LogTrimRecordPath = "/var/lib/basalith/log-trim.json"
)

// ConsoleUnit returns basalith-console.service. The console runs as
// the "basalith" user, outside the docker group, with a read-only file
// system except its three folders (decision 5) and the
// alerts request folder (AlertsDropDir, AlertsSpoolDir included), where it only
// drops files, and likewise the pool one (PoolDropDir), the domain one
// (DomainDropDir) and the updates one (UpdatesDropDir), each on its own line, and the Valkey socket folder
// (ValkeySocketDir, cache module), which it connects to, and the lock of the
// cache accesses (CacheLockPath, a file made by the layout). The folders
// come from tmpfiles (step 1, then at every boot, before
// the services). They are written with the "-" prefix: if they are missing, the
// console starts anyway (without them, systemd would refuse it with 226/NAMESPACE
// and the whole console would be down); only dropping a request fails.
// AF_NETLINK: the Domain page lists the addresses of the interfaces
// (net.InterfaceAddrs) to show the AAAA record of a server with a public
// IPv6 address and to judge the other family's record as the root service
// will; without any capability, a netlink socket only reads.
func ConsoleUnit() []byte {
	return []byte(`[Unit]
Description=Basalith console
After=network-online.target docker.service tailscaled.service
Wants=network-online.target

[Service]
User=basalith
Group=basalith
EnvironmentFile=/etc/basalith/basalith.conf
ExecStart=` + firewall.BinaryPath + ` console
Restart=on-failure
RestartSec=5
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
ReadWritePaths=/etc/basalith/pgbouncer/aliases /var/lib/basalith/backups /var/lib/basalith/logs -` + AlertsDropDir + `
ReadWritePaths=-` + PoolDropDir + `
ReadWritePaths=-` + DomainDropDir + `
ReadWritePaths=-` + UpdatesDropDir + `
ReadWritePaths=-` + ValkeySocketDir + `
ReadWritePaths=-` + CacheLockPath + `
CapabilityBoundingSet=
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX AF_NETLINK
SystemCallFilter=@system-service
LockPersonality=yes
MemoryDenyWriteExecute=yes

[Install]
WantedBy=multi-user.target
`)
}

// CollectorUnit returns basalith-collector.service: metrics collection
// (server state, pooler log, alerts) runs in the core, console
// stopped included. Same account and same isolation as the console, but no
// listening: it reads Postgres, PgBouncer, Valkey (its socket folder, optional:
// the cache module may be off) and the machine, and writes only to the
// logs folder. At most 5 starts in 300 s: a missing configuration
// or an unreachable database stops the unit as failed instead of
// restarting it forever.
func CollectorUnit() []byte {
	return []byte(`[Unit]
Description=Basalith metrics collection
After=network-online.target docker.service
Wants=network-online.target
StartLimitIntervalSec=300
StartLimitBurst=5

[Service]
User=basalith
Group=basalith
EnvironmentFile=/etc/basalith/basalith.conf
ExecStart=` + firewall.BinaryPath + ` collect
Restart=on-failure
RestartSec=5
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
ReadWritePaths=` + LogsDir + `
ReadWritePaths=-` + ValkeySocketDir + `
CapabilityBoundingSet=
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
SystemCallFilter=@system-service
LockPersonality=yes
MemoryDenyWriteExecute=yes

[Install]
WantedBy=multi-user.target
`)
}

// PoolerLogUnit returns basalith-pooler-log.service: it copies the logs
// of the PgBouncer container (journald driver) to a file the console reads.
// Dedicated account "basalith-logs", no capability and no network; only the
// systemd-journal group gives it access to the log (decision 5). At most 5
// starts in 300 s: if the copy file is missing, the unit stops as
// failed instead of being restarted every 5 s forever.
func PoolerLogUnit() []byte {
	return []byte(`[Unit]
Description=Copy of the PgBouncer logs for the Basalith console
After=docker.service
Wants=docker.service
StartLimitIntervalSec=300
StartLimitBurst=5

[Service]
User=basalith-logs
SupplementaryGroups=systemd-journal
ExecStart=/usr/bin/journalctl --follow --output=cat --cursor-file=` + PoolerCursorPath + ` CONTAINER_NAME=basalith-pgbouncer
StandardOutput=append:` + PoolerLogPath + `
Restart=always
RestartSec=5
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
StateDirectory=` + PoolerStateDir + `
UMask=0027
PrivateNetwork=yes
CapabilityBoundingSet=
RestrictAddressFamilies=AF_UNIX
SystemCallFilter=@system-service
LockPersonality=yes
MemoryDenyWriteExecute=yes

[Install]
WantedBy=multi-user.target
`)
}

// The two root services have no ProtectSystem: "cert renew" writes
// to /etc/basalith/tls and /etc/basalith/acme and listens on port 80,
// "backup run" writes to /var/lib/basalith/backups and runs "docker
// exec". No ProtectHome either: the docker client reads /root/.docker.
// Only the settings that cannot get in their way are set.
const rootHardening = firewall.RootHardening

// CertRenewUnits returns the service and the timer of basalith cert renew:
// twice a day, at a randomly shifted time.
func CertRenewUnits() (service, timer []byte) {
	service = []byte(`[Unit]
Description=Basalith TLS certificate renewal
After=network-online.target docker.service
Wants=network-online.target

[Service]
Type=oneshot
ExecStart=` + firewall.BinaryPath + ` cert renew
` + rootHardening)
	timer = []byte(`[Unit]
Description=Basalith TLS certificate renewal, twice a day

[Timer]
OnCalendar=*-*-* 03,15:17:00
RandomizedDelaySec=1h
Persistent=true

[Install]
WantedBy=timers.target
`)
	return
}

// BackupOnCalendarTime: time (HH:MM) of the nightly backup, which
// the console displays.
const BackupOnCalendarTime = "03:00"

// BackupUnits returns the service and the timer of basalith backup run:
// every night at BackupOnCalendarTime, with up to 30 minutes of random delay.
func BackupUnits() (service, timer []byte) {
	service = []byte(`[Unit]
Description=Basalith nightly database backup
After=docker.service
Wants=docker.service

[Service]
Type=oneshot
ExecStart=` + firewall.BinaryPath + ` backup run
# pg_dump itself runs inside the Postgres container: these lines lower the
# priority of writing the dump file and of the upload, not of Postgres
# reading the data.
Nice=10
IOSchedulingClass=best-effort
IOSchedulingPriority=7
` + rootHardening)
	timer = []byte(`[Unit]
Description=Basalith nightly database backup

[Timer]
OnCalendar=*-*-* ` + BackupOnCalendarTime + `:00
RandomizedDelaySec=30min
Persistent=true

[Install]
WantedBy=timers.target
`)
	return
}

// LogTrimUnits returns the service and the timer of basalith logs trim, which
// caps the size of the files in the Postgres logs folder: every
// 10 minutes, as root (the files belong to the container's uid).
// The service only needs the file system (the logs folder and
// writing log-trim.json, both under /var/lib/basalith) and
// "docker exec" through the Unix socket: the rest is cut off. CAP_DAC_OVERRIDE
// opens the files of another uid; PrivateNetwork stays possible because
// the docker socket is a file, not a network socket. ProtectHome is
// read-only: the docker client reads /root/.docker.
func LogTrimUnits() (service, timer []byte) {
	service = []byte(`[Unit]
Description=Postgres log size cap
After=docker.service
Wants=docker.service

[Service]
Type=oneshot
User=root
ExecStart=` + firewall.BinaryPath + ` logs trim
NoNewPrivileges=yes
PrivateTmp=yes
PrivateDevices=yes
PrivateNetwork=yes
ProtectSystem=strict
ProtectHome=read-only
ReadWritePaths=/var/lib/basalith
CapabilityBoundingSet=CAP_DAC_OVERRIDE
RestrictAddressFamilies=AF_UNIX
SystemCallFilter=@system-service
LockPersonality=yes
MemoryDenyWriteExecute=yes
`)
	timer = []byte(`[Unit]
Description=Postgres log size cap, every 10 minutes

[Timer]
OnBootSec=5min
OnUnitActiveSec=10min

[Install]
WantedBy=timers.target
`)
	return
}

// AlertsUnits returns the service and the timer of basalith alerts
// check: every 5 minutes, as root (the check mirrors that of
// doctor: docker, systemctl, ss, nft, and reads alerts.conf, which is root only).
// Sending to Telegram and Discord needs the network. TimeoutStartSec:
// a stuck check is stopped, otherwise the timer would never run it
// again (OnUnitActiveSec waits for the service to end).
func AlertsUnits() (service, timer []byte) {
	service = []byte(`[Unit]
Description=Basalith alert check
After=network-online.target docker.service
Wants=network-online.target

[Service]
Type=oneshot
User=root
ExecStart=` + firewall.BinaryPath + ` alerts check
TimeoutStartSec=4min
` + rootHardening)
	timer = []byte(`[Unit]
Description=Basalith alert check, every 5 minutes

[Timer]
OnBootSec=5min
OnUnitActiveSec=5min

[Install]
WantedBy=timers.target
`)
	return
}

// InventoryUnits returns the service and the timer of basalith inventory,
// the server inventory the console reads: every minute, as root (it
// takes over the doctor checks and reads the logs). Hardening of
// basalith-log-trim.service, loosened for what doctor runs: the network
// (TLS handshake with the pooler, DNS, Postgres), netlink (ss, nft),
// CAP_SYS_PTRACE and CAP_DAC_READ_SEARCH so that "ss -p" names the
// processes of other accounts, CAP_NET_ADMIN and CAP_NET_RAW for nft and
// ufw, CAP_CHOWN for the basalith group of inventory.json (root:basalith,
// set by fchown). It writes only /var/lib/basalith (the inventory) and /run:
// "ufw status" goes through iptables, which opens /run/xtables.lock and
// creates it if missing (likewise /run/ufw.lock); a ReadWritePaths on these
// files alone, ignored when they do not exist yet, would make the
// firewall check fail. ProtectHome is read-only:
// the docker client reads /root/.docker. TimeoutStartSec: a stuck inventory is
// stopped, otherwise the timer would never run it again (OnUnitActiveSec waits
// for the service to end). AccuracySec: to the minute, not the default
// systemd grouping minute.
func InventoryUnits() (service, timer []byte) {
	service = []byte(`[Unit]
Description=Server inventory for the Basalith console
After=docker.service
Wants=docker.service

[Service]
Type=oneshot
User=root
ExecStart=` + firewall.BinaryPath + ` inventory
TimeoutStartSec=2min
NoNewPrivileges=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectSystem=strict
ProtectHome=read-only
ReadWritePaths=/var/lib/basalith /run
CapabilityBoundingSet=CAP_CHOWN CAP_DAC_OVERRIDE CAP_DAC_READ_SEARCH CAP_SYS_PTRACE CAP_NET_ADMIN CAP_NET_RAW
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK
SystemCallFilter=@system-service
LockPersonality=yes
MemoryDenyWriteExecute=yes
`)
	timer = []byte(`[Unit]
Description=Server inventory for the Basalith console, every minute

[Timer]
OnBootSec=1min
OnUnitActiveSec=1min
AccuracySec=10s

[Install]
WantedBy=timers.target
`)
	return
}

// UpdatesVerifUnits returns the service and the timer of basalith updates check:
// once a day at a randomly drawn time (so that servers
// do not all hit the versions address at the same time), and 15
// minutes after each boot; Persistent catches up a run missed while the
// server was off (the check changes nothing on the machine). As root:
// it reads apt and /var/run/reboot-required, and sets the basalith group of the
// state file (CAP_CHOWN). Hardening of basalith-inventory.service,
// tightened: no docker, no netlink, no /run, only the network (Basalith
// versions, postgresql.org, DNS) and writing /var/lib/basalith.
// CAP_DAC_OVERRIDE: apt reads its partial/ folders, owned by _apt in 0700.
// TimeoutStartSec: waiting for the shared lock (8 minutes at most, started
// by the timer or after an install), counting the Ubuntu fixes
// (5 minutes) and the network reads (their own timeouts) all
// fit in it; beyond that, a stuck check is stopped.
func UpdatesVerifUnits() (service, timer []byte) {
	service = []byte(`[Unit]
Description=Basalith update check
After=network-online.target
Wants=network-online.target

[Service]
Type=oneshot
User=root
ExecStart=` + firewall.BinaryPath + ` updates check
TimeoutStartSec=15min
NoNewPrivileges=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectSystem=strict
ProtectHome=yes
ReadWritePaths=/var/lib/basalith
CapabilityBoundingSet=CAP_CHOWN CAP_DAC_OVERRIDE
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6
SystemCallFilter=@system-service
LockPersonality=yes
MemoryDenyWriteExecute=yes
`)
	timer = []byte(`[Unit]
Description=Basalith update check, every day

[Timer]
OnCalendar=daily
RandomizedDelaySec=6h
OnBootSec=15min
Persistent=true

[Install]
WantedBy=timers.target
`)
	return
}

// UpdatesAutoUnits returns the service and the timer of basalith updates apply:
// every night at hour (HH:MM, server local time; empty: the default
// one), with no random delay. Persistent=false: a run missed while the
// server was off is not caught up on wake, so as not to install or
// restart anything in the middle of the day. The service runs "upgrade" (docker,
// systemd, the binary, apt): only rootHardening, like the backups.
// No TimeoutStartSec: that of a oneshot is unlimited, and an update
// stopped halfway would roll back worse than a slow one.
func UpdatesAutoUnits(hour string) (service, timer []byte) {
	if hour == "" {
		hour = modules.DefaultUpdatesHour
	}
	service = []byte(`[Unit]
Description=Basalith automatic security updates
After=network-online.target docker.service
Wants=network-online.target

[Service]
Type=oneshot
ExecStart=` + firewall.BinaryPath + ` updates apply
` + rootHardening)
	timer = []byte(`[Unit]
Description=Basalith automatic security updates, every night at ` + hour + `

[Timer]
OnCalendar=*-*-* ` + hour + `:00
Persistent=false

[Install]
WantedBy=timers.target
`)
	return
}

// UpdatesRequestUnits returns the .path unit and the service of basalith
// updates request, which installs the version the console asks for (the .path
// unit works like the one of PoolRequestUnits). The service runs the same
// update as UpdatesAutoUnits: same rights, and no time limit, since a backup
// lasts what it lasts.
func UpdatesRequestUnits() (path, service []byte) {
	path = []byte(`[Unit]
Description=Basalith console requests for updates
After=systemd-tmpfiles-setup.service

[Path]
DirectoryNotEmpty=` + UpdatesSpoolDir + `
Unit=` + UpdatesRequestService + `
MakeDirectory=no

[Install]
WantedBy=paths.target
`)
	service = []byte(`[Unit]
Description=Basalith console requests for updates
After=network-online.target docker.service
Wants=network-online.target
StartLimitIntervalSec=60
StartLimitBurst=30

[Service]
Type=oneshot
ExecStart=` + firewall.BinaryPath + ` updates request
` + rootHardening)
	return
}

// AlertsRequestUnits returns the .path unit and the service of basalith
// alerts request, which applies the requests the console drops in
// AlertsSpoolDir.
//
// The .path unit: DirectoryNotEmpty on AlertsSpoolDir, where the console only
// renames an already written request (its temporary files are
// in AlertsDropDir, not watched). The condition is judged again at the end of
// each pass: a request that arrived just after the last read
// restarts the service, whereas PathChanged would lose it (an event received
// during a pass restarts nothing). Each pass empties the folder,
// request or not, to avoid looping; whatever would remain there (deletion
// fails) is bounded by StartLimitBurst. MakeDirectory=no: the folder
// comes from tmpfiles (SpoolTmpfiles), with its permissions; After= recalls it
// at boot, where the unit must not come before it.
//
// The service: as root, it reads the requests (0600 basalith, CAP_DAC_OVERRIDE)
// and does exactly what "alerts configure|remove|test" and
// "module enable|disable alerts" do (replay of step 7). Hardening of
// basalith-updates-check.service (network for the test messages), writing
// limited to what these paths write:
//   - /var/lib/basalith: result of the request, shared lock,
//     install-state.json and updates-notice (module change);
//   - AlertsDropDir: the requests (AlertsSpoolDir), deleted once
//     read, and the abandoned temporary files;
//   - /etc/basalith: alerts.conf, basalith.conf and modules.json;
//   - UnitDir: WriteUnits and RemoveUnits of step 7 (systemctl itself
//     goes through systemd);
//   - /var/log/basalith: install.log of the module change.
//
// Neither /etc/tmpfiles.d nor /run/basalith: step 1, which writes them, is
// never replayed by a module change. ProtectHome read-only:
// nothing is written there, and a tool run by the step may read its
// configuration there. CAP_CHOWN: basalith group of modules.json and of the
// result. At most 30 starts per minute (a request causes one,
// rarely two): a restart loop stops the .path unit as failed, and doctor
// says so, instead of spinning forever. TimeoutStartSec: waiting for the lock
// (10 s), step 7 and test sends fit in it easily.
func AlertsRequestUnits() (path, service []byte) {
	path = []byte(`[Unit]
Description=Basalith console requests for alerts
After=systemd-tmpfiles-setup.service

[Path]
DirectoryNotEmpty=` + AlertsSpoolDir + `
Unit=` + AlertsRequestService + `
MakeDirectory=no

[Install]
WantedBy=paths.target
`)
	service = []byte(`[Unit]
Description=Basalith console requests for alerts
After=network-online.target
Wants=network-online.target
StartLimitIntervalSec=60
StartLimitBurst=30

[Service]
Type=oneshot
User=root
ExecStart=` + firewall.BinaryPath + ` alerts request
TimeoutStartSec=5min
NoNewPrivileges=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectSystem=strict
ProtectHome=read-only
ReadWritePaths=/var/lib/basalith -` + AlertsDropDir + ` /etc/basalith ` + UnitDir + ` /var/log/basalith
CapabilityBoundingSet=CAP_CHOWN CAP_DAC_OVERRIDE
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6
SystemCallFilter=@system-service
LockPersonality=yes
MemoryDenyWriteExecute=yes
`)
	return
}

// PoolRequestUnits returns the .path unit and the service of basalith pool
// request, which applies the requests the console drops in
// PoolSpoolDir (same mechanism as AlertsRequestUnits: DirectoryNotEmpty
// judged again at each pass, MakeDirectory=no, tmpfiles folders).
//
// Separate unit from the alerts one: it goes through Docker (Postgres restart,
// PgBouncer RELOAD) and can take several minutes, which the alerts unit
// neither has to do nor may do; and an alerts request
// does not have to wait for a Postgres restart to end.
//
// The service, as root, reads the request (0600 basalith, CAP_DAC_OVERRIDE),
// takes the shared lock and applies like "pool set". Writing limited to:
//   - /etc/basalith: pgbouncer.ini, basalith.conf of Postgres and of
//     Basalith;
//   - /var/lib/basalith: result (root:basalith, CAP_CHOWN), shared lock,
//     install-state.json (SettingsDigest);
//   - PoolDropDir: the requests, deleted once read, and the
//     abandoned temporary files ("-": absent, the service starts).
//
// Neither UnitDir, nor /var/log/basalith, nor /run/basalith/alerts.
//
// What passes under this hardening: the Docker socket
// (/run/docker.sock), through AF_UNIX (connect() on a Unix socket is not
// a file system write, and root owns it: no extra
// capability); the files above; PgBouncer (SHOW CONFIG,
// RELOAD) and Postgres over local TCP (AF_INET, AF_INET6, hence no
// PrivateNetwork). What does not pass: "ss -ltnpH" (RunningPorts) sees
// neither the listening sockets nor their processes (no AF_NETLINK, no
// CAP_SYS_PTRACE or CAP_DAC_READ_SEARCH); RunningAdminDSN then falls back
// on the port of basalith.conf. That is the right one: applying happens only if
// basalith.conf is applied (SettingsDigest up to date), so PgBouncer listens
// on that port. These privileges are not opened for all that. ProtectHome
// is read-only: the docker client reads /root/.docker. TimeoutStartSec=6min:
// waiting for the lock, Postgres restart and its rollback (about
// 2 min 30 at worst); beyond that, the console treats the "running" result
// as interrupted (7 minutes). At most 30 starts per minute, like the
// alerts: a restart loop stops the .path unit as failed, and doctor
// says so.
func PoolRequestUnits() (path, service []byte) {
	path = []byte(`[Unit]
Description=Basalith console requests for the pool
After=systemd-tmpfiles-setup.service

[Path]
DirectoryNotEmpty=` + PoolSpoolDir + `
Unit=` + PoolRequestService + `
MakeDirectory=no

[Install]
WantedBy=paths.target
`)
	service = []byte(`[Unit]
Description=Basalith console requests for the pool
After=docker.service
Wants=docker.service
StartLimitIntervalSec=60
StartLimitBurst=30

[Service]
Type=oneshot
User=root
ExecStart=` + firewall.BinaryPath + ` pool request
TimeoutStartSec=6min
NoNewPrivileges=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectSystem=strict
ProtectHome=read-only
ReadWritePaths=/etc/basalith /var/lib/basalith -` + PoolDropDir + `
CapabilityBoundingSet=CAP_CHOWN CAP_DAC_OVERRIDE
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6
SystemCallFilter=@system-service
LockPersonality=yes
MemoryDenyWriteExecute=yes
`)
	return
}

// DomainRequestUnits returns the .path unit and the service of basalith
// domain request, which adds the domain the console drops in DomainSpoolDir
// (same mechanism as PoolRequestUnits: DirectoryNotEmpty judged again at
// each pass, MakeDirectory=no, tmpfiles folders).
//
// The service, as root, reads the request (0600 basalith, CAP_DAC_OVERRIDE),
// takes the shared lock and runs what "domain set" runs (Installer.AddDomain):
// DNS check, port 80 test with Let's Encrypt, certificate, PgBouncer RELOAD
// through Docker, basalith.conf and the state, console restart. The hardening
// of the pool service, with CAP_NET_BIND_SERVICE on top: the port 80 test and
// the http-01 challenge listen on port 80. Writing limited to:
//   - /etc/basalith: basalith.conf, the certificate (tls), the ACME account
//     (acme);
//   - /var/lib/basalith: result (root:basalith, CAP_CHOWN), shared lock,
//     install-state.json, the copy of the obtained certificate;
//   - DomainDropDir: the requests, deleted once read, and the abandoned
//     temporary files ("-": absent, the service starts).
//
// AF_NETLINK, as for the console: CheckDomainDNS reads the interface
// addresses (net.InterfaceAddrs) when the domain has a record of the other
// family; without it, a check that passed in the page would fail here with
// "server addresses unreadable". Without CAP_NET_ADMIN, netlink only reads.
//
// Neither UnitDir, nor /var/log/basalith (the progress goes to the unit's
// log), nor the other request folders. systemctl (console restart) goes
// through systemd over AF_UNIX. TimeoutStartSec=10min: waiting for the lock,
// the DNS check, the port 80 test and the certificate request (Let's Encrypt
// can take minutes); beyond that, the console treats the "running" result as
// interrupted (install.DomainRunningFor). At most 30 starts per minute, like
// the others.
func DomainRequestUnits() (path, service []byte) {
	path = []byte(`[Unit]
Description=Basalith console requests for the domain
After=systemd-tmpfiles-setup.service

[Path]
DirectoryNotEmpty=` + DomainSpoolDir + `
Unit=` + DomainRequestService + `
MakeDirectory=no

[Install]
WantedBy=paths.target
`)
	service = []byte(`[Unit]
Description=Basalith console requests for the domain
After=network-online.target docker.service
Wants=network-online.target docker.service
StartLimitIntervalSec=60
StartLimitBurst=30

[Service]
Type=oneshot
User=root
ExecStart=` + firewall.BinaryPath + ` domain request
TimeoutStartSec=10min
NoNewPrivileges=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectSystem=strict
ProtectHome=read-only
ReadWritePaths=/etc/basalith /var/lib/basalith -` + DomainDropDir + `
CapabilityBoundingSet=CAP_CHOWN CAP_DAC_OVERRIDE CAP_NET_BIND_SERVICE
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK
SystemCallFilter=@system-service
LockPersonality=yes
MemoryDenyWriteExecute=yes
`)
	return
}

// SpoolTmpfiles returns the tmpfiles rule for AlertsDropDir,
// AlertsSpoolDir, PoolDropDir, PoolSpoolDir, DomainDropDir, DomainSpoolDir,
// UpdatesDropDir and UpdatesSpoolDir: recreated at each boot
// (/run is a tmpfs), 1730 root:basalith. The console (basalith group) creates files there without
// being able to list the folders or delete those of another user (sticky); root
// reads them. /run/basalith has its
// own line so that its permissions do not depend on tmpfiles.
//
// Its last lines erase, at boot only ("!"), what a power cut left of
// cachesetup.KeysFile.
func SpoolTmpfiles() []byte {
	return []byte(`# Basalith: console request folders (alerts, pool, domain), on tmpfs.
# The console (basalith group) drops a request there; only root reads it.
d ` + spoolRoot + ` 0755 root root -
d ` + AlertsDropDir + ` 1730 root ` + userConsole + ` -
d ` + AlertsSpoolDir + ` 1730 root ` + userConsole + ` -
d ` + PoolDropDir + ` 1730 root ` + userConsole + ` -
d ` + PoolSpoolDir + ` 1730 root ` + userConsole + ` -
d ` + DomainDropDir + ` 1730 root ` + userConsole + ` -
d ` + DomainSpoolDir + ` 1730 root ` + userConsole + ` -
d ` + UpdatesDropDir + ` 1730 root ` + userConsole + ` -
d ` + UpdatesSpoolDir + ` 1730 root ` + userConsole + ` -
# The cache socket: Valkey (basalith-valkey) creates it, the console (basalith
# group) connects to it.
d ` + ValkeySocketDir + ` 0750 ` + userValkey + ` ` + userConsole + ` -
# A copy of the cache keys, left by a command that lost power: erased at boot,
# before Docker starts Valkey, which would load it.
r! ` + cachesetup.KeysFile + `
R! ` + cachesetup.KeysDir + `
`)
}

// WriteUnits writes to /etc/systemd/system (0644 root:root) the units of the
// core, always, and those of a module only if it is active in set.
// Those of a disabled module are neither written nor removed here: the module
// step removes them (RemoveUnits). updatesHour is the slot of the
// updates module (empty: the default one).
func WriteUnits(f system.Files, set modules.Set, updatesHour string) error {
	certS, certT := CertRenewUnits()
	backS, backT := BackupUnits()
	trimS, trimT := LogTrimUnits()
	alertS, alertT := AlertsUnits()
	invS, invT := InventoryUnits()
	updatesS, updatesT := UpdatesVerifUnits()
	autoS, autoT := UpdatesAutoUnits(updatesHour)
	demP, demS := AlertsRequestUnits()
	poolP, poolS := PoolRequestUnits()
	domainP, domainS := DomainRequestUnits()
	updP, updS := UpdatesRequestUnits()
	for _, u := range []struct {
		name string
		data []byte
	}{
		{ConsoleService, ConsoleUnit()},
		{CollectorService, CollectorUnit()},
		{CertRenewService, certS},
		{CertRenewTimer, certT},
		{BackupService, backS},
		{BackupTimer, backT},
		{PoolerLogService, PoolerLogUnit()},
		{LogTrimService, trimS},
		{LogTrimTimer, trimT},
		{AlertsService, alertS},
		{AlertsTimer, alertT},
		{InventoryService, invS},
		{InventoryTimer, invT},
		{UpdatesCheckService, updatesS},
		{UpdatesCheckTimer, updatesT},
		{UpdatesAutoService, autoS},
		{UpdatesAutoTimer, autoT},
		{AlertsRequestPath, demP},
		{AlertsRequestService, demS},
		{PoolRequestPath, poolP},
		{PoolRequestService, poolS},
		{DomainRequestPath, domainP},
		{DomainRequestService, domainS},
		{UpdatesRequestPath, updP},
		{UpdatesRequestService, updS},
	} {
		if n, ok := moduleOf(u.name); ok && !set.On(n) {
			continue
		}
		if err := f.Write(UnitDir+"/"+u.name, u.data, 0o644, "root", "root"); err != nil {
			return &Error{
				Cause: fmt.Sprintf("Cannot write %s/%s: %v", UnitDir, u.name, err),
				Fix:   "Check the disk space (df -h /etc) and the permissions of " + UnitDir + ", then run sudo basalith install again.",
			}
		}
	}
	return nil
}

// DaemonReload makes systemd reread the unit files.
func DaemonReload(ctx context.Context, r system.Runner) error {
	if _, err := r.Run(ctx, system.Cmd{Name: "systemctl", Args: []string{"daemon-reload"}}); err != nil {
		return &Error{
			Cause: "systemd did not reload its units.",
			Fix:   "Run \"sudo systemctl daemon-reload\" to see the error, then run sudo basalith install again.",
		}
	}
	return nil
}

// EnableNow reloads systemd then enables and starts the units. The console
// and the timers go through it, not the "oneshot" services that the timers
// start themselves. "enable --now" does not restart an already active unit:
// see Restart. The start counter is reset before (resetFailed).
func EnableNow(ctx context.Context, r system.Runner, units ...string) error {
	if len(units) == 0 {
		return errors.New("no unit to enable")
	}
	if err := DaemonReload(ctx, r); err != nil {
		return err
	}
	resetFailed(ctx, r, units...)
	args := append([]string{"enable", "--now"}, units...)
	if _, err := r.Run(ctx, system.Cmd{Name: "systemctl", Args: args}); err != nil {
		return &Error{
			Cause: "systemd could not enable " + strings.Join(units, ", ") + ".",
			Fix:   "Look at \"sudo journalctl -u " + units[0] + " -n 50\", then run sudo basalith install again.",
		}
	}
	return nil
}

// Restart restarts the units (one command per unit, in order), so that
// an already active unit picks up the new binary or the new unit.
// The start counter is reset before (resetFailed).
func Restart(ctx context.Context, r system.Runner, names ...string) error {
	if len(names) == 0 {
		return errors.New("no unit to restart")
	}
	for _, n := range names {
		resetFailed(ctx, r, n)
		if _, err := r.Run(ctx, system.Cmd{Name: "systemctl", Args: []string{"restart", n}}); err != nil {
			return &Error{
				Cause: "systemd could not restart " + n + ".",
				Fix:   "Look at \"sudo journalctl -u " + n + " -n 50\", then run sudo basalith upgrade again.",
			}
		}
	}
	return nil
}

// resetFailed resets the failed state and the start counter of the
// units. StartLimitBurst also counts requested starts: an update
// and its rollback restart basalith-pooler-log, and the fifth
// time in 5 minutes systemd refuses ("start-limit-hit"), which made
// the update fail and then the rollback (measured on a VM). Best effort:
// a unit that systemd does not know yet makes the command fail, with no
// consequence.
func resetFailed(ctx context.Context, r system.Runner, names ...string) {
	_, _ = r.Run(ctx, system.Cmd{Name: "systemctl", Args: append([]string{"reset-failed"}, names...)})
}

// Names lists the units that Basalith installs, those of the firewall, the
// alerts, the inventory, the check and the application of
// updates and the console requests included.
// It is the only list that Remove walks: a new unit is added to it
// (in addition to WriteUnits).
func Names() []string {
	return []string{
		ConsoleService, CollectorService, CertRenewService, CertRenewTimer, BackupService, BackupTimer,
		PoolerLogService, LogTrimService, LogTrimTimer, path.Base(firewall.UnitPath),
		firewall.NftablesUnitName, firewall.SSHPathName, firewall.SSHServiceName,
		AlertsService, AlertsTimer, InventoryService, InventoryTimer,
		UpdatesCheckService, UpdatesCheckTimer, UpdatesAutoService, UpdatesAutoTimer,
		AlertsRequestPath, AlertsRequestService, PoolRequestPath, PoolRequestService,
		DomainRequestPath, DomainRequestService,
		UpdatesRequestPath, UpdatesRequestService,
	}
}

// Remove stops, disables and deletes all the units of Names (see
// RemoveUnits).
func Remove(ctx context.Context, r system.Runner, f system.Files) error {
	return RemoveUnits(ctx, r, f, Names()...)
}

// RemoveUnits stops, disables and deletes the named units, and only
// those, then rereads the systemd units. A unit without a file is
// ignored; a unit that systemd does not know (disable fails) does not
// prevent deleting its file. With no file to remove, systemctl is not
// called. After the reread, the failed state of the removed units is
// cleared (resetFailed, error ignored): otherwise systemctl lists them as
// "not-found failed" until the reboot.
func RemoveUnits(ctx context.Context, r system.Runner, f system.Files, names ...string) error {
	var errs []error
	var removed []string
	for _, name := range names {
		p := UnitDir + "/" + name
		if _, err := f.Lstat(p); err != nil {
			continue
		}
		// UpdatesAutoService runs "updates apply" and
		// UpdatesRequestService "updates request", so the update
		// and its rollback that remove these units: stopping it would kill
		// the process that asks. Disabled only; systemd
		// lets it finish, file removed. reset-failed stops nothing: it
		// stays for all.
		removed = append(removed, name)
		if name == UpdatesAutoService || name == UpdatesRequestService {
			_, _ = r.Run(ctx, system.Cmd{Name: "systemctl", Args: []string{"disable", name}})
		} else {
			_, _ = r.Run(ctx, system.Cmd{Name: "systemctl", Args: []string{"disable", "--now", name}})
		}
		if err := f.Remove(p); err != nil {
			errs = append(errs, fmt.Errorf("removing %s: %w", p, err))
		}
	}
	if len(removed) > 0 {
		if _, err := r.Run(ctx, system.Cmd{Name: "systemctl", Args: []string{"daemon-reload"}}); err != nil {
			errs = append(errs, fmt.Errorf("daemon-reload: %w", err))
		}
		resetFailed(ctx, r, removed...)
	}
	return errors.Join(errs...)
}
