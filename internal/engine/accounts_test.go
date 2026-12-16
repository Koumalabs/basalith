package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	osexec "os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

func TestAccountRoleAndComment(t *testing.T) {
	require.Equal(t, "monapp.backup", AccountRole("monapp", "backup"))
	require.Equal(t, "basalith-account:v2:monapp:read", accountComment("monapp", PresetRead))
	require.Equal(t, "basalith-account:v2:monapp:write", accountComment("monapp", PresetWrite))
	require.Equal(t, "basalith-account:v2:monapp:custom", accountComment("monapp", PresetCustom))
	require.Equal(t, Preset("read"), PresetRead)
	require.Equal(t, "basalith-account-deletion:v2:monapp", deletingAccountComment("monapp"))
	require.Equal(t, "basalith-account-removed:v2", retiredAccountComment)

	base, p, ok := parseAccountComment(accountComment("monapp", PresetCustom))
	require.True(t, ok)
	require.Equal(t, "monapp", base)
	require.Equal(t, PresetCustom, p)
	for _, bad := range []string{"", "basalith:project", "basalith-compte:v2:monapp:lecture",
		"basalith-compte:v1:monapp:read", "basalith-account:v2:monapp:lecture", "basalith-account:v1:monapp:read",
		"basalith-compte:v1:monapp:autre", "basalith-compte:v1::lecture", "basalith-compte:v1:monapp",
		"basalith-account:v2::read", "basalith-account:v2:monapp"} {
		_, _, ok := parseAccountComment(bad)
		require.False(t, ok, bad)
	}
}

func TestAcctAttrsUnsafe(t *testing.T) {
	require.False(t, okRole().Unsafe())
	owns := okRole()
	owns.Owns = true
	require.True(t, owns.Unsafe(), "owner of an object: Unsafe")
	exp := okRole()
	exp.ValidUntil = true
	require.False(t, exp.Unsafe(), "an expiry makes the account modified, not Unsafe")
	require.False(t, exp.compliant())
}

func TestCheckAccountName(t *testing.T) {
	for _, ok := range []string{"a", "a_1", "backup", strings.Repeat("a", 21)} {
		require.NoError(t, checkAccountName(ok), ok)
	}
	for _, bad := range []string{"", "1a", "A", "a.b", "a b", "_a", strings.Repeat("a", 22)} {
		err := checkAccountName(bad)
		require.Error(t, err, bad)
		require.True(t, errors.Is(err, ErrInvalidAccountName), bad)
	}
}

// --- classifyAccount ---------------------------------------------------------

func tbl(schema, name string, s, i, u, d bool) tableFacts {
	return tableFacts{TableGrant: TableGrant{TableRef: TableRef{schema, name}, Select: s, Insert: i, Update: u, Delete: d}}
}

func defaultsFor(p Preset) []defaultFact {
	var out []defaultFact
	for typ, privs := range wantedDefaults(p) {
		for _, priv := range privs {
			out = append(out, defaultFact{ObjType: typ, Priv: priv})
		}
	}
	return out
}

// okRole: attributes that comply with spec § 7.2.
func okRole() acctAttrs { return acctAttrs{CanLogin: true, ConnLimit: 2, Connect: true} }

// intact: facts of a ready-made role without deviation, with two tables.
func intact(p Preset) accountFacts {
	w := p == PresetWrite
	return accountFacts{
		Role:      okRole(),
		Tables:    []tableFacts{tbl("public", "b", true, w, w, w), tbl("app", "a", true, w, w, w)},
		Sequences: []seqFacts{{Schema: "public", Name: "b_id_seq", Select: true, Usage: w, AttachedSchema: "public", AttachedTb: "b"}},
		Schemas:   []schemaFacts{{Name: "public", Usage: true}, {Name: "app", Usage: true}},
		Defaults:  defaultsFor(p),
	}
}

func TestClassifyAccount_Presets(t *testing.T) {
	for _, p := range []Preset{PresetRead, PresetWrite} {
		got, modified, tables := classifyAccount(p, intact(p))
		require.Equal(t, p, got)
		require.False(t, modified)
		require.Nil(t, tables)
	}
	// A database without a table stays intact.
	got, modified, _ := classifyAccount(PresetRead, accountFacts{Role: okRole(), Defaults: defaultsFor(PresetRead)})
	require.Equal(t, PresetRead, got)
	require.False(t, modified)
}

func TestClassifyAccount_Deviations(t *testing.T) {
	cases := map[string]struct {
		preset Preset
		change func(*accountFacts)
	}{
		"read: extra INSERT":             {PresetRead, func(f *accountFacts) { f.Tables[0].Insert = true }},
		"read: missing SELECT":           {PresetRead, func(f *accountFacts) { f.Tables[1].Select = false }},
		"column":                         {PresetRead, func(f *accountFacts) { f.ColumnPriv = true }},
		"grant option":                   {PresetRead, func(f *accountFacts) { f.GrantOption = true }},
		"partition INSERT on read":       {PresetRead, func(f *accountFacts) { f.Partitions = []tableFacts{tbl("public", "p1", true, true, false, false)} }},
		"outside coverage":               {PresetRead, func(f *accountFacts) { f.OutsidePriv = true }},
		"other named (function...)":      {PresetRead, func(f *accountFacts) { f.OtherNamed = true }},
		"other database":                 {PresetRead, func(f *accountFacts) { f.DBExtra = true }},
		"BYPASSRLS role":                 {PresetRead, func(f *accountFacts) { f.Role.BypassRLS = true }},
		"member role":                    {PresetWrite, func(f *accountFacts) { f.Role.Member = true }},
		"role owning an object":          {PresetRead, func(f *accountFacts) { f.Role.Owns = true }},
		"role without LOGIN":             {PresetRead, func(f *accountFacts) { f.Role.CanLogin = false }},
		"password expiry":                {PresetRead, func(f *accountFacts) { f.Role.ValidUntil = true }},
		"role setting":                   {PresetWrite, func(f *accountFacts) { f.Role.Settings = true }},
		"unlimited ceiling":              {PresetRead, func(f *accountFacts) { f.Role.ConnLimit = -1 }},
		"ceiling 21":                     {PresetRead, func(f *accountFacts) { f.Role.ConnLimit = 21 }},
		"without CONNECT":                {PresetRead, func(f *accountFacts) { f.Role.Connect = false }},
		"read: TRUNCATE":                 {PresetRead, func(f *accountFacts) { f.Tables[0].Other = true }},
		"read: sequence USAGE":           {PresetRead, func(f *accountFacts) { f.Sequences[0].Usage = true }},
		"read: sequence UPDATE":          {PresetRead, func(f *accountFacts) { f.Sequences[0].Update = true }},
		"read: sequence without a right": {PresetRead, func(f *accountFacts) { f.Sequences[0].Select = false }},
		"read: schema without USAGE":     {PresetRead, func(f *accountFacts) { f.Schemas[1].Usage = false }},
		"read: schema CREATE":            {PresetRead, func(f *accountFacts) { f.Schemas[0].Create = true }},
		"read: CREATE on the database":   {PresetRead, func(f *accountFacts) { f.DBExtra = true }},
		"read: defaults missing":         {PresetRead, func(f *accountFacts) { f.Defaults = nil }},
		"read: INSERT default":           {PresetRead, func(f *accountFacts) { f.Defaults = append(f.Defaults, defaultFact{ObjType: "r", Priv: "INSERT"}) }},
		"read: functions default":        {PresetRead, func(f *accountFacts) { f.Defaults = append(f.Defaults, defaultFact{ObjType: "f", Priv: "EXECUTE"}) }},
		"read: IN SCHEMA default":        {PresetRead, func(f *accountFacts) { f.Defaults[0].InSchema = true }},
		"read: table default missing":    {PresetRead, func(f *accountFacts) { f.Defaults = without(f.Defaults, "r") }},
		"write: missing DELETE":          {PresetWrite, func(f *accountFacts) { f.Tables[0].Delete = false }},
		"write: sequence without USAGE":  {PresetWrite, func(f *accountFacts) { f.Sequences[0].Usage = false }},
		"write: UPDATE default missing": {PresetWrite, func(f *accountFacts) {
			f.Defaults = append([]defaultFact(nil), f.Defaults...)
			for i, d := range f.Defaults {
				if d.ObjType == "r" && d.Priv == "UPDATE" {
					f.Defaults = append(f.Defaults[:i], f.Defaults[i+1:]...)
					break
				}
			}
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := intact(c.preset)
			c.change(&f)
			got, modified, tables := classifyAccount(c.preset, f)
			require.Equal(t, PresetCustom, got)
			require.True(t, modified)
			require.NotNil(t, tables)
		})
	}
}

func without(ds []defaultFact, typ string) []defaultFact {
	var out []defaultFact
	for _, d := range ds {
		if d.ObjType != typ {
			out = append(out, d)
		}
	}
	return out
}

func TestClassifyAccount_ModifiedTablesAreRealGrants(t *testing.T) {
	f := intact(PresetRead)
	f.Tables[0].Insert = true // public.b
	f.Tables = append(f.Tables, tbl("app", "z", false, false, false, false))
	_, _, tables := classifyAccount(PresetRead, f)
	require.Equal(t, []TableGrant{
		{TableRef: TableRef{"app", "a"}, Select: true},
		{TableRef: TableRef{"public", "b"}, Select: true, Insert: true},
	}, tables) // sorted, without a table with no right
}

func TestClassifyAccount_Custom(t *testing.T) {
	f := accountFacts{
		Role:      okRole(),
		Tables:    []tableFacts{tbl("public", "t", true, true, false, false), tbl("public", "u", false, false, false, false), tbl("app", "w", false, false, false, false)},
		Sequences: []seqFacts{{Schema: "public", Name: "t_id_seq", Select: true, Usage: true, AttachedSchema: "public", AttachedTb: "t"}, {Schema: "public", Name: "u_id_seq", AttachedSchema: "public", AttachedTb: "u"}},
		Schemas:   []schemaFacts{{Name: "public", Usage: true}, {Name: "app"}},
	}
	got, modified, tables := classifyAccount(PresetCustom, f)
	require.Equal(t, PresetCustom, got)
	require.False(t, modified)
	require.Equal(t, []TableGrant{{TableRef: TableRef{"public", "t"}, Select: true, Insert: true}}, tables)

	for name, change := range map[string]func(*accountFacts){
		"default privilege":                  func(f *accountFacts) { f.Defaults = []defaultFact{{ObjType: "r", Priv: "SELECT"}} },
		"TRUNCATE":                           func(f *accountFacts) { f.Tables[0].Other = true },
		"CREATE schema":                      func(f *accountFacts) { f.Schemas[0].Create = true },
		"CREATE/TEMP database":               func(f *accountFacts) { f.DBExtra = true },
		"UPDATE sequence":                    func(f *accountFacts) { f.Sequences[0].Update = true },
		"column":                             func(f *accountFacts) { f.ColumnPriv = true },
		"grant option":                       func(f *accountFacts) { f.GrantOption = true },
		"BYPASSRLS":                          func(f *accountFacts) { f.Role.BypassRLS = true },
		"USAGE schema without a table":       func(f *accountFacts) { f.Schemas[1].Usage = true },
		"schema without USAGE":               func(f *accountFacts) { f.Schemas[0].Usage = false },
		"sequence not attached to an insert": func(f *accountFacts) { f.Sequences[1].Select = true },
		"missing sequence":                   func(f *accountFacts) { f.Sequences[0].Usage = false },
		"orphan sequence":                    func(f *accountFacts) { f.Sequences[1].AttachedTb = ""; f.Sequences[1].Usage = true },
	} {
		g := f
		g.Tables = append([]tableFacts(nil), f.Tables...)
		g.Sequences = append([]seqFacts(nil), f.Sequences...)
		g.Schemas = append([]schemaFacts(nil), f.Schemas...)
		g.Defaults = nil
		change(&g)
		got, modified, _ := classifyAccount(PresetCustom, g)
		require.Equal(t, PresetCustom, got, name)
		require.True(t, modified, name)
	}
}

