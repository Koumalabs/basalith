package explorer

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func txt(s string) Value { return Value{Text: &s} }

var (
	null = Value{}
	dflt = Value{Default: true}
)

// cells returns a row, "<NULL>" for NULL.
func cells(row []*string) []string {
	out := make([]string, len(row))
	for i, c := range row {
		if c == nil {
			out[i] = "<NULL>"
		} else {
			out[i] = *c
		}
	}
	return out
}

func TestInsert_DefaultsAndNull(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e, `CREATE TABLE t (id serial PRIMARY KEY, a text DEFAULT 'x', b text DEFAULT 'y', c int)`)

	row, _, err := x.Insert(ctx, "app", "public", "t", map[string]Value{"a": dflt, "b": null, "c": txt("7")})
	require.NoError(t, err)
	require.Equal(t, []string{"1", "x", "<NULL>", "7"}, cells(row))

	// Omitted column: its default; empty string distinct from NULL.
	row, _, err = x.Insert(ctx, "app", "public", "t", map[string]Value{"b": txt("")})
	require.NoError(t, err)
	require.Equal(t, []string{"2", "x", "", "<NULL>"}, cells(row))

	// No value: DEFAULT VALUES.
	row, _, err = x.Insert(ctx, "app", "public", "t", nil)
	require.NoError(t, err)
	require.Equal(t, []string{"3", "x", "y", "<NULL>"}, cells(row))

	_, _, err = x.Insert(ctx, "app", "public", "t", map[string]Value{"nope": txt("1")})
	require.ErrorIs(t, err, ErrBadQuery)
}

func TestUpdate_TypesRoundTrip(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE ty (id int PRIMARY KEY, b bytea, j jsonb, ia int[], ts timestamptz, n numeric(20,10), ok boolean, s text, z text)`,
		`INSERT INTO ty (id) VALUES (1)`,
	)
	key := map[string]string{"id": "1"}
	row, _, err := x.Update(ctx, "app", "public", "ty", key, map[string]Value{
		"b": txt(`\x00ff`), "j": txt(`{"a":[1,2], "b": null}`), "ia": txt("{1,2,3}"),
		"ts": txt("2024-01-02 03:04:05+00"), "n": txt("1.5"), "ok": txt("true"),
		"s": txt(""), "z": null,
	})
	require.NoError(t, err)
	got := cells(row)
	require.Equal(t, `\x00ff`, got[1])
	require.Equal(t, `{"a": [1, 2], "b": null}`, got[2])
	require.Equal(t, "{1,2,3}", got[3])
	require.True(t, strings.HasPrefix(got[4], "2024-01-02 03:04:05"), got[4])
	require.Equal(t, "1.5000000000", got[5])
	require.Equal(t, "true", got[6])
	require.Equal(t, "", got[7])
	require.Equal(t, "<NULL>", got[8])

	// Round trip: sending back what was read changes nothing.
	set := map[string]Value{}
	for i, name := range []string{"id", "b", "j", "ia", "ts", "n", "ok", "s", "z"} {
		if name == "id" {
			continue
		}
		if row[i] == nil {
			set[name] = null
		} else {
			set[name] = Value{Text: row[i]}
		}
	}
	again, _, err := x.Update(ctx, "app", "public", "ty", key, set)
	require.NoError(t, err)
	require.Equal(t, got, cells(again))

	// Back to NULL, then to ''.
	row, _, err = x.Update(ctx, "app", "public", "ty", key, map[string]Value{"s": null, "z": txt("")})
	require.NoError(t, err)
	require.Equal(t, []string{"<NULL>", ""}, []string{cells(row)[7], cells(row)[8]})
}

func TestUpdate_OddIdentifiers(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE SCHEMA "Mon Schéma"`,
		`CREATE TABLE "Mon Schéma"."Order Items" ("id d" int PRIMARY KEY, "prénom" text, "user" text, "a""b" text, "select" int)`,
		`INSERT INTO "Mon Schéma"."Order Items" ("id d") VALUES (1)`,
	)
	row, _, err := x.Update(ctx, "app", "Mon Schéma", "Order Items", map[string]string{"id d": "1"}, map[string]Value{
		"prénom": txt("Zoé"), "user": txt("u'; DROP TABLE x;--"), `a"b`: txt("q"), "select": txt("3"),
	})
	require.NoError(t, err)
	require.Equal(t, []string{"1", "Zoé", "u'; DROP TABLE x;--", "q", "3"}, cells(row))

	row, _, err = x.Insert(ctx, "app", "Mon Schéma", "Order Items", map[string]Value{"id d": txt("2"), "prénom": txt("Éa")})
	require.NoError(t, err)
	require.Equal(t, "Éa", cells(row)[1])

	n, err := x.Delete(ctx, "app", "Mon Schéma", "Order Items", []map[string]string{{"id d": "2"}})
	require.NoError(t, err)
	require.Equal(t, int64(1), n)
}

