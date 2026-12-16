package config

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/poolsettings"
)

// Setting keys of basalith.conf: those that are authoritative for the installer.
const (
	KeyPublicHost   = "BASALITH_PUBLIC_HOST"
	KeyACMEEmail    = "BASALITH_ACME_EMAIL"
	KeyAdminEmail   = "BASALITH_ADMIN_EMAIL"
	KeyTailscale    = "BASALITH_CONSOLE_TAILSCALE"
	KeyPostgresPort = "BASALITH_POSTGRES_PORT"
	KeyPoolerPort   = "BASALITH_POOLER_PORT"
	KeyConsolePort  = "BASALITH_CONSOLE_PORT"
	KeyTLSCertFile  = "BASALITH_TLS_CERT_FILE"
	KeyTLSKeyFile   = "BASALITH_TLS_KEY_FILE"
	KeyExtraPorts   = "BASALITH_FIREWALL_EXTRA_PORTS"
	// KeyUpdatesTime: slot of the updates module, HH:MM on a 24 h clock, server
	// local time. KeyUpdatesNetwork: off cuts every online check
	// for updates. Written only when not the default (Put).
	KeyUpdatesTime    = "BASALITH_UPDATES_TIME"
	KeyUpdatesNetwork = "BASALITH_UPDATES_NETWORK"
	// KeyUpdatesReboot: on lets the updates module restart the machine at
	// night when an update requires it. Off by default.
	KeyUpdatesReboot = "BASALITH_UPDATES_REBOOT"

	// Pool settings. Written only when not the default (Put).
	KeyPoolSize         = "BASALITH_POOL_SIZE"
	KeyPoolReserve      = "BASALITH_POOL_RESERVE"
	KeyPoolMode         = "BASALITH_POOL_MODE"
	KeyPoolClients      = "BASALITH_POOL_CLIENTS"
	KeyPGMaxConnections = "BASALITH_PG_MAX_CONNECTIONS"

	// Cache settings. Written only when not the default (Put).
	// KeyCacheMaxMemory is in bytes; 0 means 10 % of the RAM, 64 MiB at least.
	KeyCachePort       = "BASALITH_CACHE_PORT"
	KeyCacheMaxMemory  = "BASALITH_CACHE_MAXMEMORY"
	KeyCacheMaxClients = "BASALITH_CACHE_MAXCLIENTS"

	// KeyPostgresMemory: the memory Postgres and the cache are sized from
	// ("2G", "512M" or bytes). Unset: measured at the first install (the
	// installer). Written only when set (Put).
	KeyPostgresMemory = "BASALITH_POSTGRES_MEMORY"

	moduleKeyPrefix = "BASALITH_MODULE_"
)

// PoolKeys: the five pool setting keys, in this order: size,
// reserve, mode, clients, Postgres maximum.
func PoolKeys() []string {
	return []string{KeyPoolSize, KeyPoolReserve, KeyPoolMode, KeyPoolClients, KeyPGMaxConnections}
}

// Cache memory sizing: a tenth of the RAM, 64 MiB at least.
const cacheMinMemory int64 = 64 << 20

// CacheMaxMemoryFor gives the default Valkey memory limit, in bytes, for a
// server with ramBytes of RAM: 10 % of it, 64 MiB at least.
func CacheMaxMemoryFor(ramBytes int64) int64 {
	return max(ramBytes/10, cacheMinMemory)
}

// postgresMinMemory is the smallest BASALITH_POSTGRES_MEMORY accepted.
const postgresMinMemory int64 = 256 << 20