// --- Integration (Postgres 18, real database) --------------------------------

func TestAccountList_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp")
	require.NoError(t, err)
	_, err = te.Create(ctx, "other")
	require.NoError(t, err)

	// Application objects, created by the owner.
	c, err := te.connectDB(ctx, "monapp")
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close(ctx) })
	for _, q := range []string{
		`SET ROLE monapp`,
		`CREATE TABLE public.t (id serial PRIMARY KEY, v text)`,
		`CREATE VIEW public.vt AS SELECT * FROM public.t`,
		`CREATE SCHEMA app`,
		`CREATE TABLE app.u (id int)`,
		`RESET ROLE`,
	} {
		_, err := c.Exec(ctx, q)
		require.NoError(t, err, q)
	}

	exec := func(qs ...string) {
		t.Helper()
		for _, q := range qs {
			_, err := c.Exec(ctx, q)
			require.NoError(t, err, q)
		}
	}
	mk := func(role, comment string) {
		id := pgx.Identifier{role}.Sanitize()
		exec(`CREATE ROLE `+id+` LOGIN NOINHERIT CONNECTION LIMIT 3`,
			`COMMENT ON ROLE `+id+` IS '`+comment+`'`)
	}
	// A ready-made Read role, as task 2 will set it.
	readOnly := func(role string) {
		id := pgx.Identifier{role}.Sanitize()
		mk(role, accountComment("monapp", PresetRead))
		exec(`GRANT CONNECT ON DATABASE monapp TO `+id,
			`GRANT USAGE ON SCHEMA public, app TO `+id,
			`GRANT SELECT ON ALL TABLES IN SCHEMA public, app TO `+id,
			`REVOKE ALL ON public.pg_stat_statements, public.pg_stat_statements_info FROM `+id,
			`GRANT SELECT ON ALL SEQUENCES IN SCHEMA public, app TO `+id,
			`ALTER DEFAULT PRIVILEGES FOR ROLE monapp GRANT SELECT ON TABLES TO `+id,
			`ALTER DEFAULT PRIVILEGES FOR ROLE monapp GRANT SELECT ON SEQUENCES TO `+id,
			`ALTER DEFAULT PRIVILEGES FOR ROLE monapp GRANT USAGE ON SCHEMAS TO `+id,
			`ALTER DEFAULT PRIVILEGES FOR ROLE monapp GRANT SELECT ON LARGE OBJECTS TO `+id)
	}

	mk("monapp.x", "")                                      // no marker
	mk("monapp.other", accountComment("other", PresetRead)) // marked for another database
	mk("other.y", accountComment("monapp", PresetRead))     // wrong prefix
	mk("monapp.Bad", accountComment("monapp", PresetRead))  // invalid suffix
	mk("monapp.v2", "basalith-compte:v2:monapp:lecture")    // other version
	readOnly("monapp.backup")

	accts, err := te.ListAccounts(ctx, "monapp")
	require.NoError(t, err)
	require.Len(t, accts, 1)
	a := accts[0]
	require.Equal(t, "backup", a.Name)
	require.Equal(t, "monapp.backup", a.Role)
	require.Equal(t, PresetRead, a.Preset)
	require.False(t, a.Modified)
	require.True(t, a.AllTables)
	require.Nil(t, a.Tables)
	require.Equal(t, 3, a.ConnLimit)
	require.Equal(t, 0, a.OpenConnections)

	// Right added by hand: modified outside the console. With USAGE on the
	// sequence: "insert" is an effective right, listed (without it, it is not
	// listed, see TestAccountList_ModifiedShowsEffectiveRights_Integration).
	exec(`GRANT INSERT ON public.t TO "monapp.backup"`, `GRANT USAGE ON SEQUENCE public.t_id_seq TO "monapp.backup"`)
	accts, err = te.ListAccounts(ctx, "monapp")
	require.NoError(t, err)
	require.Len(t, accts, 1)
	a = accts[0]
	require.Equal(t, PresetCustom, a.Preset)
	require.True(t, a.Modified)
	require.False(t, a.AllTables)
	require.Contains(t, a.Tables, TableGrant{TableRef: TableRef{"public", "t"}, Select: true, Insert: true})
	require.Contains(t, a.Tables, TableGrant{TableRef: TableRef{"app", "u"}, Select: true})
	require.Contains(t, a.Tables, TableGrant{TableRef: TableRef{"public", "vt"}, Select: true})

	// Back to the original state: intact again.
	exec(`REVOKE INSERT ON public.t FROM "monapp.backup"`, `REVOKE USAGE ON SEQUENCE public.t_id_seq FROM "monapp.backup"`)
	accts, err = te.ListAccounts(ctx, "monapp")
	require.NoError(t, err)
	require.False(t, accts[0].Modified)

	// One default privilege fewer: modified.
	exec(`ALTER DEFAULT PRIVILEGES FOR ROLE monapp REVOKE USAGE ON SCHEMAS FROM "monapp.backup"`)
	accts, err = te.ListAccounts(ctx, "monapp")
	require.NoError(t, err)
	require.True(t, accts[0].Modified)

	// Custom: a table right is not a deviation.
	mk("monapp.analyst", accountComment("monapp", PresetCustom))
	exec(`GRANT CONNECT ON DATABASE monapp TO "monapp.analyst"`,
		`GRANT USAGE ON SCHEMA public TO "monapp.analyst"`,
		`GRANT SELECT, INSERT ON public.t TO "monapp.analyst"`,
		`GRANT USAGE, SELECT ON SEQUENCE public.t_id_seq TO "monapp.analyst"`)
	accts, err = te.ListAccounts(ctx, "monapp")
	require.NoError(t, err)
	require.Len(t, accts, 2)
	require.Equal(t, "analyst", accts[0].Name) // sorted by name
	p := accts[0]
	require.Equal(t, PresetCustom, p.Preset)
	require.False(t, p.Modified)
	require.Equal(t, []TableGrant{{TableRef: TableRef{"public", "t"}, Select: true, Insert: true}}, p.Tables)
	exec(`GRANT TRUNCATE ON public.t TO "monapp.analyst"`)
	accts, err = te.ListAccounts(ctx, "monapp")
	require.NoError(t, err)
	require.True(t, accts[0].Modified)

	// Open connections: counted by usename.
	exec(`ALTER ROLE "monapp.analyst" PASSWORD 'pw-test-accounts'`)
	pc := connect(t, ctx, directDSN(t, te.stack, "monapp.analyst", "pw-test-accounts", "monapp"))
	require.NotNil(t, pc)
	accts, err = te.ListAccounts(ctx, "monapp")
	require.NoError(t, err)
	require.Equal(t, 1, accts[0].OpenConnections)
	require.Equal(t, 0, accts[1].OpenConnections)

	// Database errors.
	_, err = te.ListAccounts(ctx, "unknown")
	require.ErrorIs(t, err, ErrProjectNotFound)
	_, err = te.ListAccounts(ctx, "postgres")
	require.Error(t, err)
}

func TestAccountTables_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp")
	require.NoError(t, err)
	c, err := te.connectDB(ctx, "monapp")
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close(ctx) })
	for _, q := range []string{
		`SET ROLE monapp`,
		`CREATE TABLE public.b (id int)`,
		`CREATE TABLE public.a (id int) PARTITION BY RANGE (id)`,
		`CREATE TABLE public.a1 PARTITION OF public.a FOR VALUES FROM (0) TO (10)`,
		`CREATE VIEW public.v AS SELECT 1 AS x`,
		`CREATE SEQUENCE public.s`,
		`CREATE SCHEMA app`,
		`CREATE TABLE app.z (id int)`,
		`RESET ROLE`,
	} {
		_, err := c.Exec(ctx, q)
		require.NoError(t, err, q)
	}
	tables, err := te.AccountTables(ctx, "monapp")
	require.NoError(t, err)
	for _, tb := range tables {
		require.NotContains(t, tb.Table, "pg_stat_statements") // extension member
		require.NotContains(t, []string{"pg_catalog", "information_schema"}, tb.Schema)
		require.False(t, strings.HasPrefix(tb.Schema, "pg_toast"), tb.Schema)
	}
	require.Equal(t, []TableRef{{"app", "z"}, {"public", "a"}, {"public", "b"}, {"public", "v"}}, tables)

	_, err = te.AccountTables(ctx, "unknown")
	require.ErrorIs(t, err, ErrProjectNotFound)
}