func TestUpdate_RowGone(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE t (id int PRIMARY KEY, v text)`,
		`INSERT INTO t VALUES (1, 'a'), (2, 'b')`,
	)
	exec(t, ctx, e, `UPDATE t SET id = 10 WHERE id = 1`) // the application changes the key
	_, _, err := x.Update(ctx, "app", "public", "t", map[string]string{"id": "1"}, map[string]Value{"v": txt("zzz")})
	require.ErrorIs(t, err, ErrRowGone)
	require.EqualError(t, err, "This row no longer exists: refresh the grid.")

	r, err := x.Rows(ctx, "app", "public", "t", RowsQuery{Limit: 10})
	require.NoError(t, err)
	require.Equal(t, []string{"b", "a"}, col(r, 1)) // nothing written (order: key 2, then 10)
}

func TestUpdate_CompositeKey(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE t (a int, b text, v text, PRIMARY KEY (a, b))`,
		`INSERT INTO t VALUES (1, 'x', 'o'), (1, 'y', 'o'), (2, 'x', 'o')`,
	)
	row, _, err := x.Update(ctx, "app", "public", "t", map[string]string{"a": "1", "b": "y"}, map[string]Value{"v": txt("new")})
	require.NoError(t, err)
	require.Equal(t, []string{"1", "y", "new"}, cells(row))
	r, err := x.Rows(ctx, "app", "public", "t", RowsQuery{Limit: 10})
	require.NoError(t, err)
	require.Equal(t, []string{"o", "new", "o"}, col(r, 2))

	set := map[string]Value{"v": txt("z")}
	_, _, err = x.Update(ctx, "app", "public", "t", map[string]string{"a": "1"}, set)
	require.ErrorIs(t, err, ErrBadQuery) // incomplete key
	_, _, err = x.Update(ctx, "app", "public", "t", map[string]string{"a": "1", "b": "x", "v": "o"}, set)
	require.ErrorIs(t, err, ErrBadQuery) // column foreign to the key

	// Deletion by composite key.
	n, err := x.Delete(ctx, "app", "public", "t", []map[string]string{{"a": "1", "b": "x"}, {"a": "2", "b": "x"}})
	require.NoError(t, err)
	require.Equal(t, int64(2), n)
}

