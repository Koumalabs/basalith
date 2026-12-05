package explorer

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Reread: partitioned tables, exact duplicates, covered keys,
// overloaded functions, replica triggers, locked tables.

func TestIndexes_Partitioned(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE p (id int PRIMARY KEY)`,
		`INSERT INTO p SELECT generate_series(1, 10)`,
		`CREATE TABLE m (id int, k int, p_id int REFERENCES p (id)) PARTITION BY RANGE (id)`,
		`CREATE TABLE m1 PARTITION OF m FOR VALUES FROM (0) TO (500)`,
		`CREATE TABLE m2 PARTITION OF m FOR VALUES FROM (500) TO (2000)`,
		`CREATE INDEX m_k_idx ON m (k)`,
		`CREATE TABLE simple (id int PRIMARY KEY)`,
		`INSERT INTO m SELECT g, g, 1 FROM generate_series(1, 1000) g`,
		`ANALYZE m`,
		`SET enable_seqscan = off`,
		`SELECT * FROM m WHERE k = 5`,
		`SELECT pg_stat_force_next_flush()`,
	)
	require.Eventually(t, func() bool {
		l, err := x.Indexes(ctx, "app")
		require.NoError(t, err)
		return indexByName(l)["m_k_idx"].Scans > 0
	}, 5*time.Second, 100*time.Millisecond, "reads of the child indexes count for the partitioned index")
	l, err := x.Indexes(ctx, "app")
	require.NoError(t, err)
	by := indexByName(l)
	require.True(t, by["m_k_idx"].Partitioned)
	require.NotNil(t, by["m_k_idx"].SizeBytes)
	require.Positive(t, *by["m_k_idx"].SizeBytes, "size of the child indexes")
	require.False(t, by["simple_pkey"].Partitioned)
	require.Len(t, l.UnindexedForeignKeys, 1)
	require.True(t, l.UnindexedForeignKeys[0].Partitioned)

	r, err := x.Relations(ctx, "app")
	require.NoError(t, err)
	for _, fk := range r.ForeignKeys {
		require.True(t, fk.Partitioned, fk.Name)
	}
}

func TestIndexes_SignatureExact(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE t (a text, b text)`,
		`CREATE INDEX i_a ON t (a)`,
		`CREATE INDEX i_a_bis ON t (a)`,
		`CREATE INDEX i_ops ON t (a text_pattern_ops)`,
		`CREATE INDEX i_incl ON t (a) INCLUDE (b)`,
		`CREATE INDEX i_desc ON t (b DESC, a)`,
		`CREATE INDEX i_asc ON t (b, a)`,
		`CREATE INDEX i_part ON t (a) WHERE a <> ''`,
		`CREATE INDEX i_hash ON t USING hash (a)`,
		`CREATE INDEX i_coll ON t (a COLLATE "C")`,
		`CREATE INDEX i_expr ON t (lower(a))`,
		`CREATE INDEX i_expr2 ON t (upper(a))`,
		`CREATE UNIQUE INDEX i_u ON t (b)`,
		`CREATE UNIQUE INDEX i_unnd ON t (b) NULLS NOT DISTINCT`,
	)
	l, err := x.Indexes(ctx, "app")
	require.NoError(t, err)
	by := indexByName(l)
	require.NotEmpty(t, by["i_a"].Signature)
	require.Equal(t, by["i_a"].Signature, by["i_a_bis"].Signature)
	seen := map[string]string{}
	for _, n := range []string{"i_a", "i_ops", "i_incl", "i_desc", "i_asc", "i_part", "i_hash", "i_coll", "i_expr", "i_expr2", "i_u", "i_unnd"} {
		s := by[n].Signature
		require.NotContains(t, seen, s, "%s has the signature of %s", n, seen[s])
		seen[s] = n
	}
}