// A Read account given by hand a right that the spec never gives
// must come out "modified", through each catalog path.
func TestAccountList_StrayPrivileges_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp")
	require.NoError(t, err)
	_, err = te.Create(ctx, "other")
	require.NoError(t, err)
	c, err := te.connectDB(ctx, "monapp")
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close(ctx) })
	exec := func(qs ...string) {
		t.Helper()
		for _, q := range qs {
			_, err := c.Exec(ctx, q)
			require.NoError(t, err, q)
		}
	}
	exec(`SET ROLE monapp`,
		`CREATE TABLE public.t (id serial PRIMARY KEY, v text)`,
		`CREATE TABLE public.p (id int) PARTITION BY RANGE (id)`,
		`CREATE TABLE public.p1 PARTITION OF public.p FOR VALUES FROM (0) TO (10)`,
		`CREATE TABLE public.mine (id int)`,
		`CREATE FUNCTION public.f() RETURNS int LANGUAGE sql SECURITY DEFINER AS 'SELECT 1'`,
		`CREATE TYPE public.ty AS ENUM ('a')`,
		`RESET ROLE`)
	exec(`CREATE ROLE alien_owner`,
		`CREATE TABLE public.alien_p (id int) PARTITION BY RANGE (id)`,
		`ALTER TABLE public.alien_p OWNER TO alien_owner`,
		`CREATE TABLE public.alien_p1 PARTITION OF public.alien_p FOR VALUES FROM (0) TO (10)`,
		`ALTER TABLE public.alien_p1 OWNER TO alien_owner`,
		`CREATE TABLE public.reowned PARTITION OF public.p FOR VALUES FROM (100) TO (110)`,
		`CREATE TABLE public.alien (id int)`, `ALTER TABLE public.alien OWNER TO alien_owner`,
		`CREATE SCHEMA alien_sch AUTHORIZATION alien_owner`,
		// Foreign grandparent: the parent (alien_q1) and the granddaughter (alien_q11)
		// belong to the owner, the grandparent (alien_q) does not. The whole lineage counts.
		`CREATE TABLE public.alien_q (id int) PARTITION BY RANGE (id)`,
		`ALTER TABLE public.alien_q OWNER TO alien_owner`,
		`CREATE TABLE public.alien_q1 PARTITION OF public.alien_q FOR VALUES FROM (0) TO (100) PARTITION BY RANGE (id)`,
		`ALTER TABLE public.alien_q1 OWNER TO monapp`,
		`CREATE TABLE public.alien_q11 PARTITION OF public.alien_q1 FOR VALUES FROM (0) TO (10)`,
		`ALTER TABLE public.alien_q11 OWNER TO monapp`)
	var lo uint32
	require.NoError(t, c.QueryRow(ctx, `SELECT pg_catalog.lo_create(0)`).Scan(&lo))

	readOnly := func(role string) string {
		id := pgx.Identifier{role}.Sanitize()
		exec(`CREATE ROLE `+id+` LOGIN NOINHERIT CONNECTION LIMIT 2`,
			`COMMENT ON ROLE `+id+` IS '`+accountComment("monapp", PresetRead)+`'`,
			`GRANT CONNECT ON DATABASE monapp TO `+id,
			`GRANT USAGE ON SCHEMA public TO `+id,
			`GRANT SELECT ON ALL TABLES IN SCHEMA public TO `+id,
			// views of the extension: outside coverage, so never granted
			`REVOKE ALL ON public.pg_stat_statements, public.pg_stat_statements_info FROM `+id,
			`REVOKE ALL ON public.alien, public.alien_p, public.alien_p1, public.reowned FROM `+id,
			`REVOKE ALL ON public.alien_q, public.alien_q1, public.alien_q11 FROM `+id,
			`GRANT SELECT ON ALL SEQUENCES IN SCHEMA public TO `+id,
			`ALTER DEFAULT PRIVILEGES FOR ROLE monapp GRANT SELECT ON TABLES TO `+id,
			`ALTER DEFAULT PRIVILEGES FOR ROLE monapp GRANT SELECT ON SEQUENCES TO `+id,
			`ALTER DEFAULT PRIVILEGES FOR ROLE monapp GRANT USAGE ON SCHEMAS TO `+id,
			`ALTER DEFAULT PRIVILEGES FOR ROLE monapp GRANT SELECT ON LARGE OBJECTS TO `+id)
		return id
	}
	base := readOnly

	// Reference state: intact despite partition, function, type, objects.
	ref := base("monapp.ref")
	_ = ref
	list := func() map[string]Account {
		accts, err := te.ListAccounts(ctx, "monapp")
		require.NoError(t, err)
		m := map[string]Account{}
		for _, a := range accts {
			m[a.Name] = a
		}
		return m
	}
	got := list()
	// The owner creates a partition after the account: the default
	// privileges apply to it, the account stays intact.
	exec(`SET ROLE monapp`, `CREATE TABLE public.p2 PARTITION OF public.p FOR VALUES FROM (10) TO (20)`, `RESET ROLE`)
	got = list()
	require.False(t, got["ref"].Modified, "reference intact: %+v", got["ref"])
	require.False(t, got["ref"].Unsafe)
	require.True(t, got["ref"].AllTables)

	// Table created after "ref": no reference account has a right on it.
	exec(`SET ROLE monapp`, `CREATE TABLE public.mine2 (id int)`, `RESET ROLE`)
	exec(`REVOKE ALL ON public.mine2 FROM "monapp.ref"`)

	cases := []struct {
		name   string
		sql    func(id string) []string
		unsafe bool
	}{
		{"column", func(id string) []string { return []string{`GRANT INSERT (v) ON public.t TO ` + id} }, false},
		{"grant_option", func(id string) []string { return []string{`GRANT SELECT ON public.t TO ` + id + ` WITH GRANT OPTION`} }, false},
		{"function", func(id string) []string { return []string{`GRANT EXECUTE ON FUNCTION public.f() TO ` + id} }, false},
		{"type", func(id string) []string { return []string{`GRANT USAGE ON TYPE public.ty TO ` + id} }, false},
		{"other_database", func(id string) []string { return []string{`GRANT CONNECT ON DATABASE other TO ` + id} }, false},
		{"partition", func(id string) []string { return []string{`GRANT INSERT ON public.p1 TO ` + id} }, false},
		{"partition_foreign", func(id string) []string { return []string{`GRANT SELECT ON public.alien_p1 TO ` + id} }, false},
		{"partition_reassigned", func(id string) []string {
			return []string{`ALTER TABLE public.reowned OWNER TO alien_owner`, `GRANT SELECT ON public.reowned TO ` + id}
		}, false},
		{"partition_ancestor", func(id string) []string { return []string{`GRANT SELECT ON public.alien_q11 TO ` + id} }, false},
		{"table_foreign", func(id string) []string { return []string{`GRANT INSERT ON public.alien TO ` + id} }, false},
		{"default_other", func(id string) []string {
			return []string{`ALTER DEFAULT PRIVILEGES FOR ROLE alien_owner GRANT SELECT ON TABLES TO ` + id}
		}, false},
		{"schema_not_covered", func(id string) []string { return []string{`GRANT USAGE ON SCHEMA alien_sch TO ` + id} }, false},
		{"extension_view", func(id string) []string { return []string{`GRANT SELECT ON public.pg_stat_statements_info TO ` + id} }, false},
		{"large_object", func(id string) []string {
			return []string{fmt.Sprintf(`GRANT UPDATE ON LARGE OBJECT %d TO %s`, lo, id)}
		}, false},
		{"owns", func(id string) []string { return []string{`ALTER TABLE public.mine2 OWNER TO ` + id} }, true},
		{"member", func(id string) []string { return []string{`GRANT monapp TO ` + id} }, true},
		{"bypassrls", func(id string) []string { return []string{`ALTER ROLE ` + id + ` BYPASSRLS`} }, true},
		{"createdb", func(id string) []string { return []string{`ALTER ROLE ` + id + ` CREATEDB`} }, true},
		{"inherit", func(id string) []string { return []string{`ALTER ROLE ` + id + ` INHERIT`} }, true},
		{"sans_connect", func(id string) []string { return []string{`REVOKE CONNECT ON DATABASE monapp FROM ` + id} }, false},
		{"ceiling", func(id string) []string { return []string{`ALTER ROLE ` + id + ` CONNECTION LIMIT 50`} }, false},
		{"expiration", func(id string) []string { return []string{`ALTER ROLE ` + id + ` VALID UNTIL '2030-01-01'`} }, false},
		{"setting", func(id string) []string { return []string{`ALTER ROLE ` + id + ` SET work_mem = '1MB'`} }, false},
		{"database_setting", func(id string) []string {
			return []string{`ALTER ROLE ` + id + ` IN DATABASE monapp SET statement_timeout = 1`}
		}, false},
	}
	for _, tc := range cases {
		id := base("monapp." + tc.name)
		// mine2 is reassigned by the "owns" case: without this removal, every
		// account would be "modified" by this right that became outside coverage, and not
		// by its own case.
		exec(`REVOKE ALL ON public.mine2 FROM ` + id)
		exec(tc.sql(id)...)
	}
	// Witness created after all the cases: intact, no case spills over onto
	// another account.
	exec(`REVOKE ALL ON public.mine2 FROM ` + base("monapp.witness"))
	got = list()
	require.False(t, got["witness"].Modified, "witness: %+v", got["witness"])
	for _, tc := range cases {
		a, ok := got[tc.name]
		require.True(t, ok, tc.name)
		require.True(t, a.Modified, "%s: %+v", tc.name, a)
		require.Equal(t, PresetCustom, a.Preset, tc.name)
		require.Equal(t, tc.unsafe, a.Unsafe, tc.name)
	}
	require.False(t, got["ref"].Modified, "leak between accounts: %+v", got["ref"])
}

func TestClassifyAccount_Partitions(t *testing.T) {
	// The owner's defaults apply to partitions: the preset's rights are accepted.
	f := intact(PresetRead)
	f.Partitions = []tableFacts{tbl("public", "p1", true, false, false, false), tbl("public", "p2", false, false, false, false)}
	_, modified, _ := classifyAccount(PresetRead, f)
	require.False(t, modified)
	f = intact(PresetWrite)
	f.Partitions = []tableFacts{tbl("public", "p1", true, true, true, true)}
	_, modified, _ = classifyAccount(PresetWrite, f)
	require.False(t, modified)
	// Beyond the preset: deviation.
	f = intact(PresetRead)
	f.Partitions = []tableFacts{tbl("public", "p1", true, false, false, true)}
	_, modified, _ = classifyAccount(PresetRead, f)
	require.True(t, modified)
	// Custom: any right on a partition is a deviation.
	c := accountFacts{Role: okRole(), Partitions: []tableFacts{tbl("public", "p1", true, false, false, false)}}
	_, modified, _ = classifyAccount(PresetCustom, c)
	require.True(t, modified)
}

// --- Creation and change (task 2) --------------------------------------------

// With a domain, libpq (pg_dump) verifies against ~/.postgresql/root.crt
// unless sslrootcert=system: the pg_dump URL and command carry it, the
// application URL does not (node-postgres would read "system" as a file).
func TestBuildAccountCredentials_VerifyFullForLibpq(t *testing.T) {
	s := Settings{PublicHost: "db.example.org", PoolerPort: 6432, SSLMode: "verify-full"}
	c := BuildAccountCredentials(s, "monapp", "monapp.backup", "abc")
	require.Equal(t, "postgresql://monapp.backup:abc@db.example.org:6432/monapp?sslmode=verify-full", c.AppURL)
	require.Equal(t, "postgresql://monapp.backup:abc@db.example.org:6432/monapp_migrate?sslmode=verify-full&sslrootcert=system", c.SessionURL)
	require.Equal(t, `pg_dump --format=custom --file=monapp.dump "`+c.SessionURL+`"`, c.PgDump)
}