func TestUpdate_RefusesGeneratedColumn(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE t (id int GENERATED ALWAYS AS IDENTITY PRIMARY KEY, a int, g int GENERATED ALWAYS AS (a * 2) STORED)`,
		`INSERT INTO t (a) VALUES (1)`,
	)
	for _, name := range []string{"g", "id"} {
		_, _, err := x.Update(ctx, "app", "public", "t", map[string]string{"id": "1"}, map[string]Value{name: txt("5")})
		require.ErrorIs(t, err, ErrReadOnlyColumn, name)
		_, _, err = x.Insert(ctx, "app", "public", "t", map[string]Value{name: txt("5")})
		require.ErrorIs(t, err, ErrReadOnlyColumn, name)
	}
	row, _, err := x.Insert(ctx, "app", "public", "t", map[string]Value{"a": txt("4")})
	require.NoError(t, err)
	require.Equal(t, []string{"2", "4", "8"}, cells(row))
}

func TestDelete_AllOrNothing(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e, `CREATE TABLE t (id int PRIMARY KEY)`, `INSERT INTO t SELECT generate_series(1, 5)`)
	k := func(ids ...string) []map[string]string {
		var out []map[string]string
		for _, id := range ids {
			out = append(out, map[string]string{"id": id})
		}
		return out
	}
	n, err := x.Delete(ctx, "app", "public", "t", k("1", "2", "99"))
	require.ErrorIs(t, err, ErrRowGone)
	require.Zero(t, n)
	r, err := x.Rows(ctx, "app", "public", "t", RowsQuery{Limit: 10})
	require.NoError(t, err)
	require.Equal(t, int64(5), r.Total)

	// A duplicate in the request is not a missing row.
	n, err = x.Delete(ctx, "app", "public", "t", k("1", "2", "2"))
	require.NoError(t, err)
	require.Equal(t, int64(2), n)

	_, err = x.Delete(ctx, "app", "public", "t", nil)
	require.ErrorIs(t, err, ErrBadQuery)
	_, err = x.Delete(ctx, "app", "public", "t", []map[string]string{{"id": "abc"}})
	require.ErrorIs(t, err, ErrBadQuery)
}

func TestDelete_Max500(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e, `CREATE TABLE t (id int PRIMARY KEY)`, `INSERT INTO t SELECT generate_series(1, 600)`)
	keys := func(n int) []map[string]string {
		out := make([]map[string]string, n)
		for i := range out {
			out[i] = map[string]string{"id": fmt.Sprint(i + 1)}
		}
		return out
	}
	_, err := x.Delete(ctx, "app", "public", "t", keys(501))
	require.ErrorIs(t, err, ErrBadQuery)
	n, err := x.Delete(ctx, "app", "public", "t", keys(500))
	require.NoError(t, err)
	require.Equal(t, int64(500), n)
}

func TestMutate_NoPrimaryKey(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e, `CREATE TABLE np (v int)`, `INSERT INTO np VALUES (1)`, `CREATE VIEW vw AS SELECT v FROM np`)
	for _, table := range []string{"np", "vw"} {
		_, _, err := x.Insert(ctx, "app", "public", table, map[string]Value{"v": txt("2")})
		require.ErrorIs(t, err, ErrNoPrimaryKey, table)
		_, _, err = x.Update(ctx, "app", "public", table, map[string]string{"v": "1"}, map[string]Value{"v": txt("2")})
		require.ErrorIs(t, err, ErrNoPrimaryKey, table)
		_, err = x.Delete(ctx, "app", "public", table, []map[string]string{{"v": "1"}})
		require.ErrorIs(t, err, ErrNoPrimaryKey, table)
	}
	_, _, err := x.Insert(ctx, "app", "public", "missing", nil)
	require.ErrorIs(t, err, ErrNotFound)
}

// The messages say the cause and the constraint, never the value.
func TestMutate_ConstraintMessage(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE parent (id int PRIMARY KEY)`,
		`CREATE TABLE t (id int PRIMARY KEY, email text CONSTRAINT t_email_key UNIQUE, req text NOT NULL DEFAULT 'r',
			qty int CONSTRAINT qty_pos CHECK (qty > 0), p int CONSTRAINT t_p_fk REFERENCES parent(id), short varchar(3))`,
		`INSERT INTO parent VALUES (1)`,
		`INSERT INTO t (id, email) VALUES (1, 'secret-dup@x.io'), (2, 'other@x.io')`,
	)
	const secret = "secret"
	check := func(err error, want ...string) {
		t.Helper()
		require.ErrorIs(t, err, ErrBadQuery)
		for _, w := range want {
			require.Contains(t, err.Error(), w)
		}
		require.NotContains(t, err.Error(), secret)
		require.NotContains(t, err.Error(), "already exists")
		require.NotContains(t, err.Error(), "violates")
	}

	_, _, err := x.Insert(ctx, "app", "public", "t", map[string]Value{"id": txt("3"), "email": txt("secret-dup@x.io")})
	check(err, "t_email_key", "uniqueness", "different")
	_, _, err = x.Update(ctx, "app", "public", "t", map[string]string{"id": "2"}, map[string]Value{"email": txt("secret-dup@x.io")})
	check(err, "t_email_key")

	_, _, err = x.Insert(ctx, "app", "public", "t", map[string]Value{"id": txt("3"), "req": null})
	check(err, `"req"`, "NULL")
	_, _, err = x.Insert(ctx, "app", "public", "t", map[string]Value{"id": txt("3"), "qty": txt("-77")})
	check(err, "qty_pos")
	_, _, err = x.Insert(ctx, "app", "public", "t", map[string]Value{"id": txt("3"), "p": txt("424242")})
	check(err, "t_p_fk", "foreign key")
	_, err = x.Delete(ctx, "app", "public", "parent", []map[string]string{{"id": "1"}}) // nothing references 1: ok
	require.NoError(t, err)

	// Deletion of a referenced row.
	exec(t, ctx, e, `INSERT INTO parent VALUES (5)`, `INSERT INTO t (id, p) VALUES (9, 5)`)
	_, err = x.Delete(ctx, "app", "public", "parent", []map[string]string{{"id": "5"}})
	check(err, "t_p_fk", "linked rows")

	// Invalid values for the type: the column, not the value.
	_, _, err = x.Insert(ctx, "app", "public", "t", map[string]Value{"id": txt("3"), "short": txt("secretly-long")})
	check(err, `"short"`, "character varying(3)")
	_, _, err = x.Insert(ctx, "app", "public", "t", map[string]Value{"id": txt("secret-not-int")})
	check(err, `"id"`, "integer")
	_, _, err = x.Update(ctx, "app", "public", "t", map[string]string{"id": "secret-key"}, map[string]Value{"req": txt("a")})
	check(err)

	// The table is intact after all these refusals.
	r, err := x.Rows(ctx, "app", "public", "t", RowsQuery{Limit: 10})
	require.NoError(t, err)
	require.Equal(t, int64(3), r.Total)
}

