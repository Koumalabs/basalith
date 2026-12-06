package engine

import (
	"crypto/rand"
	"log/slog"
	"net"
	"net/url"
	"strconv"
)

// Settings groups the configuration for accessing the server.
type Settings struct {
	PublicHost  string
	PoolerPort  int
	SSLMode     string
	ICULocale   string
	BackendHost string
	BackendPort int
	// Logger receives what bootstrap and deletions work around (a project
	// that blocks an internal role). nil: slog.Default().
	Logger *slog.Logger

	// Cache: the Valkey administration of the cache module; nil when the
	// module is off (the cache operations then answer ErrCacheOff).
	Cache CacheAdmin
	// CachePort: the Valkey TLS port that the applications reach.
	CachePort int
	// CachePendingDir: the folder of the pending cache deletes (one empty
	// file per deleted database); empty: no marker is written.
	CachePendingDir string
}

// Credentials holds a project's role and its connection URLs.
type Credentials struct {
	Role, Password, DatabaseURL, DirectURL string
	// Cache: the cache credentials, when Create added one (nil otherwise).
	Cache *CacheCredentials
	// Warning: the database is created, but its cache could not be added.
	// Never an error: the database and its password are what matter.
	Warning string
}

// CacheSettings: what a cache URL needs.
type CacheSettings struct {
	PublicHost string
	Port       int
}

// CacheCredentials: the cache user of a database, its password (shown once),
// REDIS_URL and the prefix its keys must start with.
type CacheCredentials struct {
	User, Password, URL, KeyPrefix string
	// Warning: the cache works with these credentials, but a step after
	// setting them failed (ErrCacheUserSet); empty otherwise.
	Warning string
}

// CacheURL builds REDIS_URL: rediss://<name>:<password>@<publicHost>:<port>.
func CacheURL(s CacheSettings, name, password string) string {
	u := url.URL{
		Scheme: "rediss",
		User:   url.UserPassword(name, password),
		Host:   net.JoinHostPort(s.PublicHost, strconv.Itoa(s.Port)),
	}
	return u.String()
}

// CacheKeyPrefix: the prefix of every key of the cache user name.
func CacheKeyPrefix(name string) string { return name + ":" }

// BuildCacheCredentials builds the cache credentials of database name.
func BuildCacheCredentials(s CacheSettings, name, password string) CacheCredentials {
	return CacheCredentials{User: name, Password: password, URL: CacheURL(s, name, password), KeyPrefix: CacheKeyPrefix(name)}
}

// cacheSettings: the cache settings of the engine.
func (s Settings) cacheSettings() CacheSettings {
	return CacheSettings{PublicHost: s.PublicHost, Port: s.CachePort}
}

const (
	passwordAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	passwordLength   = 32
)

// GeneratePassword returns 32 [A-Za-z0-9] characters, drawn without bias.
func GeneratePassword() (string, error) {
	n := len(passwordAlphabet) // 62
	limit := byte(256 - 256%n) // rejects bytes >= 248 to avoid bias
	out := make([]byte, 0, passwordLength)
	buf := make([]byte, 64)
	for len(out) < passwordLength {
		if _, err := rand.Read(buf); err != nil {
			return "", err
		}
		for _, b := range buf {
			if b >= limit {
				continue
			}
			out = append(out, passwordAlphabet[int(b)%n])
			if len(out) == passwordLength {
				break
			}
		}
	}
	return string(out), nil
}

// poolerURL: connection URL to db through the pooler, as user.
func poolerURL(s Settings, user, password, db string) string {
	u := url.URL{
		Scheme:   "postgresql",
		User:     url.UserPassword(user, password),
		Host:     net.JoinHostPort(s.PublicHost, strconv.Itoa(s.PoolerPort)),
		Path:     "/" + db,
		RawQuery: url.Values{"sslmode": {s.SSLMode}}.Encode(),
	}
	return u.String()
}

// BuildCredentials builds a project's DATABASE_URL and DIRECT_URL.
func BuildCredentials(s Settings, project, password string) Credentials {
	return Credentials{
		Role:        project,
		Password:    password,
		DatabaseURL: poolerURL(s, project, password, project),
		DirectURL:   poolerURL(s, project, password, project+MigrateSuffix),
	}
}

// AccountCredentials: what an account creation returns, once.
// AppURL targets the database through the pooler (transaction mode),
// SessionURL its <database>_migrate alias (session mode, the one pg_dump
// uses), PgDump the backup command ready to copy.
type AccountCredentials struct{ Role, Password, AppURL, SessionURL, PgDump string }

// BuildAccountCredentials builds the credentials of account role on database base,
// like BuildCredentials.
func BuildAccountCredentials(s Settings, base, role, password string) AccountCredentials {
	session := poolerURL(s, role, password, base+MigrateSuffix)
	return AccountCredentials{
		Role:       role,
		Password:   password,
		AppURL:     poolerURL(s, role, password, base),
		SessionURL: session,
		PgDump:     `pg_dump --format=custom --file=` + base + `.dump "` + session + `"`,
	}
}

// ConnectionURLs returns the URLs of project name with PASSWORD in place of the
// password, which Basalith no longer knows (restore by replacement:
// the role's password does not change).
func (e *Engine) ConnectionURLs(name string) Credentials {
	return BuildCredentials(e.settings, name, "PASSWORD")
}