func TestBuildAccountCredentials(t *testing.T) {
	s := Settings{PublicHost: "db.example.org", PoolerPort: 6432, SSLMode: "require"}
	c := BuildAccountCredentials(s, "monapp", "monapp.backup", "abc")
	require.Equal(t, "monapp.backup", c.Role)
	require.Equal(t, "abc", c.Password)
	require.Equal(t, "postgresql://monapp.backup:abc@db.example.org:6432/monapp?sslmode=require", c.AppURL)
	require.Equal(t, "postgresql://monapp.backup:abc@db.example.org:6432/monapp_migrate?sslmode=require", c.SessionURL)
	require.Equal(t, `pg_dump --format=custom --file=monapp.dump "`+c.SessionURL+`"`, c.PgDump)
	cfg, err := pgx.ParseConfig(c.AppURL)
	require.NoError(t, err)
	require.Equal(t, "monapp.backup", cfg.User)
}

func TestValidateAccountSpec(t *testing.T) {
	tg := func(s, i bool) TableGrant { return TableGrant{TableRef: TableRef{"public", "t"}, Select: s, Insert: i} }
	ok := []AccountSpec{
		{Name: "reader", Preset: PresetRead, ConnLimit: 1},
		{Name: "writer", Preset: PresetWrite, ConnLimit: 20},
		{Name: "analyst", Preset: PresetCustom, ConnLimit: 2, Tables: []TableGrant{tg(false, true)}},
	}
	for _, s := range ok {
		require.NoError(t, validateAccountSpec(s), s.Name)
	}
	bad := map[string]AccountSpec{
		"name":             {Name: "Mal", Preset: PresetRead, ConnLimit: 2},
		"limit_0":          {Name: "a", Preset: PresetRead, ConnLimit: 0},
		"limit_21":         {Name: "a", Preset: PresetRead, ConnLimit: 21},
		"preset":           {Name: "a", Preset: "admin", ConnLimit: 2},
		"tables_lect":      {Name: "a", Preset: PresetRead, ConnLimit: 2, Tables: []TableGrant{tg(true, false)}},
		"custom_empty":     {Name: "a", Preset: PresetCustom, ConnLimit: 2},
		"custom_without":   {Name: "a", Preset: PresetCustom, ConnLimit: 2, Tables: []TableGrant{tg(false, false)}},
		"custom_duplicate": {Name: "a", Preset: PresetCustom, ConnLimit: 2, Tables: []TableGrant{tg(true, false), tg(false, true)}},
	}
	for name, s := range bad {
		err := validateAccountSpec(s)
		require.ErrorIs(t, err, ErrInvalidAccountSpec, name)
	}
	require.ErrorIs(t, validateAccountSpec(bad["name"]), ErrInvalidAccountName)
}

// accountsByName: ListAccounts indexed by short name.
func accountsByName(t *testing.T, ctx context.Context, e *Engine, base string) map[string]Account {
	t.Helper()
	accts, err := e.ListAccounts(ctx, base)
	require.NoError(t, err)
	m := map[string]Account{}
	for _, a := range accts {
		m[a.Name] = a
	}
	return m
}

// requireIntact: the invariant of task 2. Right after CreateAccount or
// UpdateAccount, ListAccounts reads the account back unmodified, with its preset.
func requireIntact(t *testing.T, ctx context.Context, e *Engine, base, name string, p Preset, connLimit int) Account {
	t.Helper()
	a, ok := accountsByName(t, ctx, e, base)[name]
	require.True(t, ok, "account %s missing from ListAccounts", name)
	require.False(t, a.Modified, "account %s read back modified: %+v", name, a)
	require.False(t, a.Unsafe, name)
	require.Equal(t, p, a.Preset, name)
	require.Equal(t, connLimit, a.ConnLimit, name)
	return a
}

// ownerExec runs qs in base as the owner's role (SET ROLE).
func ownerExec(t *testing.T, ctx context.Context, e *Engine, base string, qs ...string) {
	t.Helper()
	c, err := e.connectDB(ctx, base)
	require.NoError(t, err)
	defer func() { _ = c.Close(ctx) }()
	_, err = c.Exec(ctx, `SET ROLE `+pgx.Identifier{base}.Sanitize())
	require.NoError(t, err)
	for _, q := range qs {
		_, err := c.Exec(ctx, q)
		require.NoError(t, err, q)
	}
}

// superExec runs qs in base as superuser.
func superExec(t *testing.T, ctx context.Context, e *Engine, base string, qs ...string) {
	t.Helper()
	c, err := e.connectDB(ctx, base)
	require.NoError(t, err)
	defer func() { _ = c.Close(ctx) }()
	for _, q := range qs {
		_, err := c.Exec(ctx, q)
		require.NoError(t, err, q)
	}
}

// dialURL opens a connection with a URL returned to the account.
func dialURL(ctx context.Context, u string) (*pgx.Conn, error) {
	cfg, err := pgx.ParseConfig(u)
	if err != nil {
		return nil, err
	}
	cfg.ConnectTimeout = 10 * time.Second
	return pgx.ConnectConfig(ctx, cfg)
}

func mustDialURL(t *testing.T, ctx context.Context, u string) *pgx.Conn {
	t.Helper()
	c, err := dialURL(ctx, u)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

func requireDenied(t *testing.T, err error, what string) {
	t.Helper()
	require.Error(t, err, what)
	var pgErr *pgconn.PgError
	require.True(t, errors.As(err, &pgErr), "%s: %v", what, err)
	require.Equal(t, "42501", pgErr.Code, "%s: %v", what, err) // insufficient_privilege
}

// A varied database: everything the ready-made roles must cover, and what
// they must not touch. The invariant holds for each preset, at creation,
// at each change, and after objects created later.
func TestAccountWrites_Invariant_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp")
	require.NoError(t, err)
	ownerExec(t, ctx, te.Engine, "monapp",
		`CREATE TABLE public.t (id serial PRIMARY KEY, v text)`,
		`CREATE TABLE public.ident (id int GENERATED ALWAYS AS IDENTITY, v text)`,
		`CREATE VIEW public.vt AS SELECT * FROM public.t`,
		`CREATE MATERIALIZED VIEW public.mv AS SELECT 1 AS x`,
		`CREATE TABLE public.p (id int) PARTITION BY RANGE (id)`,
		`CREATE TABLE public.p1 PARTITION OF public.p FOR VALUES FROM (0) TO (10) PARTITION BY RANGE (id)`,
		`CREATE TABLE public.p11 PARTITION OF public.p1 FOR VALUES FROM (0) TO (5)`,
		`CREATE SEQUENCE public.free`,
		`CREATE SCHEMA app`,
		`CREATE TABLE app.u (id bigserial, w text)`,
		`CREATE FUNCTION public.f() RETURNS int LANGUAGE sql SECURITY DEFINER AS 'SELECT 1'`,
		`SELECT pg_catalog.lo_from_bytea(0, 'x'::bytea)`)
	superExec(t, ctx, te.Engine, "monapp",
		`CREATE ROLE alien_owner`,
		`CREATE TABLE public.alien (id int)`, `ALTER TABLE public.alien OWNER TO alien_owner`,
		`CREATE SCHEMA alien_sch AUTHORIZATION alien_owner`)

	tables := []TableGrant{
		{TableRef: TableRef{"public", "t"}, Select: true, Insert: true},
		{TableRef: TableRef{"app", "u"}, Update: true, Delete: true},
		{TableRef: TableRef{"public", "p"}, Select: true},
	}
	specs := []AccountSpec{
		{Name: "reader", Preset: PresetRead, ConnLimit: 2},
		{Name: "writer", Preset: PresetWrite, ConnLimit: 3},
		{Name: "analyst", Preset: PresetCustom, ConnLimit: 4, Tables: tables},
	}
	for _, s := range specs {
		creds, err := te.CreateAccount(ctx, "monapp", s)
		require.NoError(t, err, s.Name)
		require.Equal(t, AccountRole("monapp", s.Name), creds.Role)
		a := requireIntact(t, ctx, te.Engine, "monapp", s.Name, s.Preset, s.ConnLimit)
		if s.Preset == PresetCustom {
			require.ElementsMatch(t, tables, a.Tables)
		} else {
			require.True(t, a.AllTables)
		}
	}

	// Objects created later by the owner.
	ownerExec(t, ctx, te.Engine, "monapp",
		`CREATE TABLE public.late (id serial, v text)`,
		`CREATE TABLE public.p2 PARTITION OF public.p FOR VALUES FROM (10) TO (20)`,
		`CREATE SCHEMA app2`, `CREATE TABLE app2.z (id int GENERATED BY DEFAULT AS IDENTITY)`,
		`SELECT pg_catalog.lo_from_bytea(0, 'y'::bytea)`)
	for _, s := range specs {
		requireIntact(t, ctx, te.Engine, "monapp", s.Name, s.Preset, s.ConnLimit)
	}

	// Each account goes through each preset; the invariant holds at each step.
	order := []AccountSpec{
		{Preset: PresetCustom, ConnLimit: 5, Tables: []TableGrant{{TableRef: TableRef{"app2", "z"}, Insert: true}}},
		{Preset: PresetWrite, ConnLimit: 6},
		{Preset: PresetRead, ConnLimit: 7},
		{Preset: PresetCustom, ConnLimit: 8, Tables: tables},
		{Preset: PresetRead, ConnLimit: 1},
	}
	for _, s0 := range specs {
		for _, u := range order {
			u.Name = s0.Name
			require.NoError(t, te.UpdateAccount(ctx, "monapp", u), "%s → %s", s0.Name, u.Preset)
			requireIntact(t, ctx, te.Engine, "monapp", u.Name, u.Preset, u.ConnLimit)
		}
	}

	// Owner's SECURITY DEFINER: EXECUTE removed from PUBLIC.
	var publicExec bool
	c, err := te.connectDB(ctx, "monapp")
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close(ctx) })
	require.NoError(t, c.QueryRow(ctx, `SELECT pg_catalog.has_function_privilege('public', 'public.f()', 'EXECUTE')`).Scan(&publicExec))
	require.False(t, publicExec)
	var ownerExecOK bool
	require.NoError(t, c.QueryRow(ctx, `SELECT pg_catalog.has_function_privilege('monapp', 'public.f()', 'EXECUTE')`).Scan(&ownerExecOK))
	require.True(t, ownerExecOK, "the owner keeps its right")
}

