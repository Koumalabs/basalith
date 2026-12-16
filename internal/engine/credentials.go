package engine

import (
	"crypto/rand"
	"log/slog"
	"net"
	"net/url"
	"strconv"
	"strings"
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
}

// Credentials holds a project's role and its connection URLs.
type Credentials struct {
	Role, Password, DatabaseURL, DirectURL string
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

// libpqURL adapts a pooler URL for libpq tools (psql, pg_dump, pg_restore):
// with sslmode=verify-full, libpq verifies against ~/.postgresql/root.crt and
// fails when it is missing, unless sslrootcert=system (libpq 16 or later)
// points it to the system's certificates. Only for libpq: node-postgres
// would read "system" as a file name.
func libpqURL(u string) string {
	if strings.HasSuffix(u, "sslmode=verify-full") {
		return u + "&sslrootcert=system"
	}
	return u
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
	session := libpqURL(poolerURL(s, role, password, base+MigrateSuffix))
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
