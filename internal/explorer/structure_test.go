package explorer

import (
	"context"
	"encoding/json"
	"net/url"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/stretchr/testify/require"
)

func relTable(r Relations, schema, name string) *RelTable {
	for i := range r.Tables {
		if r.Tables[i].Schema == schema && r.Tables[i].Name == name {
			return &r.Tables[i]
		}
	}
	return nil
}

func TestRelations(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TYPE status AS ENUM ('open', 'paid')`,
		`CREATE TABLE customers (id bigint PRIMARY KEY, email text NOT NULL)`,
		`CREATE TABLE addresses (id bigint PRIMARY KEY)`,
		`CREATE TABLE orders (
			id bigint PRIMARY KEY,
			customer_id bigint NOT NULL REFERENCES customers (id),
			status status,
			address_id bigint CONSTRAINT orders_address_fk REFERENCES addresses (id)
		)`,
		`CREATE INDEX ON orders (customer_id)`,
		`CREATE VIEW v AS SELECT 1 AS un`,
		`CREATE SCHEMA sales`,
		`CREATE TABLE sales.invoices (id int PRIMARY KEY, order_id bigint REFERENCES public.orders (id))`,
		`CREATE INDEX ON sales.invoices (order_id, id)`,
	)
	r, err := x.Relations(ctx, "app")
	require.NoError(t, err)
	require.False(t, r.Truncated)

	names := []string{}
	for _, tb := range r.Tables {
		names = append(names, tb.Schema+"."+tb.Name)
	}
	require.Equal(t, []string{"public.addresses", "public.customers", "public.orders", "sales.invoices"}, names)

	c := relTable(r, "public", "orders")
	require.NotNil(t, c)
	require.Equal(t, []RelColumn{
		{Name: "id", Type: "bigint", Nullable: false, PrimaryKey: true},
		{Name: "customer_id", Type: "bigint", Nullable: false},
		{Name: "status", Type: "public.status", Nullable: true, Enum: true},
		{Name: "address_id", Type: "bigint", Nullable: true},
	}, c.Columns)
	require.NotNil(t, c.SizeBytes)
	require.Positive(t, *c.SizeBytes)

	fks := map[string]RelForeignKey{}
	for _, fk := range r.ForeignKeys {
		fks[fk.Name] = fk
	}
	require.Len(t, fks, 3)
	require.Equal(t, RelForeignKey{
		Name: "orders_customer_id_fkey", Schema: "public", Table: "orders", Columns: []string{"customer_id"},
		RefSchema: "public", RefTable: "customers", RefColumns: []string{"id"}, Indexed: true,
	}, fks["orders_customer_id_fkey"])
	require.False(t, fks["orders_address_fk"].Indexed)
	// An index that starts with the key's column covers it.
	require.True(t, fks["invoices_order_id_fkey"].Indexed)
	require.Equal(t, "sales", fks["invoices_order_id_fkey"].Schema)

	b, err := json.Marshal(r)
	require.NoError(t, err)
	require.NotContains(t, string(b), ":null")
	require.Contains(t, string(b), `"foreignKeys":[`)
	require.Contains(t, string(b), `"primaryKey":true`)
}

// A key whose index starts with another column is not covered;
// a partial index does not count.
func TestRelations_IndexMustLead(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE p (id int PRIMARY KEY)`,
		`CREATE TABLE a (x int, p_id int REFERENCES p (id))`,
		`CREATE INDEX ON a (x, p_id)`,
		`CREATE TABLE b (p_id int REFERENCES p (id))`,
		`CREATE INDEX ON b (p_id) WHERE p_id > 0`,
	)
	r, err := x.Relations(ctx, "app")
	require.NoError(t, err)
	require.Len(t, r.ForeignKeys, 2)
	for _, fk := range r.ForeignKeys {
		require.False(t, fk.Indexed, fk.Name)
	}
}

func TestRelations_Empty(t *testing.T) {
	_, x, ctx := setup(t)
	r, err := x.Relations(ctx, "app")
	require.NoError(t, err)
	b, err := json.Marshal(r)
	require.NoError(t, err)
	require.Equal(t, `{"tables":[],"foreignKeys":[],"truncated":false}`, string(b))
}

func TestRelations_Truncated(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e, `DO $$ BEGIN FOR i IN 1..2001 LOOP
		EXECUTE format('CREATE TABLE %I (id int)', 't' || i);
	END LOOP; END $$`)
	r, err := x.Relations(ctx, "app")
	require.NoError(t, err)
	require.True(t, r.Truncated)
	require.Len(t, r.Tables, 2000)
}