// Description errors and password absent from the errors.
func TestAccountWrites_Errors_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp")
	require.NoError(t, err)
	ownerExec(t, ctx, te.Engine, "monapp", `CREATE TABLE public.t (id serial, v text)`)
	superExec(t, ctx, te.Engine, "monapp",
		`CREATE ROLE alien_owner`, `CREATE TABLE public.alien (id int)`, `ALTER TABLE public.alien OWNER TO alien_owner`)

	one := []TableGrant{{TableRef: TableRef{"public", "t"}, Select: true}}
	for name, s := range map[string]AccountSpec{
		"name":           {Name: "Mal", Preset: PresetRead, ConnLimit: 2},
		"limit_0":        {Name: "a", Preset: PresetRead, ConnLimit: 0},
		"limit_21":       {Name: "a", Preset: PresetRead, ConnLimit: 21},
		"tables_lecture": {Name: "a", Preset: PresetRead, ConnLimit: 2, Tables: one},
		"custom_empty":   {Name: "a", Preset: PresetCustom, ConnLimit: 2},
		"unknown_table":  {Name: "a", Preset: PresetCustom, ConnLimit: 2, Tables: []TableGrant{{TableRef: TableRef{"public", "missing"}, Select: true}}},
		"not_covered":    {Name: "a", Preset: PresetCustom, ConnLimit: 2, Tables: []TableGrant{{TableRef: TableRef{"public", "alien"}, Select: true}}},
	} {
		_, err := te.CreateAccount(ctx, "monapp", s)
		require.ErrorIs(t, err, ErrInvalidAccountSpec, name)
	}
	var n int
	require.NoError(t, te.admin.QueryRow(ctx, `SELECT count(*) FROM pg_roles WHERE rolname LIKE 'monapp.%'`).Scan(&n))
	require.Zero(t, n, "no role must remain from a refused creation")

	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "a", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)
	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "a", Preset: PresetWrite, ConnLimit: 2})
	require.ErrorIs(t, err, ErrAccountExists)
	// A role of the same name created outside Basalith: also taken.
	_, err = te.admin.Exec(ctx, `CREATE ROLE "monapp.main"`)
	require.NoError(t, err)
	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "main", Preset: PresetRead, ConnLimit: 2})
	require.ErrorIs(t, err, ErrAccountExists)
	// ... and is not an account: UpdateAccount does not touch it.
	err = te.UpdateAccount(ctx, "monapp", AccountSpec{Name: "main", Preset: PresetRead, ConnLimit: 2})
	require.ErrorIs(t, err, ErrAccountNotFound)
	err = te.UpdateAccount(ctx, "monapp", AccountSpec{Name: "absent", Preset: PresetRead, ConnLimit: 2})
	require.ErrorIs(t, err, ErrAccountNotFound)
	// Invalid change: nothing changes.
	err = te.UpdateAccount(ctx, "monapp", AccountSpec{Name: "a", Preset: PresetCustom, ConnLimit: 2,
		Tables: []TableGrant{{TableRef: TableRef{"public", "missing"}, Select: true}}})
	require.ErrorIs(t, err, ErrInvalidAccountSpec)
	requireIntact(t, ctx, te.Engine, "monapp", "a", PresetRead, 2)
	_, err = te.CreateAccount(ctx, "unknown", AccountSpec{Name: "a", Preset: PresetRead, ConnLimit: 2})
	require.ErrorIs(t, err, ErrProjectNotFound)

	// Account changed outside the console with a forbidden attribute: refused.
	_, err = te.admin.Exec(ctx, `ALTER ROLE "monapp.a" BYPASSRLS`)
	require.NoError(t, err)
	err = te.UpdateAccount(ctx, "monapp", AccountSpec{Name: "a", Preset: PresetRead, ConnLimit: 2})
	require.ErrorIs(t, err, ErrAccountUnsafe)
	var bypass bool
	require.NoError(t, te.admin.QueryRow(ctx, `SELECT rolbypassrls FROM pg_roles WHERE rolname = 'monapp.a'`).Scan(&bypass))
	require.True(t, bypass, "a refused account is not silently put back in line")

	// The password appears in no error, even after its generation.
	const pw = "MotDePasseDeTestQuiNeDoitPasFuir"
	te.newPassword = func() (string, error) { return pw, nil }
	defer func() { te.newPassword = GeneratePassword }()
	// Cancellation during a step: the next one does not start, the transaction
	// is rolled back (after the last, nothing checks cancellation anymore).
	for _, st := range []string{stepAccountRole, stepAccountGrant} {
		cctx, cancel := context.WithCancel(ctx)
		te.beforeStep = func(s string) {
			if s == st {
				cancel()
			}
		}
		_, err := te.CreateAccount(cctx, "monapp", AccountSpec{Name: "canceled", Preset: PresetRead, ConnLimit: 2})
		cancel()
		require.ErrorIs(t, err, context.Canceled, st)
		require.NotContains(t, err.Error(), pw, st)
		require.NoError(t, te.admin.QueryRow(ctx, `SELECT count(*) FROM pg_roles WHERE rolname = 'monapp.canceled'`).Scan(&n))
		require.Zero(t, n, "transaction rolled back: no role after \"%s\"", st)
	}
	// Role created outside Basalith between the check and the CREATE ROLE.
	te.beforeStep = func(s string) {
		if s == stepAccountRole {
			_, err := te.admin.Exec(ctx, `CREATE ROLE "monapp.course"`)
			require.NoError(t, err)
		}
	}
	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "course", Preset: PresetRead, ConnLimit: 2})
	te.beforeStep = nil
	require.ErrorIs(t, err, ErrAccountExists)
	require.NotContains(t, err.Error(), pw)
	require.Empty(t, accountsByName(t, ctx, te.Engine, "monapp")["course"].Name, "the foreign role is not marked")
}

// --- Security, through the pooler over TLS, with the returned URLs -----------

// pgDumpRestore runs the PgDump command returned to the account in p.netCtr
// (postgres:18.7 on the PgBouncer network: only the pooler address
// changes, pg_dump of the same major version as the server), then restores the
// backup into the throwaway database target, with pg_restore in the
// Postgres container.
func (p *probeStack) pgDumpRestore(t *testing.T, creds AccountCredentials, target string) {
	t.Helper()
	public := "@" + net.JoinHostPort(p.stack.PoolerHost, strconv.Itoa(p.stack.PoolerPort)) + "/"
	inner := "@" + net.JoinHostPort("127.0.0.1", strconv.Itoa(p.stack.PoolerInternalPort)) + "/"
	require.Contains(t, creds.PgDump, public)
	cmd := strings.Replace(creds.PgDump, public, inner, 1)
	var dump, stderr bytes.Buffer
	run := osexec.CommandContext(p.ctx, "docker", "exec", p.netCtr, "bash", "-c",
		"cd /tmp && "+cmd+" && cat "+probeBase+".dump")
	run.Stdout, run.Stderr = &dump, &stderr
	require.NoError(t, run.Run(), "pg_dump: %s", stderr.String())
	require.True(t, bytes.HasPrefix(dump.Bytes(), []byte("PGDMP")), "custom format backup expected")

	_, err := p.admin.Exec(p.ctx, `CREATE DATABASE `+pgx.Identifier{target}.Sanitize())
	require.NoError(t, err)
	stderr.Reset()
	restore := osexec.CommandContext(p.ctx, "docker", "exec", "-i", p.stack.PostgresContainer,
		"pg_restore", "-U", "postgres", "--no-owner", "--no-acl", "--exit-on-error", "-d", target)
	restore.Stdin, restore.Stderr = &dump, &stderr
	require.NoError(t, restore.Run(), "pg_restore: %s", stderr.String())
}

func execAll(t *testing.T, ctx context.Context, c *pgx.Conn, qs ...string) {
	t.Helper()
	for _, q := range qs {
		_, err := c.Exec(ctx, q)
		require.NoError(t, err, q)
	}
}

func TestAccountRead_ThroughPooler_Integration(t *testing.T) {
	p := startProbe(t)
	ctx := p.ctx
	_, err := p.Create(ctx, "other")
	require.NoError(t, err)
	app := p.mustDial(t, probeBase, p.ownerPw, probeBase)
	execAll(t, ctx, app,
		`CREATE TABLE public.early (id int)`, `INSERT INTO public.early VALUES (1)`,
		`CREATE TABLE public.part (id int) PARTITION BY RANGE (id)`,
		`CREATE TABLE public.part1 PARTITION OF public.part FOR VALUES FROM (0) TO (10)`,
		`INSERT INTO public.part VALUES (1)`,
		`SELECT pg_catalog.lo_from_bytea(0, 'early'::bytea)`,
		`CREATE FUNCTION public.write_fn() RETURNS void LANGUAGE sql SECURITY DEFINER AS 'INSERT INTO public.early VALUES (99)'`)

	creds, err := p.CreateAccount(ctx, probeBase, AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 3})
	require.NoError(t, err)
	require.Equal(t, "monapp.reader", creds.Role)
	require.NotEmpty(t, creds.Password)
	requireIntact(t, ctx, p.Engine, probeBase, "reader", PresetRead, 3)

	// Table created by the owner after the account.
	execAll(t, ctx, app, `CREATE TABLE public.late (id serial, v text)`, `INSERT INTO public.late (v) VALUES ('late')`,
		`CREATE TABLE public.part2 PARTITION OF public.part FOR VALUES FROM (10) TO (20)`,
		`INSERT INTO public.part VALUES (11)`,
		`SELECT pg_catalog.lo_from_bytea(0, 'late'::bytea)`)
	requireIntact(t, ctx, p.Engine, probeBase, "reader", PresetRead, 3)

	acct := mustDialURL(t, ctx, creds.AppURL)
	var n int
	require.NoError(t, acct.QueryRow(ctx, `SELECT count(*) FROM public.early`).Scan(&n))
	require.Equal(t, 1, n)
	var v string
	require.NoError(t, acct.QueryRow(ctx, `SELECT v FROM public.late`).Scan(&v))
	require.Equal(t, "late", v)
	for _, q := range []string{
		`INSERT INTO public.early VALUES (2)`,
		`UPDATE public.early SET id = 3`,
		`DELETE FROM public.early`,
		`TRUNCATE public.early`,
		`INSERT INTO public.late (v) VALUES ('non')`,
		`CREATE TABLE public.x (id int)`,
		`CREATE TEMP TABLE tmp (id int)`,
		`SELECT public.write_fn()`, // owner's SECURITY DEFINER, existing before the account
	} {
		_, err := acct.Exec(ctx, q)
		requireDenied(t, err, q)
	}
	require.NoError(t, app.QueryRow(ctx, `SELECT count(*) FROM public.early`).Scan(&n))
	require.Equal(t, 1, n, "nothing was written")

	// Another database of the server: refused.
	other := strings.Replace(creds.AppURL, "/"+probeBase+"?", "/other?", 1)
	require.NotEqual(t, creds.AppURL, other)
	if c, err := dialURL(ctx, other); err == nil {
		_ = c.Close(ctx)
		t.Fatal("connection to another database accepted")
	} else {
		require.ErrorContains(t, err, "permission denied")
	}

	// The backup through the session (_migrate alias) restores, with the table
	// created after the account.
	p.pgDumpRestore(t, creds, "throwaway")
	jc := connect(t, ctx, directDSN(t, p.stack, "postgres", superPw(t, p.stack), "throwaway"))
	require.NoError(t, jc.QueryRow(ctx, `SELECT v FROM public.late`).Scan(&v))
	require.Equal(t, "late", v)
	require.NoError(t, jc.QueryRow(ctx, `SELECT count(*) FROM public.early`).Scan(&n))
	require.Equal(t, 1, n)
	require.NoError(t, jc.QueryRow(ctx, `SELECT count(*) FROM public.part`).Scan(&n))
	require.Equal(t, 2, n, "partitions from before and after the account")
	require.NoError(t, jc.QueryRow(ctx, `SELECT count(*) FROM pg_catalog.pg_largeobject_metadata`).Scan(&n))
	require.Equal(t, 2, n, "large objects from before and after the account")
}