// char(n) and bit(n): their bare name (character, bit) means char(1) and bit(1).
func TestMutate_CharAndBitKeepTheirLength(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE c (k char(3) PRIMARY KEY, v char(3), b bit(3), ca char(2)[], ba bit(2)[])`,
		`INSERT INTO c (k) VALUES ('abc'), ('axy')`,
	)
	row, _, err := x.Update(ctx, "app", "public", "c", map[string]string{"k": "abc"}, map[string]Value{
		"v": txt("xyz"), "b": txt("101"), "ca": txt("{ab,cd}"), "ba": txt("{10,01}")})
	require.NoError(t, err)
	require.Equal(t, []string{"abc", "xyz", "101", "{ab,cd}", "{10,01}"}, cells(row))

	// Too long: refused, not truncated.
	_, _, err = x.Update(ctx, "app", "public", "c", map[string]string{"k": "abc"}, map[string]Value{"v": txt("wxyz")})
	require.ErrorIs(t, err, ErrBadQuery)
	_, _, err = x.Update(ctx, "app", "public", "c", map[string]string{"k": "abc"}, map[string]Value{"b": txt("1010")})
	require.ErrorIs(t, err, ErrBadQuery)

	// The char(3) key targets the whole row, not its first character.
	row, _, err = x.Update(ctx, "app", "public", "c", map[string]string{"k": "axy"}, map[string]Value{"v": txt("new")})
	require.NoError(t, err)
	require.Equal(t, []string{"axy", "new"}, cells(row)[:2])
	r, err := x.Rows(ctx, "app", "public", "c", RowsQuery{Limit: 10})
	require.NoError(t, err)
	require.Equal(t, []string{"xyz", "new"}, col(r, 1))

	// A key that matches no row: row gone, nothing written.
	_, _, err = x.Update(ctx, "app", "public", "c", map[string]string{"k": "a"}, map[string]Value{"v": txt("zzz")})
	require.ErrorIs(t, err, ErrRowGone)
	_, err = x.Delete(ctx, "app", "public", "c", []map[string]string{{"k": "axy"}})
	require.NoError(t, err)
	r, err = x.Rows(ctx, "app", "public", "c", RowsQuery{Limit: 10})
	require.NoError(t, err)
	require.Equal(t, []string{"abc"}, col(r, 0))
	_, err = x.Delete(ctx, "app", "public", "c", []map[string]string{{"k": "a"}})
	require.ErrorIs(t, err, ErrRowGone)

	// eq filter on char(3) and bit(3): whole value.
	f := func(column, v string) []string {
		r, err := x.Rows(ctx, "app", "public", "c", RowsQuery{Filters: []Filter{{Column: column, Op: "eq", Value: str(v)}}, Limit: 10})
		require.NoError(t, err)
		return col(r, 0)
	}
	require.Equal(t, []string{"abc"}, f("k", "abc"))
	require.Empty(t, f("k", "a"))
	require.Empty(t, f("k", "abcdef"))
	require.Equal(t, []string{"abc"}, f("b", "101"))
	require.Empty(t, f("b", "1"))
}

// An inherited table can hold the same key as its parent: Update and Delete
// then touch more rows than targeted, and do nothing.
func TestMutate_InheritedDuplicateKey(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE p (id int PRIMARY KEY, v text)`,
		`CREATE TABLE ch () INHERITS (p)`,
		`INSERT INTO p VALUES (1, 'p')`,
		`INSERT INTO ch VALUES (1, 'ch'), (2, 'ch')`,
	)
	_, _, err := x.Update(ctx, "app", "public", "p", map[string]string{"id": "1"}, map[string]Value{"v": txt("new")})
	require.ErrorIs(t, err, ErrNotUnique)
	_, err = x.Delete(ctx, "app", "public", "p", []map[string]string{{"id": "1"}})
	require.ErrorIs(t, err, ErrNotUnique)
	require.Contains(t, err.Error(), "nothing was deleted")
	require.NotContains(t, err.Error(), "rows deleted")
	r, err := x.Rows(ctx, "app", "public", "p", RowsQuery{Limit: 10})
	require.NoError(t, err)
	require.Equal(t, []string{"p", "ch", "ch"}, col(r, 1)) // nothing written or deleted

	// A key that is unique in the hierarchy goes through.
	n, err := x.Delete(ctx, "app", "public", "p", []map[string]string{{"id": "2"}})
	require.NoError(t, err)
	require.Equal(t, int64(1), n)
}