// A table of another role, on which the project's role has no right,
// is read like the others: the catalog is readable by everyone.
func TestRelations_NoPrivileges(t *testing.T) {
	_, x, ctx, s := setupStack(t)
	admin := adminConn(t, ctx, s.AdminDSN)
	for _, q := range []string{`CREATE ROLE outsider`, `GRANT CREATE ON SCHEMA public TO outsider`} {
		_, err := admin.Exec(ctx, q)
		require.NoError(t, err, q)
	}
	appAdmin := adminConn(t, ctx, dsnFor(s.AdminDSN, "app"))
	for _, q := range []string{
		`CREATE TABLE public.private_t (id int PRIMARY KEY, n int)`,
		`CREATE INDEX ON public.private_t (n)`,
		`ALTER TABLE public.private_t OWNER TO outsider`,
		`REVOKE ALL ON public.private_t FROM PUBLIC`,
	} {
		_, err := appAdmin.Exec(ctx, q)
		require.NoError(t, err, q)
	}
	r, err := x.Relations(ctx, "app")
	require.NoError(t, err)
	require.NotNil(t, relTable(r, "public", "private_t"))
	ix, err := x.Indexes(ctx, "app")
	require.NoError(t, err)
	require.Contains(t, indexByName(ix), "private_t_n_idx")
}