func TestAccountWriteCustomCap_ThroughPooler_Integration(t *testing.T) {
	p := startProbe(t)
	ctx := p.ctx
	app := p.mustDial(t, probeBase, p.ownerPw, probeBase)
	execAll(t, ctx, app,
		`CREATE TABLE public.chosen_table (id serial PRIMARY KEY, v text)`,
		`CREATE TABLE public.discarded (id int)`, `INSERT INTO public.discarded VALUES (1)`)

	// Write: table created after, with identity and serial.
	w, err := p.CreateAccount(ctx, probeBase, AccountSpec{Name: "writer", Preset: PresetWrite, ConnLimit: 2})
	require.NoError(t, err)
	requireIntact(t, ctx, p.Engine, probeBase, "writer", PresetWrite, 2)
	execAll(t, ctx, app, `CREATE TABLE public.w (id int GENERATED ALWAYS AS IDENTITY, n serial, v text)`)
	requireIntact(t, ctx, p.Engine, probeBase, "writer", PresetWrite, 2)
	wc := mustDialURL(t, ctx, w.AppURL)
	var id, num int
	require.NoError(t, wc.QueryRow(ctx, `INSERT INTO public.w (v) VALUES ('a') RETURNING id, n`).Scan(&id, &num))
	execAll(t, ctx, wc, `UPDATE public.w SET v = 'b' WHERE id = 1`, `DELETE FROM public.w WHERE id = 1`)
	for _, q := range []string{
		`TRUNCATE public.w`,
		`ALTER TABLE public.w ADD COLUMN x int`,
		`CREATE TABLE public.x (id int)`,
		`DROP TABLE public.w`,
	} {
		_, err := wc.Exec(ctx, q)
		requireDenied(t, err, q)
	}

	// Custom: one chosen table, read and insert.
	c, err := p.CreateAccount(ctx, probeBase, AccountSpec{Name: "analyst", Preset: PresetCustom, ConnLimit: 2,
		Tables: []TableGrant{{TableRef: TableRef{"public", "chosen_table"}, Select: true, Insert: true}}})
	require.NoError(t, err)
	requireIntact(t, ctx, p.Engine, probeBase, "analyst", PresetCustom, 2)
	execAll(t, ctx, app, `CREATE TABLE public.late (id int)`)
	requireIntact(t, ctx, p.Engine, probeBase, "analyst", PresetCustom, 2)
	cc := mustDialURL(t, ctx, c.AppURL)
	require.NoError(t, cc.QueryRow(ctx, `INSERT INTO public.chosen_table (v) VALUES ('x') RETURNING id`).Scan(&id))
	var v string
	require.NoError(t, cc.QueryRow(ctx, `SELECT v FROM public.chosen_table WHERE id = $1`, id).Scan(&v))
	for _, q := range []string{
		`SELECT * FROM public.discarded`,
		`SELECT * FROM public.late`,
		`UPDATE public.chosen_table SET v = 'y'`,
		`DELETE FROM public.chosen_table`,
	} {
		_, err := cc.Exec(ctx, q)
		requireDenied(t, err, q)
	}

	// Ceiling: the 2nd direct connection to Postgres is refused.
	cap1, err := p.CreateAccount(ctx, probeBase, AccountSpec{Name: "ceiling", Preset: PresetRead, ConnLimit: 1})
	require.NoError(t, err)
	requireIntact(t, ctx, p.Engine, probeBase, "ceiling", PresetRead, 1)
	dsn := directDSN(t, p.stack, cap1.Role, cap1.Password, probeBase)
	first := connect(t, ctx, dsn)
	require.NotNil(t, first)
	if second, err := dialURL(ctx, dsn); err == nil {
		_ = second.Close(ctx)
		t.Fatal("2nd connection accepted despite CONNECTION LIMIT 1")
	} else {
		require.ErrorContains(t, err, "too many connections for role")
	}
}

func TestAccountUpdate_ThroughPooler_Integration(t *testing.T) {
	p := startProbe(t)
	ctx := p.ctx
	app := p.mustDial(t, probeBase, p.ownerPw, probeBase)
	execAll(t, ctx, app,
		`CREATE TABLE public.kept (id int)`, `INSERT INTO public.kept VALUES (1)`,
		`CREATE TABLE public.p (id int) PARTITION BY RANGE (id)`,
		`CREATE TABLE public.p1 PARTITION OF public.p FOR VALUES FROM (0) TO (10)`)
	creds, err := p.CreateAccount(ctx, probeBase, AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)
	requireIntact(t, ctx, p.Engine, probeBase, "reader", PresetRead, 2)
	acct := mustDialURL(t, ctx, creds.AppURL)
	toCustom := AccountSpec{Name: "reader", Preset: PresetCustom, ConnLimit: 4,
		Tables: []TableGrant{{TableRef: TableRef{"public", "kept"}, Select: true}}}

	// Failure in the middle (rights removed and new rights set, not yet
	// committed): the previous rights stay intact.
	cctx, cancel := context.WithCancel(ctx)
	reached := false
	p.beforeStep = func(s string) {
		if s == stepAccountGrant {
			reached = true
			cancel()
		}
	}
	err = p.UpdateAccount(cctx, probeBase, toCustom)
	p.beforeStep = nil
	cancel()
	require.True(t, reached)
	require.ErrorIs(t, err, context.Canceled)
	requireIntact(t, ctx, p.Engine, probeBase, "reader", PresetRead, 2)
	execAll(t, ctx, app, `CREATE TABLE public.late1 (id int)`)
	execAll(t, ctx, acct, `SELECT * FROM public.late1`, `SELECT * FROM public.p1`)

	// Read to Custom: default privileges removed.
	require.NoError(t, p.UpdateAccount(ctx, probeBase, toCustom))
	a := requireIntact(t, ctx, p.Engine, probeBase, "reader", PresetCustom, 4)
	require.Equal(t, toCustom.Tables, a.Tables)
	execAll(t, ctx, app, `CREATE TABLE public.late2 (id int)`,
		`CREATE TABLE public.p2 PARTITION OF public.p FOR VALUES FROM (10) TO (20)`)
	requireIntact(t, ctx, p.Engine, probeBase, "reader", PresetCustom, 4)
	execAll(t, ctx, acct, `SELECT * FROM public.kept`)
	for _, q := range []string{`SELECT * FROM public.late2`, `SELECT * FROM public.late1`,
		`SELECT * FROM public.p`, `SELECT * FROM public.p1`, `SELECT * FROM public.p2`} {
		_, err := acct.Exec(ctx, q)
		requireDenied(t, err, q)
	}

	// Custom to Write: all the tables again.
	require.NoError(t, p.UpdateAccount(ctx, probeBase, AccountSpec{Name: "reader", Preset: PresetWrite, ConnLimit: 2}))
	requireIntact(t, ctx, p.Engine, probeBase, "reader", PresetWrite, 2)
	execAll(t, ctx, acct, `INSERT INTO public.late2 VALUES (1)`, `SELECT * FROM public.p2`)
}

// UpdateAccount puts back in line an account changed outside the console (except
// Unsafe and owner, refused): the full revocation removes any named
// right that ListAccounts sees, even granted by a third party.
func TestAccountUpdate_RepairsStrayPrivileges_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp")
	require.NoError(t, err)
	_, err = te.Create(ctx, "other")
	require.NoError(t, err)
	ownerExec(t, ctx, te.Engine, "monapp",
		`CREATE TABLE public.t (id serial PRIMARY KEY, v text)`,
		`CREATE TABLE public.p (id int) PARTITION BY RANGE (id)`,
		`CREATE TABLE public.p1 PARTITION OF public.p FOR VALUES FROM (0) TO (10)`,
		`CREATE FUNCTION public.f() RETURNS int LANGUAGE sql AS 'SELECT 1'`,
		`CREATE TYPE public.ty AS ENUM ('a')`,
		`CREATE DOMAIN public.dom AS int`,
		`CREATE SCHEMA app`,
		`CREATE TABLE public.mine (id int)`)
	superExec(t, ctx, te.Engine, "monapp",
		`CREATE ROLE alien_owner`, `CREATE ROLE outsider`,
		`CREATE TABLE public.alien (id int)`, `ALTER TABLE public.alien OWNER TO alien_owner`,
		`CREATE SCHEMA alien_sch AUTHORIZATION alien_owner`)
	var lo uint32
	c, err := te.connectDB(ctx, "monapp")
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close(ctx) })
	require.NoError(t, c.QueryRow(ctx, `SELECT pg_catalog.lo_create(0)`).Scan(&lo))

	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)
	id := `"monapp.reader"`
	superExec(t, ctx, te.Engine, "monapp",
		`GRANT INSERT (v) ON public.t TO `+id,
		`GRANT SELECT ON public.t TO `+id+` WITH GRANT OPTION`,
		`GRANT TRUNCATE ON public.t TO `+id,
		`GRANT UPDATE ON SEQUENCE public.t_id_seq TO `+id,
		`GRANT INSERT ON public.p1 TO `+id,
		`GRANT INSERT ON public.alien TO `+id,
		`GRANT SELECT ON public.pg_stat_statements_info TO `+id,
		`GRANT EXECUTE ON FUNCTION public.f() TO `+id,
		`GRANT USAGE ON TYPE public.ty TO `+id,
		`GRANT USAGE ON DOMAIN public.dom TO `+id,
		`GRANT USAGE ON LANGUAGE plpgsql TO `+id,
		`GRANT SET ON PARAMETER work_mem TO `+id,
		fmt.Sprintf(`GRANT UPDATE ON LARGE OBJECT %d TO %s`, lo, id),
		`GRANT USAGE ON SCHEMA alien_sch TO `+id,
		`GRANT CREATE ON SCHEMA public TO `+id,
		`GRANT CREATE, TEMP ON DATABASE monapp TO `+id,
		`GRANT CONNECT ON DATABASE other TO `+id,
		`ALTER DEFAULT PRIVILEGES FOR ROLE alien_owner GRANT SELECT ON TABLES TO `+id,
		`ALTER DEFAULT PRIVILEGES FOR ROLE monapp IN SCHEMA app GRANT INSERT ON TABLES TO `+id,
		`ALTER DEFAULT PRIVILEGES FOR ROLE monapp GRANT EXECUTE ON FUNCTIONS TO `+id,
		`ALTER DEFAULT PRIVILEGES FOR ROLE monapp REVOKE USAGE ON SCHEMAS FROM `+id,
		// Granted by a third party, who holds the owner's GRANT OPTION.
		`GRANT DELETE, UPDATE (id) ON public.mine TO outsider WITH GRANT OPTION`,
		`SET ROLE outsider`, `GRANT DELETE, UPDATE (id) ON public.mine TO `+id, `RESET ROLE`,
		// Login kept (NOLOGIN, CONNECT removed, expiry or limit 0
		// are refused: TestAccount_LoginRemovedRefused_Integration).
		`ALTER ROLE `+id+` CONNECTION LIMIT 50`,
		`ALTER ROLE `+id+` SET work_mem = '1MB'`,
		`ALTER ROLE `+id+` IN DATABASE monapp SET statement_timeout = 1000`,
		`ALTER ROLE `+id+` IN DATABASE other SET work_mem = '2MB'`)
	a := accountsByName(t, ctx, te.Engine, "monapp")["reader"]
	require.True(t, a.Modified)
	require.False(t, a.Unsafe)
	require.False(t, a.LoginRemoved)

	require.NoError(t, te.UpdateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2}))
	requireIntact(t, ctx, te.Engine, "monapp", "reader", PresetRead, 2)
	var left int
	require.NoError(t, c.QueryRow(ctx, `SELECT count(*) FROM pg_catalog.pg_class c, pg_catalog.aclexplode(c.relacl) a
WHERE c.relname = 'mine' AND a.grantee = '"monapp.reader"'::regrole`).Scan(&left))
	require.Equal(t, 1, left, "only SELECT, from the owner, remains on mine")
	var canLogin bool
	require.NoError(t, te.admin.QueryRow(ctx, `SELECT rolcanlogin FROM pg_roles WHERE rolname = 'monapp.reader'`).Scan(&canLogin))
	require.True(t, canLogin)
	var settings int
	require.NoError(t, te.admin.QueryRow(ctx, `SELECT count(*) FROM pg_db_role_setting WHERE setrole = (SELECT oid FROM pg_roles WHERE rolname = 'monapp.reader')`).Scan(&settings))
	require.Zero(t, settings, "role settings removed")
	var validInfinity bool
	require.NoError(t, te.admin.QueryRow(ctx, `SELECT rolvaliduntil = 'infinity' FROM pg_roles WHERE rolname = 'monapp.reader'`).Scan(&validInfinity))
	require.True(t, validInfinity)

	// Owner of an object: refused, nothing changes.
	superExec(t, ctx, te.Engine, "monapp", `ALTER TABLE public.mine OWNER TO `+id)
	err = te.UpdateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetWrite, ConnLimit: 2})
	require.ErrorIs(t, err, ErrAccountUnsafe)
	a = accountsByName(t, ctx, te.Engine, "monapp")["reader"]
	require.True(t, a.Modified)
	require.True(t, a.Unsafe, "owner of an object: Unsafe")
	var marked string
	require.NoError(t, te.admin.QueryRow(ctx, `SELECT shobj_description(oid, 'pg_authid') FROM pg_roles WHERE rolname = 'monapp.reader'`).Scan(&marked))
	require.Equal(t, accountComment("monapp", PresetRead), marked)
}

