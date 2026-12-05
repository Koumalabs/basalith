package engine

import (
	"context"
	"errors"
	"fmt"

	"github.com/basalith/basalith/internal/poolsettings"
	"github.com/jackc/pgx/v5"
)

// MigratePoolSize: pool size of the <database>_migrate alias (aliasLine).
const MigratePoolSize = poolsettings.MigratePoolSize

// maxPoolRows bounds SHOW POOLS: one row per (database, user) pair.
const maxPoolRows = 10000

// PoolStat is one row of SHOW POOLS.
type PoolStat struct {
	Database, User                     string
	ClActive, ClWaiting                int
	SvActive, SvIdle, SvUsed, SvTested int
	SvLogin, MaxWait                   int
}

// Pools reads SHOW POOLS on the admin console. Nothing but
// this constant command is sent there.
func (p *PgBouncerPooler) Pools(ctx context.Context) ([]PoolStat, error) {
	var out []PoolStat
	err := p.withAdmin(ctx, func(c *pgx.Conn) error {
		rows, err := c.Query(ctx, "SHOW POOLS")
		if err != nil {
			return err
		}
		defer rows.Close()
		var cols []string
		for _, f := range rows.FieldDescriptions() {
			cols = append(cols, f.Name)
		}
		var all [][]any
		for rows.Next() {
			if len(all) >= maxPoolRows {
				return fmt.Errorf("SHOW POOLS: more than %d rows", maxPoolRows)
			}
			vals, err := rows.Values()
			if err != nil {
				return err
			}
			all = append(all, vals)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		out, err = poolStatsFrom(cols, all)
		return err
	})
	return out, err
}

// poolStatsFrom reads the rows of SHOW POOLS (columns cols). Without a
// database, user, cl_active or cl_waiting column: an error.
func poolStatsFrom(cols []string, rows [][]any) ([]PoolStat, error) {
	idx := map[string]int{}
	for i, c := range cols {
		idx[c] = i
	}
	for _, need := range []string{"database", "user", "cl_active", "cl_waiting"} {
		if _, ok := idx[need]; !ok {
			return nil, errors.New("SHOW POOLS without column " + need + ": PgBouncer version not supported")
		}
	}
	out := make([]PoolStat, 0, len(rows))
	for _, vals := range rows {
		if len(vals) < len(cols) {
			return nil, errors.New("incomplete SHOW POOLS row")
		}
		str := func(k string) string { s, _ := vals[idx[k]].(string); return s }
		num := func(k string) int {
			if i, ok := idx[k]; ok {
				return asInt(vals[i])
			}
			return 0
		}
		out = append(out, PoolStat{
			Database: str("database"), User: str("user"),
			ClActive: num("cl_active"), ClWaiting: num("cl_waiting"),
			SvActive: num("sv_active"), SvIdle: num("sv_idle"), SvUsed: num("sv_used"),
			SvTested: num("sv_tested"), SvLogin: num("sv_login"), MaxWait: num("maxwait"),
		})
	}
	return out, nil
}
