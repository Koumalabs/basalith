package cache

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// Info is what the console shows of the cache.
type Info struct {
	UsedMemory   int64
	MaxMemory    int64
	EvictedKeys  int64
	AuthFailures int64 // failed logins since Valkey started
	Clients      int
	Keys         int64 // every database's keys together
}

// Info reads the memory, clients and keys of the cache.
func (a *Admin) Info(ctx context.Context) (Info, error) {
	s, err := a.do(ctx, "INFO", "memory", "stats", "clients", "keyspace").ToString()
	if err != nil {
		return Info{}, fmt.Errorf("read the Valkey INFO: %w", err)
	}
	return parseInfo(s)
}

func parseInfo(s string) (Info, error) {
	var in Info
	for line := range strings.Lines(s) {
		k, v, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok || strings.HasPrefix(k, "#") {
			continue
		}
		var err error
		switch k {
		case "used_memory":
			in.UsedMemory, err = strconv.ParseInt(v, 10, 64)
		case "maxmemory":
			in.MaxMemory, err = strconv.ParseInt(v, 10, 64)
		case "evicted_keys":
			in.EvictedKeys, err = strconv.ParseInt(v, 10, 64)
		case "acl_access_denied_auth":
			in.AuthFailures, err = strconv.ParseInt(v, 10, 64)
		case "connected_clients":
			in.Clients, err = strconv.Atoi(v)
		default:
			// Keyspace lines: db0:keys=12,expires=3,avg_ttl=0...
			if strings.HasPrefix(k, "db") {
				for f := range strings.SplitSeq(v, ",") {
					if n, ok := strings.CutPrefix(f, "keys="); ok {
						var keys int64
						keys, err = strconv.ParseInt(n, 10, 64)
						in.Keys += keys
					}
				}
			}
		}
		if err != nil {
			return Info{}, fmt.Errorf("read the Valkey INFO field %s=%q: %w", k, v, err)
		}
	}
	return in, nil
}