// --- Concurrency with the owner (re-read, round 1) ---------------------------

// ownerConn: connection of the owner (SET ROLE), bounded by
// statement_timeout so that a blocking wait fails instead of hanging.
func ownerConn(t *testing.T, ctx context.Context, e *Engine, base string) *pgx.Conn {
	t.Helper()
	c, err := e.connectDB(ctx, base)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	execAll(t, ctx, c, `SET ROLE `+pgx.Identifier{base}.Sanitize(), `SET statement_timeout = '20s'`)
	return c
}

func hasPriv(t *testing.T, ctx context.Context, e *testEngine, role, table, priv string) bool {
	t.Helper()
	c, err := e.connectDB(ctx, "monapp")
	require.NoError(t, err)
	defer func() { _ = c.Close(ctx) }()
	var ok bool
	require.NoError(t, c.QueryRow(ctx, `SELECT pg_catalog.has_table_privilege($1::text, $2::text, $3::text)`,
		role, table, priv).Scan(&ok))
	return ok
}

// I1: a table created by the owner during the transaction gets the
// old default privileges and is missing from the list of covered objects.
// The re-read after COMMIT must catch both ways.
func TestAccountWrites_ConcurrentCreateTable_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp")
	require.NoError(t, err)
	ownerExec(t, ctx, te.Engine, "monapp", `CREATE TABLE public.t (id int)`)
	owner := ownerConn(t, ctx, te.Engine, "monapp")
	once := func(sql string) func(string) {
		done := false
		return func(s string) {
			if s == stepAccountDefiner && !done {
				done = true
				_, err := owner.Exec(ctx, sql)
				require.NoError(t, err, sql)
			}
		}
	}

	// Read creation: the table created during the transaction is readable.
	te.beforeStep = once(`CREATE TABLE public.pendant_creation (id int)`)
	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	te.beforeStep = nil
	require.NoError(t, err)
	requireIntact(t, ctx, te.Engine, "monapp", "reader", PresetRead, 2)
	require.True(t, hasPriv(t, ctx, te, "monapp.reader", "public.pendant_creation", "SELECT"))

	// Read to Custom: the table created during the transaction is not
	// readable (it would have kept the SELECT of the old defaults).
	te.beforeStep = once(`CREATE TABLE public.pendant_modif (id int)`)
	err = te.UpdateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetCustom, ConnLimit: 2,
		Tables: []TableGrant{{TableRef: TableRef{"public", "t"}, Select: true}}})
	te.beforeStep = nil
	require.NoError(t, err)
	requireIntact(t, ctx, te.Engine, "monapp", "reader", PresetCustom, 2)
	require.False(t, hasPriv(t, ctx, te, "monapp.reader", "public.pendant_modif", "SELECT"), "leak: old defaults")
	require.True(t, hasPriv(t, ctx, te, "monapp.reader", "public.t", "SELECT"))
}

// I2: ALTER TABLE of the owner while the transaction has set a
// GRANT on the same table (pg_class row modified, not committed).
func TestAccountWrites_ConcurrentAlterTable_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp")
	require.NoError(t, err)
	ownerExec(t, ctx, te.Engine, "monapp", `CREATE TABLE public.t (id int)`)
	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)
	owner := ownerConn(t, ctx, te.Engine, "monapp")

	alterErr := make(chan error, 1)
	ownerPID := owner.PgConn().PID()
	done, waited := false, false
	te.beforeStep = func(s string) {
		if s == stepAccountDefiner && !done {
			done = true
			go func() {
				_, err := owner.Exec(ctx, `ALTER TABLE public.t ADD COLUMN x int`)
				alterErr <- err
			}()
			// Overlap proven: the ALTER waits for a lock while the
			// transaction, GRANT set, is still open.
			deadline := time.Now().Add(10 * time.Second)
			for time.Now().Before(deadline) && !waited {
				var ev *string
				require.NoError(t, te.admin.QueryRow(ctx, `SELECT wait_event_type FROM pg_stat_activity WHERE pid = $1`, ownerPID).Scan(&ev))
				waited = ev != nil && *ev == "Lock"
				if !waited {
					time.Sleep(20 * time.Millisecond)
				}
			}
		}
	}
	err = te.UpdateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetWrite, ConnLimit: 2})
	te.beforeStep = nil
	require.NoError(t, err)
	require.True(t, waited, "the ALTER was never seen waiting during the transaction: no overlap")
	select {
	case aerr := <-alterErr:
		require.NoError(t, aerr, "the owner's ALTER must wait for the end of the transaction, not fail")
	case <-time.After(30 * time.Second):
		t.Fatal("owner's ALTER TABLE still blocked")
	}
	requireIntact(t, ctx, te.Engine, "monapp", "reader", PresetWrite, 2)
}

// Minor 2: a lock held by the owner beyond lock_timeout
// gives ErrAccountBusy ("try again"), with no change.
func TestAccountWrites_Busy_Integration(t *testing.T) {
	old := tenantLockTimeout
	tenantLockTimeout = time.Second
	t.Cleanup(func() { tenantLockTimeout = old })
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp")
	require.NoError(t, err)
	ownerExec(t, ctx, te.Engine, "monapp", `CREATE TABLE public.t (id int)`)
	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)
	owner := ownerConn(t, ctx, te.Engine, "monapp")
	execAll(t, ctx, owner, `BEGIN`, `LOCK TABLE public.t IN ACCESS EXCLUSIVE MODE`)
	err = te.UpdateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetWrite, ConnLimit: 2})
	require.ErrorIs(t, err, ErrAccountBusy)
	execAll(t, ctx, owner, `ROLLBACK`)
	requireIntact(t, ctx, te.Engine, "monapp", "reader", PresetRead, 2)
	require.NoError(t, te.UpdateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetWrite, ConnLimit: 2}))
}

func TestScrubAccountErr_Busy(t *testing.T) {
	for _, code := range []string{"55P03", "40001", "40P01"} {
		err := scrubAccountErr(fmt.Errorf("step: %w", &pgconn.PgError{Code: code, Message: "lock"}), "secret")
		require.ErrorIs(t, err, ErrAccountBusy, code)
	}
	err := scrubAccountErr(&pgconn.PgError{Code: "42501", Message: "refused secret"}, "secret")
	require.NotErrorIs(t, err, ErrAccountBusy)
	require.NotContains(t, err.Error(), "secret")
}

// Minor 1: a table of the owner in a schema outside coverage is
// neither listed, nor granted in Read, nor choosable in Custom.
func TestAccountWrites_SchemaOutsideCoverage_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp")
	require.NoError(t, err)
	ownerExec(t, ctx, te.Engine, "monapp", `CREATE TABLE public.t (id int)`)
	superExec(t, ctx, te.Engine, "monapp",
		`CREATE ROLE alien_owner`, `CREATE SCHEMA alien_sch AUTHORIZATION alien_owner`,
		`CREATE TABLE alien_sch.others_table (id serial)`, `ALTER TABLE alien_sch.others_table OWNER TO monapp`)

	tables, err := te.AccountTables(ctx, "monapp")
	require.NoError(t, err)
	require.Equal(t, []TableRef{{"public", "t"}}, tables)

	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "analyst", Preset: PresetCustom, ConnLimit: 2,
		Tables: []TableGrant{{TableRef: TableRef{"alien_sch", "others_table"}, Select: true}}})
	require.ErrorIs(t, err, ErrInvalidAccountSpec)
	require.ErrorContains(t, err, "schema outside coverage")

	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)
	requireIntact(t, ctx, te.Engine, "monapp", "reader", PresetRead, 2)
	require.False(t, hasPriv(t, ctx, te, "monapp.reader", "alien_sch.others_table", "SELECT"))
	// Exactly the rights of the preset (what the defaults would give):
	// accepted. Beyond: deviation (N2, controller's decision).
	superExec(t, ctx, te.Engine, "monapp", `GRANT SELECT ON alien_sch.others_table TO "monapp.reader"`)
	require.False(t, accountsByName(t, ctx, te.Engine, "monapp")["reader"].Modified)
	superExec(t, ctx, te.Engine, "monapp", `GRANT INSERT ON alien_sch.others_table TO "monapp.reader"`)
	require.True(t, accountsByName(t, ctx, te.Engine, "monapp")["reader"].Modified)
	require.NoError(t, te.UpdateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2}))
	requireIntact(t, ctx, te.Engine, "monapp", "reader", PresetRead, 2)
}