// parseMemory reads "2G", "512M" (either case) or a number of bytes.
func parseMemory(v string) (int64, bool) {
	unit := int64(1)
	switch {
	case strings.HasSuffix(v, "G"), strings.HasSuffix(v, "g"):
		unit, v = 1<<30, v[:len(v)-1]
	case strings.HasSuffix(v, "M"), strings.HasSuffix(v, "m"):
		unit, v = 1<<20, v[:len(v)-1]
	}
	if v == "" || strings.TrimLeft(v, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n > (1<<62)/unit {
		return 0, false
	}
	return n * unit, true
}

// formatMemory writes b as "2G" or "512M" when it is a whole number of
// them, in bytes otherwise: parseMemory reads it back.
func formatMemory(b int64) string {
	switch {
	case b%(1<<30) == 0:
		return strconv.FormatInt(b>>30, 10) + "G"
	case b%(1<<20) == 0:
		return strconv.FormatInt(b>>20, 10) + "M"
	}
	return strconv.FormatInt(b, 10)
}

// Settings are the settings chosen at install and reread as is
// afterwards: basalith.conf is authoritative, never the server state.
type Settings struct {
	PublicHost, ACMEEmail, AdminEmail string
	Tailscale                         bool
	PostgresPort, PoolerPort          int
	ConsolePort                       int
	// Cache: port of the Valkey TLS listener, memory limit in bytes (0: auto,
	// see CacheMaxMemoryFor) and maximum number of clients.
	CachePort       int
	CacheMaxMemory  int64
	CacheMaxClients int
	// PostgresMemory: the memory, in bytes, Postgres and the cache are sized
	// from (KeyPostgresMemory); 0: the installer's own measure.
	PostgresMemory          int64
	Modules                 modules.Set
	TLSCertFile, TLSKeyFile string
	// ExtraPorts and ExtraUDPPorts: the TCP and UDP ports the firewall
	// opens in addition (KeyExtraPorts: "443,8080,51820/udp").
	ExtraPorts    []int
	ExtraUDPPorts []int
	// UpdatesHour: slot of the updates module (HH:MM). UpdatesNetwork: the
	// update checks may go on the network.
	UpdatesHour    string
	UpdatesNetwork bool
	// UpdatesReboot: the updates module may restart the machine (opt-in).
	UpdatesReboot bool
	// Pool: the PgBouncer settings and the max_connections of Postgres.
	Pool poolsettings.Values
}

// DefaultSettings: the usual ports, all the modules except alerts,
// security updates at 4 am, checked online.
func DefaultSettings() Settings {
	return Settings{PostgresPort: 5432, PoolerPort: 6432, ConsolePort: 7400, CachePort: 6380, CacheMaxClients: 1000, Modules: modules.Defaults(),
		UpdatesHour: modules.DefaultUpdatesHour, UpdatesNetwork: true, Pool: poolsettings.Defaults()}
}

// WithDefaultPorts returns the settings where each zero port or port outside 1 to 65535
// (not read, or spec of a previous version) takes its default value.
func (s Settings) WithDefaultPorts() Settings {
	d := DefaultSettings()
	for _, p := range []struct {
		port *int
		def  int
	}{
		{&s.PostgresPort, d.PostgresPort}, {&s.PoolerPort, d.PoolerPort}, {&s.ConsolePort, d.ConsolePort},
		{&s.CachePort, d.CachePort},
	} {
		if *p.port < 1 || *p.port > 65535 {
			*p.port = p.def
		}
	}
	return s
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

// ParseSettings reads the settings in the values of basalith.conf. A missing
// key takes its default value. All errors are gathered, and
// none copies a value that does not read as a port.
func ParseSettings(vals map[string]string) (Settings, error) {
	s := DefaultSettings()
	var problems []string
	add := func(m string) { problems = append(problems, m) }

	s.PublicHost = vals[KeyPublicHost]
	s.ACMEEmail = vals[KeyACMEEmail]
	s.AdminEmail = vals[KeyAdminEmail]
	s.TLSCertFile = vals[KeyTLSCertFile]
	s.TLSKeyFile = vals[KeyTLSKeyFile]

	// An unreadable port is 0: Validate reports it, only once.
	port := func(key string, dst *int) {
		v, ok := vals[key]
		if !ok || v == "" {
			return
		}
		n, err := strconv.Atoi(v)
		if err != nil {
			n = 0
		}
		*dst = n
	}
	port(KeyPostgresPort, &s.PostgresPort)
	port(KeyPoolerPort, &s.PoolerPort)
	port(KeyConsolePort, &s.ConsolePort)
	port(KeyCachePort, &s.CachePort)
	if v := vals[KeyCacheMaxMemory]; v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < cacheMinMemory {
			add(fmt.Sprintf("%s is \"%s\": it must be a number of bytes, 67108864 (64 MiB) or more", KeyCacheMaxMemory, quote(v)))
		} else {
			s.CacheMaxMemory = n
		}
	}
	if v := vals[KeyPostgresMemory]; v != "" {
		n, ok := parseMemory(v)
		if !ok || n < postgresMinMemory {
			add(fmt.Sprintf("%s is \"%s\": it must be a size such as 2G or 512M, 256M or more", KeyPostgresMemory, quote(v)))
		} else {
			s.PostgresMemory = n
		}
	}
	if v := vals[KeyCacheMaxClients]; v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 100000 {
			add(fmt.Sprintf("%s is \"%s\": it must be an integer between 1 and 100000", KeyCacheMaxClients, quote(v)))
		} else {
			s.CacheMaxClients = n
		}
	}

	if v := vals[KeyTailscale]; v != "" {
		switch v {
		case "on", "off":
			s.Tailscale = v == "on"
		default:
			add(KeyTailscale + " must be on or off")
		}
	}
	if v, ok := vals[KeyUpdatesTime]; ok && v != "" {
		s.UpdatesHour = v
	}
	if v := vals[KeyUpdatesNetwork]; v != "" {
		switch v {
		case "on", "off":
			s.UpdatesNetwork = v == "on"
		default:
			add(KeyUpdatesNetwork + " must be on or off")
		}
	}
	if v := vals[KeyUpdatesReboot]; v != "" {
		switch v {
		case "on", "off":
			s.UpdatesReboot = v == "on"
		default:
			add(KeyUpdatesReboot + " must be on or off")
		}
	}

	// A pool value that is unreadable or out of bounds is reported here,
	// with the value read (truncated); the default value stays in place so
	// that Validate does not report it a second time.
	pnum := func(key string, dst *int, b poolsettings.Bound) {
		v := vals[key]
		if v == "" {
			return
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < b.Min || n > b.Max {
			add(fmt.Sprintf("%s is \"%s\": it must be an integer between %d and %d", key, quote(v), b.Min, b.Max))
			return
		}
		*dst = n
	}
	pnum(KeyPoolSize, &s.Pool.PoolSize, poolsettings.Bounds.PoolSize)
	pnum(KeyPoolReserve, &s.Pool.Reserve, poolsettings.Bounds.Reserve)
	pnum(KeyPoolClients, &s.Pool.MaxClients, poolsettings.Bounds.MaxClients)
	pnum(KeyPGMaxConnections, &s.Pool.MaxConnections, poolsettings.Bounds.MaxConnections)
	if v := vals[KeyPoolMode]; v != "" {
		if slices.Contains(poolsettings.Modes, v) {
			s.Pool.Mode = v
		} else {
			add(fmt.Sprintf("%s is \"%s\": it must be %s", KeyPoolMode, quote(v), strings.Join(poolsettings.Modes, " or ")))
		}
	}

	keys := make([]string, 0, len(vals))
	for k := range vals {
		if strings.HasPrefix(k, moduleKeyPrefix) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	known := map[string]modules.Name{}
	for _, n := range modules.All() {
		known[n.Key()] = n
	}
	for _, k := range keys {
		n, ok := known[k]
		if !ok {
			_, err := modules.Parse(k)
			add(err.Error())
			continue
		}
		switch vals[k] {
		case "on":
			s.Modules[n] = true
		case "off":
			s.Modules[n] = false
		case "":
		default:
			add(k + " must be on or off")
		}
	}

	if tcp, udp, err := ParseExtraPorts(vals[KeyExtraPorts]); err != nil {
		add(err.Error())
	} else {
		s.ExtraPorts, s.ExtraUDPPorts = tcp, udp
	}

	if err := s.Validate(); err != nil {
		add(err.Error())
	}
	return s, joinProblems(problems)
}

// quote truncates a value read to 20 characters before quoting it.
func quote(v string) string {
	if r := []rune(v); len(r) > 20 {
		return string(r[:20])
	}
	return v
}

func joinProblems(problems []string) error {
	var uniq []string
	for _, p := range problems {
		for _, m := range strings.Split(p, "; ") {
			if !slices.Contains(uniq, m) {
				uniq = append(uniq, m)
			}
		}
	}
	if len(uniq) == 0 {
		return nil
	}
	return errors.New(strings.Join(uniq, "; "))
}

// extraPortsProblem: the message of an invalid KeyExtraPorts; it never
// quotes the value.
const extraPortsProblem = KeyExtraPorts + " must be a list of ports between 1 and 65535, separated by commas (a UDP port ends with /udp)"

// ParseExtraPorts reads a KeyExtraPorts value: "443,8080/tcp,51820/udp". A
// bare port is TCP. Both lists come back sorted, without duplicates, nil
// when empty.
func ParseExtraPorts(v string) (tcp, udp []int, err error) {
	for _, p := range splitList(strings.TrimSpace(v)) {
		num, proto, hasProto := strings.Cut(p, "/")
		if !hasProto {
			proto = "tcp"
		}
		n, convErr := strconv.Atoi(num)
		if convErr != nil || n < 1 || n > 65535 || !allDigits(num) {
			return nil, nil, errors.New(extraPortsProblem)
		}
		switch strings.ToLower(proto) {
		case "tcp":
			tcp = append(tcp, n)
		case "udp":
			udp = append(udp, n)
		default:
			return nil, nil, errors.New(extraPortsProblem)
		}
	}
	return normalizePorts(tcp), normalizePorts(udp), nil
}

// FormatExtraPorts writes the KeyExtraPorts value: TCP ports bare, then UDP
// ports with "/udp" ("443,8080,51820/udp"); empty when both are.
func FormatExtraPorts(tcp, udp []int) string {
	var out []string
	for _, p := range normalizePorts(tcp) {
		out = append(out, strconv.Itoa(p))
	}
	for _, p := range normalizePorts(udp) {
		out = append(out, strconv.Itoa(p)+"/udp")
	}
	return strings.Join(out, ",")
}

func allDigits(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return s != ""
}

func normalizePorts(in []int) []int {
	out := slices.Clone(in)
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) == 0 {
		return nil
	}
	return out
}

// Validate checks the consistency of the settings. The messages give the key at
// fault and only quote ports that are already validated.
func (s Settings) Validate() error {
	var problems []string
	add := func(m string) { problems = append(problems, m) }

	type bound struct {
		key, label string
		port       int
	}
	// Alphabetical order of the keys: it fixes that of the messages.
	ports := []bound{
		{KeyConsolePort, "console", s.ConsolePort},
		{KeyPoolerPort, "pooler", s.PoolerPort},
		{KeyPostgresPort, "Postgres", s.PostgresPort},
	}
	valid := func(p int) bool { return p >= 1 && p <= 65535 }
	for _, b := range ports {
		if !valid(b.port) {
			add(b.key + " must be an integer between 1 and 65535")
		}
	}
	for i, a := range ports {
		for _, b := range ports[i+1:] {
			if valid(a.port) && a.port == b.port {
				add(fmt.Sprintf("%s and %s are both %d: each component needs its own port", a.key, b.key, a.port))
			}
		}
	}
	if s.Modules.On(modules.Certificate) {
		for _, b := range ports {
			if b.port == 80 {
				add(b.key + " is 80, which the certificate module uses for Let's Encrypt: choose another port or disable the certificate module")
			}
		}
	}
	// The cache port collides with the others only when the cache runs: a
	// server from before the cache may already use 6380 elsewhere.
	cacheOn := s.Modules.On(modules.Cache)
	if !valid(s.CachePort) {
		add(KeyCachePort + " must be an integer between 1 and 65535")
	} else if cacheOn {
		for _, o := range []struct {
			label string
			port  int
		}{
			{"the " + KeyPoolerPort, s.PoolerPort}, {"the " + KeyPostgresPort, s.PostgresPort},
			{"the " + KeyConsolePort, s.ConsolePort}, {"port 80", 80}, {"port 443", 443},
		} {
			if s.CachePort == o.port {
				add(fmt.Sprintf("%s is %d, the same as %s: the cache needs its own port", KeyCachePort, s.CachePort, o.label))
				break
			}
		}
	}
	if s.PoolerPort == 443 {
		add(KeyPoolerPort + " is 443, reserved: choose another port")
	}

	if !s.Modules.On(modules.Certificate) {
		if s.TLSCertFile == "" || s.TLSKeyFile == "" {
			add("the certificate module is disabled: " + KeyTLSCertFile + " and " + KeyTLSKeyFile + " must give the full certificate (chain included) and its key")
		}
		if s.TLSCertFile != "" && !filepath.IsAbs(s.TLSCertFile) {
			add(KeyTLSCertFile + " must be an absolute path")
		}
		if s.TLSKeyFile != "" && !filepath.IsAbs(s.TLSKeyFile) {
			add(KeyTLSKeyFile + " must be an absolute path")
		}
	}

	if !validHour(s.UpdatesHour) {
		add(KeyUpdatesTime + " must be a time HH:MM on a 24 h clock, for example " + modules.DefaultUpdatesHour)
	} else if strings.HasPrefix(s.UpdatesHour, "03:") {
		add(KeyUpdatesTime + " falls during the nightly backup (03:00 to 03:59): choose another time, for example " + modules.DefaultUpdatesHour)
	}

	for _, n := range []struct {
		key string
		v   int
		b   poolsettings.Bound
	}{
		{KeyPoolSize, s.Pool.PoolSize, poolsettings.Bounds.PoolSize},
		{KeyPoolReserve, s.Pool.Reserve, poolsettings.Bounds.Reserve},
		{KeyPoolClients, s.Pool.MaxClients, poolsettings.Bounds.MaxClients},
		{KeyPGMaxConnections, s.Pool.MaxConnections, poolsettings.Bounds.MaxConnections},
	} {
		if n.v < n.b.Min || n.v > n.b.Max {
			add(fmt.Sprintf("%s must be an integer between %d and %d", n.key, n.b.Min, n.b.Max))
		}
	}
	if !slices.Contains(poolsettings.Modes, s.Pool.Mode) {
		add(KeyPoolMode + " must be " + strings.Join(poolsettings.Modes, " or "))
	}

	for _, p := range s.ExtraPorts {
		switch {
		case !valid(p):
			add(extraPortsProblem)
		case p == s.PostgresPort:
			add(fmt.Sprintf("%s contains %d, the Postgres port: Postgres is never opened to the Internet", KeyExtraPorts, p))
		case cacheOn && p == s.CachePort:
			add(fmt.Sprintf("%s contains %d, which is %s: the cache port is opened by the cache module itself", KeyExtraPorts, p, KeyCachePort))
		case p == s.ConsolePort:
			add(fmt.Sprintf("%s contains %d, the console port: the console is never opened to the Internet", KeyExtraPorts, p))
		}
	}
	// Basalith listens only in TCP: no UDP port is reserved.
	for _, p := range s.ExtraUDPPorts {
		if !valid(p) {
			add(extraPortsProblem)
		}
	}
	return joinProblems(problems)
}

// validHour says whether h is a time HH:MM on a 24 h clock, from 00:00 to 23:59.
func validHour(h string) bool {
	if len(h) != 5 || h[2] != ':' {
		return false
	}
	for _, i := range []int{0, 1, 3, 4} {
		if h[i] < '0' || h[i] > '9' {
			return false
		}
	}
	hh, mm := (h[0]-'0')*10+h[1]-'0', (h[3]-'0')*10+h[4]-'0'
	return hh < 24 && mm < 60
}

// Put writes the setting keys into vals (the derived keys and the secrets
// are not part of it). The updates module, BASALITH_UPDATES_TIME,
// BASALITH_UPDATES_NETWORK, BASALITH_UPDATES_REBOOT, the cache keys, BASALITH_POSTGRES_MEMORY and the five pool keys are only written if they
// differ from their default value, and are removed otherwise: a version that does not know them
// refuses an unknown key, and a rollback must be able to reread the
// file.
func (s Settings) Put(vals map[string]string) {
	vals[KeyPublicHost] = s.PublicHost
	vals[KeyACMEEmail] = s.ACMEEmail
	vals[KeyAdminEmail] = s.AdminEmail
	vals[KeyTailscale] = onOff(s.Tailscale)
	vals[KeyPostgresPort] = strconv.Itoa(s.PostgresPort)
	vals[KeyPoolerPort] = strconv.Itoa(s.PoolerPort)
	vals[KeyConsolePort] = strconv.Itoa(s.ConsolePort)
	vals[KeyTLSCertFile] = s.TLSCertFile
	vals[KeyTLSKeyFile] = s.TLSKeyFile
	// Written only when there is a port: an empty key is the default.
	if extra := FormatExtraPorts(s.ExtraPorts, s.ExtraUDPPorts); extra != "" {
		vals[KeyExtraPorts] = extra
	} else {
		delete(vals, KeyExtraPorts)
	}
	for _, n := range modules.All() {
		vals[n.Key()] = onOff(s.Modules.On(n))
	}
	d := DefaultSettings()
	for _, k := range []struct {
		key, val, def string
	}{
		{modules.Updates.Key(), vals[modules.Updates.Key()], onOff(d.Modules.On(modules.Updates))},
		{modules.Cache.Key(), vals[modules.Cache.Key()], onOff(d.Modules.On(modules.Cache))},
		{KeyCachePort, strconv.Itoa(s.CachePort), strconv.Itoa(d.CachePort)},
		{KeyCacheMaxMemory, strconv.FormatInt(s.CacheMaxMemory, 10), "0"},
		{KeyCacheMaxClients, strconv.Itoa(s.CacheMaxClients), strconv.Itoa(d.CacheMaxClients)},
		{KeyPostgresMemory, formatMemory(s.PostgresMemory), formatMemory(0)},
		{KeyUpdatesTime, s.UpdatesHour, d.UpdatesHour},
		{KeyUpdatesNetwork, onOff(s.UpdatesNetwork), onOff(d.UpdatesNetwork)},
		{KeyUpdatesReboot, onOff(s.UpdatesReboot), onOff(d.UpdatesReboot)},
		{KeyPoolSize, strconv.Itoa(s.Pool.PoolSize), strconv.Itoa(d.Pool.PoolSize)},
		{KeyPoolReserve, strconv.Itoa(s.Pool.Reserve), strconv.Itoa(d.Pool.Reserve)},
		{KeyPoolMode, s.Pool.Mode, d.Pool.Mode},
		{KeyPoolClients, strconv.Itoa(s.Pool.MaxClients), strconv.Itoa(d.Pool.MaxClients)},
		{KeyPGMaxConnections, strconv.Itoa(s.Pool.MaxConnections), strconv.Itoa(d.Pool.MaxConnections)},
	} {
		if k.val == k.def {
			delete(vals, k.key)
		} else {
			vals[k.key] = k.val
		}
	}
}

// Values returns the keys that Put writes, plus KeyExtraPorts even when
// empty: Put leaves it out, but the fingerprint keeps it (it does not change
// for a server installed before) and an emptied list is a change to show.
func (s Settings) Values() map[string]string {
	vals := map[string]string{}
	s.Put(vals)
	if _, ok := vals[KeyExtraPorts]; !ok {
		vals[KeyExtraPorts] = ""
	}
	return vals
}

// Digest is the fingerprint of the settings: it changes when a setting changes,
// never when a secret changes.
func (s Settings) Digest() string {
	vals := s.Values()
	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k + "=" + vals[k] + "\n")
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// Expect gives what the user takes care of when the module is
// disabled. For the firewall, it quotes the real ports; empty sshPorts
// gives "SSH" without a number.
func (s Settings) Expect(n modules.Name, sshPorts []int) string {
	if n != modules.Firewall {
		return modules.Describe(n).UserMustDo
	}
	ssh := "SSH"
	if len(sshPorts) > 0 {
		var p []string
		for _, n := range sshPorts {
			p = append(p, strconv.Itoa(n))
		}
		ssh += " (" + strings.Join(p, ", ") + ")"
	}
	return fmt.Sprintf("open the pooler port (%d) and %s yourself in your firewall or your hosting provider's", s.PoolerPort, ssh)
}

// View gives the view of the modules that the console reads: the state of each, and the
// instruction left to the user for each disabled module.
func (s Settings) View(alertChannels []string) modules.View {
	v := modules.View{
		Modules:       map[modules.Name]bool{},
		Expect:        map[modules.Name]string{},
		AlertChannels: alertChannels,
		UpdatesTime:   s.UpdatesHour,
	}
	for _, n := range modules.All() {
		v.Modules[n] = s.Modules.On(n)
		if !s.Modules.On(n) {
			v.Expect[n] = s.Expect(n, nil)
		}
	}
	return v
}
