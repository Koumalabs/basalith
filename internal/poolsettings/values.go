// Package poolsettings: the connection pool settings (PgBouncer and Postgres), their
// bounds, the connection budget that follows from them and the validation of a
// change (pure, no I/O), as well as reading the settings in
// place in the files (current.go), the console's request (request.go)
// and the result written then read back (result.go).
package poolsettings

import "github.com/basalith/basalith/internal/poolersetup"

// Values: the five settings of the pool that can be changed.
type Values struct {
	PoolSize       int    `json:"size"`
	Reserve        int    `json:"reserve"`
	Mode           string `json:"mode"`
	MaxClients     int    `json:"clients"`
	MaxConnections int    `json:"maxConnections"`
}

// Defaults: the values set at installation.
func Defaults() Values {
	return Values{PoolSize: 10, Reserve: 5, Mode: "transaction", MaxClients: 1000, MaxConnections: 100}
}

// Bound: inclusive bounds of a setting.
type Bound struct {
	Min int `json:"min"`
	Max int `json:"max"`
}

// Bounds: the bounds of each numeric setting.
var Bounds = struct{ PoolSize, Reserve, MaxClients, MaxConnections Bound }{
	PoolSize:       Bound{1, 500},
	Reserve:        Bound{0, 100},
	MaxClients:     Bound{10, 3000},
	MaxConnections: Bound{20, 1000},
}

// Modes: the accepted pool modes.
var Modes = poolersetup.Modes

const (
	// MigratePoolSize: pool size of the <database>_migrate alias.
	MigratePoolSize = 3
	// PoolerNofile: file descriptors available to PgBouncer.
	PoolerNofile = 4096
	// NofileMargin: descriptors kept for the rest (logs, console, TLS).
	NofileMargin = 100
)

// PoolerDiffers: one of the four PgBouncer settings changes.
func (v Values) PoolerDiffers(o Values) bool {
	return v.PoolSize != o.PoolSize || v.Reserve != o.Reserve || v.Mode != o.Mode || v.MaxClients != o.MaxClients
}

// MaxDiffers: Postgres max_connections changes.
func (v Values) MaxDiffers(o Values) bool { return v.MaxConnections != o.MaxConnections }

// MaxDiffers: Postgres max_connections changes.