// adminConn opens a superuser connection, closed at the end of the test.
func adminConn(t *testing.T, ctx context.Context, dsn string) *pgx.Conn {
	t.Helper()
	c, err := pgx.Connect(ctx, dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

// dsnFor: the same address, on another database.
func dsnFor(dsn, db string) string {
	u, err := url.Parse(dsn)
	if err != nil {
		panic(err)
	}
	u.Path = "/" + db
	return u.String()
}

func indexByName(l IndexList) map[string]IndexInfo {
	out := map[string]IndexInfo{}
	for _, ix := range l.Indexes {
		out[ix.Name] = ix
	}
	return out
}

func TestIndexes(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE customers (id bigint PRIMARY KEY, email text CONSTRAINT customers_email_key UNIQUE, name text)`,
		`CREATE INDEX customers_lower_email_idx ON customers (lower(email))`,
		`CREATE INDEX customers_name_idx ON customers USING hash (name)`,
		`CREATE INDEX customers_active_idx ON customers (name) WHERE id > 0`,
		`CREATE TABLE stocks (product_id bigint PRIMARY KEY, q int)`,
		`CREATE INDEX stocks_product_id_idx ON stocks (product_id)`,
		`CREATE TABLE payments (id bigint PRIMARY KEY, customer_id bigint REFERENCES customers (id))`,
	)
	l, err := x.Indexes(ctx, "app")
	require.NoError(t, err)
	require.False(t, l.Truncated)
	byName := indexByName(l)

	pk := byName["customers_pkey"]
	require.Equal(t, IndexInfo{
		Schema: "public", Table: "customers", Name: "customers_pkey", Columns: []string{"id"}, Method: "btree",
		Unique: true, Primary: true, BacksConstraint: true, SizeBytes: pk.SizeBytes, Scans: 0,
		Definition: "CREATE UNIQUE INDEX customers_pkey ON public.customers USING btree (id)", Signature: pk.Signature,
	}, pk)
	require.NotNil(t, pk.SizeBytes)
	require.Positive(t, *pk.SizeBytes)
	require.True(t, byName["customers_email_key"].BacksConstraint)
	require.False(t, byName["customers_email_key"].Primary)
	require.Equal(t, []string{"lower(email)"}, byName["customers_lower_email_idx"].Columns)
	require.Equal(t, "hash", byName["customers_name_idx"].Method)
	require.NotNil(t, byName["customers_active_idx"].Predicate)
	require.Equal(t, "(id > 0)", *byName["customers_active_idx"].Predicate)
	require.Nil(t, byName["customers_name_idx"].Predicate)
	require.False(t, byName["stocks_product_id_idx"].Unique)
	require.Equal(t, []string{"product_id"}, byName["stocks_product_id_idx"].Columns)
	// The pg_stat_statements indexes are not there.
	for n := range byName {
		require.NotContains(t, n, "pg_stat_statements")
	}

	require.False(t, l.StatsSince.IsZero())
	require.True(t, l.StatsSince.Before(time.Now().Add(time.Minute)))

	require.Len(t, l.UnindexedForeignKeys, 1)
	require.Equal(t, "payments_customer_id_fkey", l.UnindexedForeignKeys[0].Name)
	require.Equal(t, []string{"customer_id"}, l.UnindexedForeignKeys[0].Columns)

	b, err := json.Marshal(l)
	require.NoError(t, err)
	require.Contains(t, string(b), `"statsSince":"`)
	require.Contains(t, string(b), `"unindexedForeignKeys":[{`)
}

func TestIndexes_ScansCounted(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE t (id int PRIMARY KEY)`,
		`INSERT INTO t SELECT generate_series(1, 1000)`,
		`ANALYZE t`,
		`SET enable_seqscan = off`,
		`SELECT * FROM t WHERE id = 5`,
		`SELECT pg_stat_force_next_flush()`,
	)
	require.Eventually(t, func() bool {
		l, err := x.Indexes(ctx, "app")
		require.NoError(t, err)
		return indexByName(l)["t_pkey"].Scans > 0
	}, 5*time.Second, 100*time.Millisecond)
}

func TestIndexes_Truncated(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e, `DO $$ BEGIN FOR i IN 1..2001 LOOP
		EXECUTE format('CREATE TABLE %I (c int)', 't' || i);
		EXECUTE format('CREATE INDEX ON %I (c)', 't' || i);
	END LOOP; END $$`)
	l, err := x.Indexes(ctx, "app")
	require.NoError(t, err)
	require.True(t, l.Truncated)
	require.Len(t, l.Indexes, 2000)
}

func TestIndexes_Empty(t *testing.T) {
	_, x, ctx := setup(t)
	l, err := x.Indexes(ctx, "app")
	require.NoError(t, err)
	b, err := json.Marshal(l)
	require.NoError(t, err)
	require.NotContains(t, string(b), ":null")
}

func TestFunctions(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE t (id int)`,
		`CREATE FUNCTION pay(montant numeric, devise text DEFAULT 'EUR') RETURNS boolean
		 LANGUAGE plpgsql STABLE SECURITY DEFINER AS $$ BEGIN RETURN montant > 0; END $$`,
		`CREATE PROCEDURE purger() LANGUAGE sql AS $$ DELETE FROM t $$`,
		`CREATE AGGREGATE mysum (int) (SFUNC = int4pl, STYPE = int)`,
	)
	l, err := x.Functions(ctx, "app")
	require.NoError(t, err)
	require.False(t, l.Truncated)
	by := map[string]Function{}
	for _, f := range l.Functions {
		by[f.Name] = f
	}
	require.Len(t, by, 2, "neither aggregate nor pg_stat_statements function")
	p := by["pay"]
	require.Equal(t, "public", p.Schema)
	require.Equal(t, "montant numeric, devise text DEFAULT 'EUR'::text", p.Arguments)
	require.Equal(t, "boolean", p.Result)
	require.Equal(t, "plpgsql", p.Language)
	require.Equal(t, "function", p.Kind)
	require.Equal(t, "stable", p.Volatility)
	require.True(t, p.SecurityDefiner)
	require.Contains(t, p.Definition, "CREATE OR REPLACE FUNCTION public.pay(")
	pr := by["purger"]
	require.Equal(t, "procedure", pr.Kind)
	require.Equal(t, "volatile", pr.Volatility)
	require.False(t, pr.SecurityDefiner)
	require.Equal(t, "", pr.Result)
}

func TestTriggers(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE p (id int PRIMARY KEY)`,
		`CREATE TABLE c (id int, p_id int REFERENCES p (id), upd timestamptz)`,
		`CREATE FUNCTION touch() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN NEW.upd = now(); RETURN NEW; END $$`,
		`CREATE TRIGGER c_touch BEFORE INSERT OR UPDATE ON c FOR EACH ROW EXECUTE FUNCTION touch()`,
		`CREATE FUNCTION trace() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NULL; END $$`,
		`CREATE TRIGGER p_trace AFTER TRUNCATE ON p FOR EACH STATEMENT EXECUTE FUNCTION trace()`,
		`ALTER TABLE p DISABLE TRIGGER p_trace`,
	)
	l, err := x.Triggers(ctx, "app")
	require.NoError(t, err)
	require.Len(t, l.Triggers, 2, "without the foreign key's internal triggers")
	by := map[string]Trigger{}
	for _, tr := range l.Triggers {
		by[tr.Name] = tr
	}
	ct := by["c_touch"]
	require.Equal(t, Trigger{Schema: "public", Table: "c", Name: "c_touch", Timing: "BEFORE", Events: []string{"INSERT", "UPDATE"},
		ForEach: "ROW", FunctionSchema: "public", FunctionName: "touch", FunctionKey: "public.touch()", Enabled: true, Definition: ct.Definition}, ct)
	require.Contains(t, ct.Definition, "CREATE TRIGGER c_touch BEFORE INSERT OR UPDATE ON public.c")
	pt := by["p_trace"]
	require.Equal(t, "AFTER", pt.Timing)
	require.Equal(t, []string{"TRUNCATE"}, pt.Events)
	require.Equal(t, "STATEMENT", pt.ForEach)
	require.False(t, pt.Enabled)
}

func TestTriggerTiming(t *testing.T) {
	require.Equal(t, "INSTEAD OF", triggerTiming(64|1))
	require.Equal(t, "BEFORE", triggerTiming(2))
	require.Equal(t, "AFTER", triggerTiming(0))
	require.Equal(t, []string{"INSERT", "DELETE", "UPDATE", "TRUNCATE"}, triggerEvents(4|8|16|32))
}

func TestTypes(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TYPE status AS ENUM ('open', 'paid')`,
		`ALTER TYPE status ADD VALUE 'draft' BEFORE 'open'`,
		`CREATE DOMAIN email_addr AS text NOT NULL CHECK (VALUE LIKE '%@%')`,
		`CREATE TYPE pair AS (a int, b int)`,
		`CREATE TABLE orders (id int, status status, contact email_addr, history status[])`,
	)
	l, err := x.Types(ctx, "app")
	require.NoError(t, err)
	by := map[string]UserType{}
	for _, ty := range l.Types {
		by[ty.Name] = ty
	}
	require.Len(t, by, 2, "neither composite type nor table type")
	s := by["status"]
	require.Equal(t, "enum", s.Kind)
	require.Equal(t, []string{"draft", "open", "paid"}, s.Values)
	require.Equal(t, []ColumnRef{{Schema: "public", Table: "orders", Column: "status"}, {Schema: "public", Table: "orders", Column: "history"}}, s.UsedBy)
	c := by["email_addr"]
	require.Equal(t, "domain", c.Kind)
	require.Equal(t, "text", c.BaseType)
	require.True(t, c.NotNull)
	require.Equal(t, []string{"CHECK ((VALUE ~~ '%@%'::text))"}, c.Checks)
	require.Equal(t, []ColumnRef{{Schema: "public", Table: "orders", Column: "contact"}}, c.UsedBy)
	require.Equal(t, []string{}, c.Values)
}

