package poolsettings

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"

	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/system"
)

// maxConfSize caps how much is read from each of the two files (Basalith
// writes less than 1 KiB in each).
const maxConfSize = 64 << 10

// Current: the settings in force in the files, and the digest of the bytes
// they come from.
type Current struct {
	Values  Values
	Digests Digests
}

const reinstall = "run sudo basalith install again"

// readRegular reads a regular file of at most 64 KiB, without following links.
func readRegular(f system.Files, path string) ([]byte, error) {
	fi, err := f.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s is missing: %s", path, reinstall)
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file: %s", path, reinstall)
	}
	if fi.Size() > maxConfSize {
		return nil, fmt.Errorf("%s is larger than 64 KiB: %s", path, reinstall)
	}
	b, err := f.Read(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s is missing: %s", path, reinstall)
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if len(b) > maxConfSize {
		return nil, fmt.Errorf("%s is larger than 64 KiB: %s", path, reinstall)
	}
	return b, nil
}

func digest(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// ReadCurrent reads pgbouncer.ini and basalith.conf: the values and the
// digest of each.
func ReadCurrent(f system.Files) (Current, error) {
	ini, err := readRegular(f, poolersetup.IniPath)
	if err != nil {
		return Current{}, err
	}
	conf, err := readRegular(f, pgsetup.ConfPath)
	if err != nil {
		return Current{}, err
	}
	maxConn, ok := pgsetup.ConfMax(conf)
	if !ok {
		return Current{}, fmt.Errorf("%s does not say max_connections: %s", pgsetup.ConfPath, reinstall)
	}
	s := poolersetup.ParseIni(ini)
	return Current{
		Values:  Values{PoolSize: s.DefaultPoolSize, Reserve: s.ReservePoolSize, Mode: s.PoolMode, MaxClients: s.MaxClientConn, MaxConnections: maxConn},
		Digests: Digests{Ini: digest(ini), Postgres: digest(conf)},
	}, nil
}