// N1: a transaction of the owner opened before our COMMIT and committed
// after (migration: BEGIN; CREATE TABLE ...; COMMIT) gave its table the
// old default privileges. UpdateAccount waits for the end of these
// transactions before reading again.
func TestAccountWrites_OwnerTransactionSpansCommit_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp")
	require.NoError(t, err)
	ownerExec(t, ctx, te.Engine, "monapp", `CREATE TABLE public.t (id int)`)
	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)
	owner := ownerConn(t, ctx, te.Engine, "monapp")
	toCustom := AccountSpec{Name: "reader", Preset: PresetCustom, ConnLimit: 2,
		Tables: []TableGrant{{TableRef: TableRef{"public", "t"}, Select: true}}}

	// The owner's transaction is committed after our COMMIT, during the wait.
	execAll(t, ctx, owner, `BEGIN`, `CREATE TABLE public.migration (id int)`)
	committed := make(chan error, 1)
	fired := false
	te.beforeStep = func(s string) {
		if s == stepAccountDefiner && !fired {
			fired = true
			go func() {
				time.Sleep(1500 * time.Millisecond)
				_, err := owner.Exec(ctx, `COMMIT`)
				committed <- err
			}()
		}
	}
	err = te.UpdateAccount(ctx, "monapp", toCustom)
	te.beforeStep = nil
	require.NoError(t, err)
	require.NoError(t, <-committed)
	requireIntact(t, ctx, te.Engine, "monapp", "reader", PresetCustom, 2)
	require.False(t, hasPriv(t, ctx, te, "monapp.reader", "public.migration", "SELECT"), "leak: old defaults")

	// Transaction never committed: ErrAccountBusy, fixed message, after
	// tenantLockTimeout (the real bound, 10 s), not opTimeout: the wait
	// holds the global lock of all projects.
	require.NoError(t, te.UpdateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2}))
	execAll(t, ctx, owner, `BEGIN`, `CREATE TABLE public.migration2 (id int)`)
	start := time.Now()
	err = te.UpdateAccount(ctx, "monapp", toCustom)
	elapsed := time.Since(start)
	require.ErrorIs(t, err, ErrAccountBusy)
	require.ErrorContains(t, err, "a transaction of the database")
	require.GreaterOrEqual(t, elapsed, tenantLockTimeout, "wait too short")
	require.Less(t, elapsed, tenantLockTimeout+5*time.Second, "wait bounded by tenantLockTimeout")
	execAll(t, ctx, owner, `ROLLBACK`)
	// A transaction open in another database does not make anyone wait.
	_, err = te.Create(ctx, "other")
	require.NoError(t, err)
	other := ownerConn(t, ctx, te.Engine, "other")
	execAll(t, ctx, other, `BEGIN`, `CREATE TABLE public.elsewhere (id int)`)
	require.NoError(t, te.UpdateAccount(ctx, "monapp", toCustom))
	requireIntact(t, ctx, te.Engine, "monapp", "reader", PresetCustom, 2)
	execAll(t, ctx, other, `ROLLBACK`)
}

// N2: the default privileges of Read and Write are global: a
// table created later by the owner in a schema outside coverage receives
// them. This is not a deviation; beyond the preset's rights, it is.
func TestAccountWrites_DefaultsOutsideCoverage_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp")
	require.NoError(t, err)
	superExec(t, ctx, te.Engine, "monapp",
		`CREATE ROLE alien_owner`, `CREATE SCHEMA ext AUTHORIZATION alien_owner`,
		`GRANT USAGE, CREATE ON SCHEMA ext TO monapp`)
	for name, p := range map[string]Preset{"read": PresetRead, "write": PresetWrite} {
		_, err := te.CreateAccount(ctx, "monapp", AccountSpec{Name: name, Preset: p, ConnLimit: 2})
		require.NoError(t, err)
	}
	ownerExec(t, ctx, te.Engine, "monapp", `CREATE TABLE ext.late (id serial, v text)`, `CREATE VIEW ext.vue AS SELECT 1 AS x`)
	requireIntact(t, ctx, te.Engine, "monapp", "read", PresetRead, 2)
	requireIntact(t, ctx, te.Engine, "monapp", "write", PresetWrite, 2)
	require.True(t, hasPriv(t, ctx, te, "monapp.read", "ext.late", "SELECT"), "the default does apply")

	// Beyond the preset's rights: deviation.
	superExec(t, ctx, te.Engine, "monapp", `GRANT INSERT ON ext.late TO "monapp.read"`,
		`GRANT SELECT ON ext.late TO "monapp.write" WITH GRANT OPTION`)
	got := accountsByName(t, ctx, te.Engine, "monapp")
	require.True(t, got["read"].Modified)
	require.True(t, got["write"].Modified)
	// Custom has no default: any right outside coverage is a deviation.
	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "analyst", Preset: PresetCustom, ConnLimit: 2,
		Tables: []TableGrant{{TableRef: TableRef{"public", "pg_stat_statements_info"}, Select: true}}})
	require.ErrorIs(t, err, ErrInvalidAccountSpec)
	ownerExec(t, ctx, te.Engine, "monapp", `CREATE TABLE public.t (id int)`)
	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "analyst", Preset: PresetCustom, ConnLimit: 2,
		Tables: []TableGrant{{TableRef: TableRef{"public", "t"}, Select: true}}})
	require.NoError(t, err)
	superExec(t, ctx, te.Engine, "monapp", `GRANT SELECT ON ext.late TO "monapp.analyst"`)
	require.True(t, accountsByName(t, ctx, te.Engine, "monapp")["analyst"].Modified)
}

// Round 3 (c): creation with a transaction of the database never committed:
// ErrAccountBusy, but the credentials are returned (the role exists).
func TestAccountCreate_BusyReturnsCredentials_Integration(t *testing.T) {
	old := tenantLockTimeout
	tenantLockTimeout = time.Second
	t.Cleanup(func() { tenantLockTimeout = old })
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp")
	require.NoError(t, err)
	owner := ownerConn(t, ctx, te.Engine, "monapp")
	execAll(t, ctx, owner, `BEGIN`, `CREATE TABLE public.migration (id int)`)
	creds, err := te.CreateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	require.ErrorIs(t, err, ErrAccountBusy)
	require.NotContains(t, err.Error(), creds.Password)
	require.Equal(t, "monapp.reader", creds.Role)
	require.NotEmpty(t, creds.Password)
	c := connect(t, ctx, directDSN(t, te.stack, creds.Role, creds.Password, "monapp"))
	require.NotNil(t, c)
	execAll(t, ctx, owner, `ROLLBACK`)
	requireIntact(t, ctx, te.Engine, "monapp", "reader", PresetRead, 2)
}

// Round 3 (a): operation timeout reached during the re-read: ErrAccountBusy.
func TestAccountSettle_DeadlineIsBusy_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp")
	require.NoError(t, err)
	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)
	c, err := te.connectDB(ctx, "monapp")
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	expired, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancel()
	err = te.settleAccount(ctx, expired, c, "monapp", "monapp.reader", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	require.ErrorIs(t, err, ErrAccountBusy)
}

// Round 3 (b): the N2 exception does not apply to a partition one of whose
// ancestors does not belong to the owner, even in a schema outside coverage;
// it applies to a partition whose whole lineage belongs to the owner.
func TestAccountWrites_OutsideSchemaPartitions_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp")
	require.NoError(t, err)
	superExec(t, ctx, te.Engine, "monapp",
		`CREATE ROLE alien_owner`, `CREATE SCHEMA ext AUTHORIZATION alien_owner`,
		`GRANT USAGE, CREATE ON SCHEMA ext TO monapp`,
		`CREATE TABLE ext.foreign_root (id int) PARTITION BY RANGE (id)`,
		`ALTER TABLE ext.foreign_root OWNER TO alien_owner`,
		`CREATE TABLE ext.child (id int)`, `ALTER TABLE ext.child OWNER TO monapp`)
	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)
	// Whole lineage belongs to the owner, created after the account: intact.
	ownerExec(t, ctx, te.Engine, "monapp",
		`CREATE TABLE ext.p (id int) PARTITION BY RANGE (id)`,
		`CREATE TABLE ext.p1 PARTITION OF ext.p FOR VALUES FROM (0) TO (10)`)
	requireIntact(t, ctx, te.Engine, "monapp", "reader", PresetRead, 2)
	// Partition of the owner under a foreign root, with exactly
	// the Read rights: deviation.
	superExec(t, ctx, te.Engine, "monapp",
		`ALTER TABLE ext.foreign_root ATTACH PARTITION ext.child FOR VALUES FROM (0) TO (10)`,
		`GRANT SELECT ON ext.child TO "monapp.reader"`)
	require.True(t, accountsByName(t, ctx, te.Engine, "monapp")["reader"].Modified)
}

// Only the English marker (v2) is read. The old French form (v1) is not an
// account marker any more: refused by the parsers, and outside the pool
// budget.
func TestParseAccountComment_EnglishOnly(t *testing.T) {
	base, p, ok := parseAccountComment("basalith-account:v2:boutique:read")
	require.True(t, ok)
	require.Equal(t, "boutique", base)
	require.Equal(t, PresetRead, p)
	for _, c := range []string{"basalith-compte:v1:boutique:lecture", "basalith-compte:v1:boutique:ecriture", "basalith-compte:v1:boutique:personnalise"} {
		_, _, ok := parseAccountComment(c)
		require.False(t, ok, c)
	}
	base, ok = parseDeletingComment("basalith-account-deletion:v2:boutique")
	require.True(t, ok)
	require.Equal(t, "boutique", base)
	for _, c := range []string{"basalith-compte-suppression:v1:boutique", "basalith-account-deletion:v2:", "basalith-account-deletion:v1:boutique"} {
		_, ok := parseDeletingComment(c)
		require.False(t, ok, c)
	}

	for c, want := range map[string]roleKind{
		"basalith-account:v2:boutique:read":       roleAccount,
		"basalith-account-removed:v2":             roleAccount,
		"basalith-account-deletion:v2:boutique":   roleOther,
		"basalith-compte:v1:boutique:lecture":     roleOther,
		"basalith-compte-retire:v1":               roleOther,
		"basalith-compte-suppression:v1:boutique": roleOther,
		"other": roleOther,
	} {
		require.Equal(t, want, roleKindOf(roleConns{name: "boutique.x", comment: c}), c)
	}
}