func TestExtensions(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e, `CREATE EXTENSION pg_trgm`)
	l, err := x.Extensions(ctx, "app")
	require.NoError(t, err)
	inst := map[string]Extension{}
	for _, ex := range l.Installed {
		inst[ex.Name] = ex
	}
	require.Contains(t, inst, "pg_trgm")
	require.Equal(t, "public", inst["pg_trgm"].Schema)
	require.NotEmpty(t, inst["pg_trgm"].Version)
	require.NotEmpty(t, inst["pg_trgm"].Comment)
	avail := map[string]Extension{}
	for _, ex := range l.Available {
		avail[ex.Name] = ex
	}
	require.NotContains(t, avail, "pg_trgm")
	require.Contains(t, avail, "pgcrypto")
	require.NotEmpty(t, avail["pgcrypto"].Version)
	require.Empty(t, avail["pgcrypto"].Schema)
}

func TestFunctions_Truncated(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e, `DO $$ BEGIN FOR i IN 1..2001 LOOP
		EXECUTE format('CREATE FUNCTION %I() RETURNS int LANGUAGE sql AS ''SELECT 1''', 'f' || i);
	END LOOP; END $$`)
	l, err := x.Functions(ctx, "app")
	require.NoError(t, err)
	require.True(t, l.Truncated)
	require.Len(t, l.Functions, 2000)
}

func TestStructureLists_Empty(t *testing.T) {
	_, x, ctx := setup(t)
	for name, read := range map[string]func() (any, error){
		"functions": func() (any, error) { return x.Functions(ctx, "app") },
		"triggers":  func() (any, error) { return x.Triggers(ctx, "app") },
		"types":     func() (any, error) { return x.Types(ctx, "app") },
	} {
		v, err := read()
		require.NoError(t, err, name)
		b, err := json.Marshal(v)
		require.NoError(t, err)
		require.Equal(t, `{"`+name+`":[],"truncated":false}`, string(b))
	}
}
