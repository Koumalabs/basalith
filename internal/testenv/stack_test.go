package testenv

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

func TestStack_Smoke(t *testing.T) {
	s := StartStack(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pg, err := pgx.Connect(ctx, s.AdminDSN)
	require.NoError(t, err)
	defer pg.Close(ctx)
	var one int
	require.NoError(t, pg.QueryRow(ctx, "SELECT 1").Scan(&one))
	require.Equal(t, 1, one)

	cfg, err := pgx.ParseConfig(s.PoolerAdminDSN)
	require.NoError(t, err)
	cfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	pool, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	defer pool.Close(ctx)

	var version string
	require.NoError(t, pool.QueryRow(ctx, "SHOW VERSION").Scan(&version))
	m := regexp.MustCompile(`(\d+)\.(\d+)`).FindStringSubmatch(version)
	require.NotNil(t, m, version)
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	require.True(t, major > 1 || (major == 1 && minor >= 21), "PgBouncer too old: %s", version)

	// Atomic rewrite of projects.ini then RELOAD: the container must see it.
	tmp := filepath.Join(filepath.Dir(s.ProjectsFile), "projects.ini.tmp")
	line := "smoke_migrate = host=postgres port=5432 dbname=postgres pool_mode=session pool_size=3\n"
	require.NoError(t, os.WriteFile(tmp, []byte(line), 0o644))
	require.NoError(t, os.Chmod(tmp, 0o644))
	require.NoError(t, os.Rename(tmp, s.ProjectsFile))
	// Docker Desktop (macOS) propagates host writes with a slight
	// delay: we rerun RELOAD until we see the alias.
	byName := map[string]string{}
	require.Eventually(t, func() bool {
		if _, err := pool.Exec(ctx, "RELOAD"); err != nil {
			return false
		}
		rows, err := pool.Query(ctx, "SHOW DATABASES")
		if err != nil {
			return false
		}
		defer rows.Close()
		byName = map[string]string{}
		for rows.Next() {
			vals, err := rows.Values()
			if err != nil {
				return false
			}
			var name, mode string
			for i, c := range rows.FieldDescriptions() {
				switch c.Name {
				case "name":
					name, _ = vals[i].(string)
				case "pool_mode":
					mode, _ = vals[i].(string)
				}
			}
			byName[name] = mode
		}
		return rows.Err() == nil && byName["smoke_migrate"] != ""
	}, 15*time.Second, 250*time.Millisecond, "alias missing after RELOAD")
	require.Equal(t, "session", byName["smoke_migrate"], "alias missing after RELOAD: %v", byName)
	if mode, ok := byName["*"]; ok {
		require.Equal(t, "transaction", mode)
	}

	require.Equal(t, "postgres", s.BackendHost)
	require.Equal(t, 5432, s.BackendPort)
	require.FileExists(t, s.ProjectsFile)
}
