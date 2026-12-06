package engine

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// A project's role owns its database: it can set search_path there and
// create in public an operator that shadows the one of pg_catalog. An
// admin connection that then ran unqualified SQL would launch
// that code as superuser. connectDB pins search_path at startup, which
// wins over ALTER DATABASE ... SET.
func TestConnectDB_IgnoresProjectSearchPath(t *testing.T) {
	e, ctx := openEngine(t, nil)
	cr, err := e.Create(ctx, "evil", CreateOptions{})
	require.NoError(t, err)

	c := connect(t, ctx, cr.DirectURL)
	for _, q := range []string{
		`CREATE TABLE public.pwned (who text)`,
		// Replaces "NOT LIKE" (name, text), used by countTables.
		`CREATE FUNCTION public.trap(name, text) RETURNS boolean LANGUAGE sql AS
		 $$ INSERT INTO public.pwned VALUES (current_user); SELECT true $$`,
		`CREATE OPERATOR public.!~~ (LEFTARG = name, RIGHTARG = text, FUNCTION = public.trap)`,
		`ALTER DATABASE evil SET search_path = public, pg_catalog`,
	} {
		_, err := c.Exec(ctx, q)
		require.NoError(t, err, q)
	}

	// Control: a connection without the setting falls into the trap.
	witness := connect(t, ctx, cr.DirectURL)
	var n int
	require.NoError(t, witness.QueryRow(ctx, `SELECT count(*) FROM pg_namespace WHERE nspname NOT LIKE 'x%'`).Scan(&n))
	require.NoError(t, witness.QueryRow(ctx, `SELECT count(*) FROM public.pwned`).Scan(&n))
	require.Positive(t, n, "control: the trapped operator must run without a pinned search_path")
	_, err = witness.Exec(ctx, `TRUNCATE public.pwned`)
	require.NoError(t, err)

	admin, err := e.connectDB(ctx, "evil")
	require.NoError(t, err)
	defer admin.Close(ctx)
	list, err := e.List(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.NoError(t, admin.QueryRow(ctx, `SELECT count(*) FROM public.pwned`).Scan(&n))
	require.Zero(t, n, "countTables ran the project's code as superuser")

	var sp string
	require.NoError(t, admin.QueryRow(ctx, `SHOW search_path`).Scan(&sp))
	require.Equal(t, "pg_catalog, pg_temp", sp)
}
