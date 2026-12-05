package poolersetup

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// IniSettings: the pool settings read from pgbouncer.ini.
type IniSettings struct {
	ListenPort         int
	PoolMode           string
	MaxClientConn      int
	DefaultPoolSize    int
	ReservePoolSize    int
	ReservePoolTimeout int // seconds, rounded up
	ServerIdleTimeout  int // seconds: a server connection idle for longer is closed
}

// maxIniBytes bounds the reading of pgbouncer.ini (Basalith writes less than 1 KiB).
const maxIniBytes = 64 << 10

// ParseIni reads the [pgbouncer] section; a missing or unreadable key takes
// the PgBouncer default value.
func ParseIni(b []byte) IniSettings {
	s := IniSettings{PoolMode: "session", MaxClientConn: 100, DefaultPoolSize: 20, ReservePoolSize: 0, ReservePoolTimeout: 5, ServerIdleTimeout: 600}
	section := ""
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, ";") || strings.HasPrefix(l, "#") {
			continue
		}
		if strings.HasPrefix(l, "[") && strings.HasSuffix(l, "]") {
			section = strings.TrimSpace(l[1 : len(l)-1])
			continue
		}
		if section != "pgbouncer" {
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		num := func(dst *int, min int) {
			if n, err := strconv.Atoi(v); err == nil && n >= min {
				*dst = n
			}
		}
		switch k {
		case "listen_port":
			num(&s.ListenPort, 1)
		case "pool_mode":
			if v == "session" || v == "transaction" || v == "statement" {
				s.PoolMode = v
			}
		case "max_client_conn":
			num(&s.MaxClientConn, 1)
		case "default_pool_size":
			num(&s.DefaultPoolSize, 1)
		case "reserve_pool_size":
			num(&s.ReservePoolSize, 0)
		case "server_idle_timeout":
			if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 && f < 1e7 {
				s.ServerIdleTimeout = int(math.Ceil(f))
			}
		case "reserve_pool_timeout":
			if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 && f < 1e6 {
				s.ReservePoolTimeout = int(math.Ceil(f))
			}
		}
	}
	return s
}

// ReadIni reads pgbouncer.ini without following links, a regular file of
// 64 KiB at most, then ParseIni.
func ReadIni(path string) (IniSettings, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return IniSettings{}, fmt.Errorf("reading %s: %w", path, err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return IniSettings{}, fmt.Errorf("reading %s: %w", path, err)
	}
	if !st.Mode().IsRegular() {
		return IniSettings{}, fmt.Errorf("%s is not a regular file", path)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxIniBytes+1))
	if err != nil {
		return IniSettings{}, fmt.Errorf("reading %s: %w", path, err)
	}
	if len(b) > maxIniBytes {
		return IniSettings{}, errors.New(path + " exceeds 64 KiB")
	}
	return ParseIni(b), nil
}