// Postgres rounds on assignment; the returned row shows the stored value.
func TestUpdate_RoundsLikePostgres(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE r (id int PRIMARY KEY, n numeric(5,2), ts timestamp(0))`,
		`INSERT INTO r (id) VALUES (1)`,
	)
	row, _, err := x.Update(ctx, "app", "public", "r", map[string]string{"id": "1"}, map[string]Value{
		"n": txt("1.239"), "ts": txt("2024-01-02 03:04:05.6")})
	require.NoError(t, err)
	require.Equal(t, []string{"1", "1.24", "2024-01-02 03:04:06"}, cells(row))
	_, _, err = x.Update(ctx, "app", "public", "r", map[string]string{"id": "1"}, map[string]Value{"n": txt("1000")})
	require.ErrorIs(t, err, ErrBadQuery) // overflow: refused, not rounded
}

// The SQLSTATE is readable by the handler, the message stays without a value.
func TestMutate_ExposesSQLState(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e, `CREATE TABLE t (id int PRIMARY KEY, email text UNIQUE)`, `INSERT INTO t VALUES (1, 'a')`)
	_, _, err := x.Insert(ctx, "app", "public", "t", map[string]Value{"id": txt("2"), "email": txt("a")})
	var f *Failure
	require.ErrorAs(t, err, &f)
	require.Equal(t, "23505", f.Code)
	require.ErrorIs(t, err, ErrBadQuery)

	_, _, err = x.Insert(ctx, "app", "public", "t", map[string]Value{"id": txt("zz")})
	require.ErrorAs(t, err, &f)
	require.Equal(t, "22P02", f.Code)
}

// A domain over char(3) or bit(3) keeps its length and its CHECKs: the CAST
// to the domain would truncate, the assignment refuses.
func TestMutate_DomainsKeepTheirRules(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE DOMAIN d3 AS char(3)`,
		`CREATE DOMAIN b3 AS bit(3)`,
		`CREATE DOMAIN nz AS text CHECK (VALUE <> 'zzz')`,
		`CREATE DOMAIN d3x AS d3`,
		`CREATE TABLE d (k d3 PRIMARY KEY, b b3, z nz, a d3[], n d3x)`,
		`INSERT INTO d (k) VALUES ('abc'), ('axy')`,
	)
	key := map[string]string{"k": "abc"}
	_, _, err := x.Update(ctx, "app", "public", "d", key, map[string]Value{"n": txt("wxyzzz")})
	require.ErrorIs(t, err, ErrBadQuery) // domain of a domain
	_, _, err = x.Update(ctx, "app", "public", "d", key, map[string]Value{"a": txt("{abcdef}")})
	require.ErrorIs(t, err, ErrBadQuery) // array of a domain
	_, _, err = x.Insert(ctx, "app", "public", "d", map[string]Value{"k": txt("wxyzzz")})
	require.ErrorIs(t, err, ErrBadQuery)
	_, _, err = x.Update(ctx, "app", "public", "d", key, map[string]Value{"b": txt("1111")})
	require.ErrorIs(t, err, ErrBadQuery)

	row, _, err := x.Update(ctx, "app", "public", "d", key, map[string]Value{"b": txt("101"), "a": txt("{xyz}"), "n": txt("pqr")})
	require.NoError(t, err)
	require.Equal(t, []string{"abc", "101", "<NULL>", "{xyz}", "pqr"}, cells(row))

	_, _, err = x.Update(ctx, "app", "public", "d", key, map[string]Value{"z": txt("zzz")})
	var f *Failure
	require.ErrorAs(t, err, &f)
	require.Equal(t, "23514", f.Code)
	require.ErrorIs(t, err, ErrBadQuery)

	// The key 'abcxx' does not target the row 'abc'.
	_, _, err = x.Update(ctx, "app", "public", "d", map[string]string{"k": "abcxx"}, map[string]Value{"b": txt("111")})
	require.ErrorIs(t, err, ErrRowGone)
	_, err = x.Delete(ctx, "app", "public", "d", []map[string]string{{"k": "abcxx"}})
	require.ErrorIs(t, err, ErrRowGone)

	find := func(column, v string) int {
		r, err := x.Rows(ctx, "app", "public", "d", RowsQuery{Filters: []Filter{{Column: column, Op: "eq", Value: str(v)}}, Limit: 10})
		require.NoError(t, err)
		return len(r.Rows)
	}
	require.Equal(t, 1, find("k", "abc"))
	require.Equal(t, 0, find("k", "abcxx"))
	require.Equal(t, 1, find("b", "101"))
	require.Equal(t, 0, find("b", "1011"))

	r, err := x.Rows(ctx, "app", "public", "d", RowsQuery{Limit: 10})
	require.NoError(t, err)
	require.Equal(t, int64(2), r.Total)
	require.Equal(t, []string{"101", "<NULL>"}, col(r, 1)) // nothing written by the refusals
}

// The row returned by Insert and Update is cut like a Rows page,
// with its cut matrix: a huge value does not get through whole.
func TestMutate_ReturnsCutRow(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e, `CREATE TABLE big (id int PRIMARY KEY, s text, n int)`,
		`INSERT INTO big VALUES (1, repeat('é', 20000), 0)`)

	row, cut, err := x.Update(ctx, "app", "public", "big", map[string]string{"id": "1"}, map[string]Value{"n": txt("1")})
	require.NoError(t, err)
	require.Equal(t, []bool{false, true, false}, cut)
	require.LessOrEqual(t, len(*row[1]), maxCellBytes)
	require.True(t, utf8.ValidString(*row[1]))
	require.Equal(t, "1", *row[2])

	row, cut, err = x.Insert(ctx, "app", "public", "big", map[string]Value{"id": txt("2"), "s": txt("short")})
	require.NoError(t, err)
	require.Equal(t, []bool{false, false, false}, cut)
	require.Equal(t, "short", *row[1])
}