func TestRelations_CoverNeedsValidBtree(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE p (id int PRIMARY KEY)`,
		`INSERT INTO p VALUES (1)`,
		`CREATE TABLE a (p_id int REFERENCES p (id))`,
		`CREATE INDEX ON a USING brin (p_id)`,
		`CREATE TABLE b (p_id int REFERENCES p (id))`,
		`INSERT INTO b VALUES (1), (1)`,
		`CREATE TABLE h (p_id int REFERENCES p (id))`,
		`CREATE INDEX ON h USING hash (p_id)`,
	)
	c, err := e.ConnectProject(ctx, "app", 30*time.Second)
	require.NoError(t, err)
	_, err = c.Exec(ctx, `CREATE UNIQUE INDEX CONCURRENTLY b_u ON b (p_id)`)
	require.Error(t, err, "duplicates: the index stays invalid")
	c.Close(ctx)

	r, err := x.Relations(ctx, "app")
	require.NoError(t, err)
	got := map[string]bool{}
	for _, fk := range r.ForeignKeys {
		got[fk.Table] = fk.Indexed
	}
	require.Equal(t, map[string]bool{"a": false, "b": false, "h": true}, got)
}

func TestFunctions_Overloads(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE FUNCTION pay(n int) RETURNS int LANGUAGE sql SECURITY DEFINER AS $$ SELECT n $$`,
		`CREATE FUNCTION pay(n int, devise text) RETURNS int LANGUAGE sql SECURITY DEFINER AS $$ SELECT n $$`,
		`CREATE TABLE t (id int)`,
		`CREATE FUNCTION touch() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$`,
		`CREATE FUNCTION touch(x int) RETURNS int LANGUAGE sql AS $$ SELECT x $$`,
		`CREATE TRIGGER t_touch BEFORE INSERT ON t FOR EACH ROW EXECUTE FUNCTION touch()`,
	)
	l, err := x.Functions(ctx, "app")
	require.NoError(t, err)
	keys := []string{}
	for _, f := range l.Functions {
		keys = append(keys, f.Key)
	}
	require.Equal(t, []string{"public.pay(integer)", "public.pay(integer, text)", "public.touch()", "public.touch(integer)"}, keys)

	tl, err := x.Triggers(ctx, "app")
	require.NoError(t, err)
	require.Len(t, tl.Triggers, 1)
	require.Equal(t, "public.touch()", tl.Triggers[0].FunctionKey)
}

func TestTriggers_Firing(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE t (id int)`,
		`CREATE FUNCTION f() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$`,
		`CREATE TRIGGER t_o BEFORE INSERT ON t FOR EACH ROW EXECUTE FUNCTION f()`,
		`CREATE TRIGGER t_a BEFORE INSERT ON t FOR EACH ROW EXECUTE FUNCTION f()`,
		`CREATE TRIGGER t_r BEFORE INSERT ON t FOR EACH ROW EXECUTE FUNCTION f()`,
		`CREATE TRIGGER t_d BEFORE INSERT ON t FOR EACH ROW EXECUTE FUNCTION f()`,
		`ALTER TABLE t ENABLE ALWAYS TRIGGER t_a`,
		`ALTER TABLE t ENABLE REPLICA TRIGGER t_r`,
		`ALTER TABLE t DISABLE TRIGGER t_d`,
	)
	l, err := x.Triggers(ctx, "app")
	require.NoError(t, err)
	got := map[string][2]bool{}
	for _, tr := range l.Triggers {
		got[tr.Name] = [2]bool{tr.Enabled, tr.ReplicaOnly}
	}
	require.Equal(t, map[string][2]bool{"t_o": {true, false}, "t_a": {true, false}, "t_r": {false, true}, "t_d": {false, false}}, got)
}

func TestStructure_LockedTable(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE free (id int PRIMARY KEY)`,
		`CREATE TABLE taken (id int PRIMARY KEY, n int)`,
		`CREATE INDEX taken_n_idx ON taken (n)`,
	)
	c, err := e.ConnectProject(ctx, "app", 60*time.Second)
	require.NoError(t, err)
	defer c.Close(ctx)
	tx, err := c.Begin(ctx)
	require.NoError(t, err)
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `LOCK TABLE taken IN ACCESS EXCLUSIVE MODE`)
	require.NoError(t, err)

	start := time.Now()
	r, err := x.Relations(ctx, "app")
	require.NoError(t, err)
	require.Less(t, time.Since(start), 4*time.Second)
	require.Nil(t, relTable(r, "public", "taken").SizeBytes, "unknown size")
	require.NotNil(t, relTable(r, "public", "free").SizeBytes)

	start = time.Now()
	l, err := x.Indexes(ctx, "app")
	require.NoError(t, err)
	require.Less(t, time.Since(start), 4*time.Second)
	by := indexByName(l)
	require.Nil(t, by["taken_n_idx"].SizeBytes)
	require.Nil(t, by["taken_pkey"].SizeBytes)
	require.True(t, by["taken_n_idx"].Locked)
	require.Equal(t, []string{"n"}, by["taken_n_idx"].Columns)
	require.Equal(t, "", by["taken_n_idx"].Definition)
	require.False(t, by["free_pkey"].Locked)
	require.NotEmpty(t, by["free_pkey"].Definition)
	require.NotNil(t, by["free_pkey"].SizeBytes)
}
