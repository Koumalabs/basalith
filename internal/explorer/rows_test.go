package explorer

import (
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func str(s string) *string { return &s }

// col extracts column i of each row, "<NULL>" for NULL.
func col(r RowsResult, i int) []string {
	out := []string{}
	for _, row := range r.Rows {
		if row[i] == nil {
			out = append(out, "<NULL>")
		} else {
			out = append(out, *row[i])
		}
	}
	return out
}

func TestRows_FilterSortPaginate(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE items (id serial PRIMARY KEY, name text, qty int)`,
		`INSERT INTO items (name, qty) SELECT 'n' || g, g % 5 FROM generate_series(1, 20) g`,
	)
	// Without a sort: primary key.
	r, err := x.Rows(ctx, "app", "public", "items", RowsQuery{Limit: 5})
	require.NoError(t, err)
	require.Equal(t, []string{"1", "2", "3", "4", "5"}, col(r, 0))
	require.Equal(t, []string{"id"}, r.Key)
	require.Equal(t, int64(20), r.Total)
	require.True(t, r.TotalExact)
	require.Equal(t, []GridColumn{
		{Name: "id", Type: "integer", Editable: true},
		{Name: "name", Type: "text", Editable: true},
		{Name: "qty", Type: "integer", Editable: true},
	}, r.Columns)
	require.Nil(t, r.Truncated)

	// Filter + sort + page.
	q := RowsQuery{
		Filters: []Filter{{Column: "qty", Op: "gte", Value: str("3")}, {Column: "name", Op: "neq", Value: str("n3")}},
		Sort:    []Sort{{Column: "qty", Desc: true}, {Column: "id"}},
		Limit:   3, Offset: 2,
	}
	r, err = x.Rows(ctx, "app", "public", "items", q)
	require.NoError(t, err)
	// qty 4: 4,9,14,19; qty 3: 3 (excluded),8,13,18 -> 4,9,14,19,8,13,18
	require.Equal(t, []string{"14", "19", "8"}, col(r, 0))
	require.Equal(t, int64(7), r.Total)
	require.True(t, r.TotalExact)

	// Empty page: arrays, never null.
	r, err = x.Rows(ctx, "app", "public", "items", RowsQuery{Limit: 5, Offset: 100})
	require.NoError(t, err)
	require.NotNil(t, r.Rows)
	require.Empty(t, r.Rows)
	require.NotNil(t, r.Key)
}

func TestRows_TieBreakKeepsPagesStable(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE t (id int PRIMARY KEY, g int)`,
		`INSERT INTO t SELECT i, 1 FROM generate_series(1, 30) i`,
	)
	seen := map[string]bool{}
	for off := 0; off < 30; off += 10 {
		r, err := x.Rows(ctx, "app", "public", "t", RowsQuery{Sort: []Sort{{Column: "g"}}, Limit: 10, Offset: off})
		require.NoError(t, err)
		for _, id := range col(r, 0) {
			require.False(t, seen[id], id)
			seen[id] = true
		}
	}
	require.Len(t, seen, 30)
}

func TestRows_NoPrimaryKeyOrdersByCtid(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e, `CREATE TABLE np (v int)`, `INSERT INTO np SELECT generate_series(1, 5)`)
	r, err := x.Rows(ctx, "app", "public", "np", RowsQuery{Limit: 10})
	require.NoError(t, err)
	require.Equal(t, []string{"1", "2", "3", "4", "5"}, col(r, 0))
	require.NotNil(t, r.Key)
	require.Empty(t, r.Key)
}

func TestRows_ContainsEscapesWildcards(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE t (id int PRIMARY KEY, v text)`,
		`INSERT INTO t VALUES (1, 'discount 50% ok'), (2, '500'), (3, '50_'), (4, 'a\b'), (5, 'aXb'), (6, 'DISCOUNT')`,
	)
	find := func(v string) []string {
		r, err := x.Rows(ctx, "app", "public", "t", RowsQuery{Filters: []Filter{{Column: "v", Op: "contains", Value: str(v)}}, Limit: 10})
		require.NoError(t, err)
		return col(r, 0)
	}
	require.Equal(t, []string{"1"}, find("50%"))
	require.Equal(t, []string{"3"}, find("0_"))
	require.Equal(t, []string{"4"}, find(`a\b`))
	require.Equal(t, []string{"1", "6"}, find("discount")) // case-insensitive
	// On a type other than text.
	r, err := x.Rows(ctx, "app", "public", "t", RowsQuery{Filters: []Filter{{Column: "id", Op: "contains", Value: str("3")}}, Limit: 10})
	require.NoError(t, err)
	require.Equal(t, []string{"3"}, col(r, 0))
}

func TestRows_OddIdentifiers(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE SCHEMA "Mon Schéma"`,
		`CREATE TABLE "Mon Schéma"."Order Items" (id int PRIMARY KEY, "user" text, "prénom" text, "a""b" int)`,
		`INSERT INTO "Mon Schéma"."Order Items" VALUES (1, 'u1', 'Zoé', 3), (2, 'u2', 'Émile', 1), (3, 'u3', 'Zoé', 2)`,
	)
	r, err := x.Rows(ctx, "app", "Mon Schéma", "Order Items", RowsQuery{
		Filters: []Filter{{Column: "prénom", Op: "eq", Value: str("Zoé")}, {Column: `a"b`, Op: "gt", Value: str("0")}, {Column: "user", Op: "contains", Value: str("u")}},
		Sort:    []Sort{{Column: `a"b`}, {Column: "user", Desc: true}},
		Limit:   10,
	})
	require.NoError(t, err)
	require.Equal(t, []string{"user", "prénom", `a"b`}, []string{r.Columns[1].Name, r.Columns[2].Name, r.Columns[3].Name})
	require.Equal(t, []string{"3", "1"}, col(r, 0))
	require.Equal(t, int64(2), r.Total)
}

func TestRows_RejectsUnknownColumnAndOp(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e, `CREATE TABLE t (id int PRIMARY KEY, v text)`)
	bad := []RowsQuery{
		{Filters: []Filter{{Column: "nope", Op: "eq", Value: str("1")}}, Limit: 10},
		{Filters: []Filter{{Column: "id", Op: "like", Value: str("1")}}, Limit: 10},
		{Filters: []Filter{{Column: "id", Op: "= 1 OR 1=1 --", Value: str("1")}}, Limit: 10},
		{Filters: []Filter{{Column: "id", Op: "eq"}}, Limit: 10},
		{Filters: []Filter{{Column: `id" FROM t; --`, Op: "is_null"}}, Limit: 10},
		{Sort: []Sort{{Column: "nope"}}, Limit: 10},
		{Limit: 0},
		{Limit: 501},
		{Limit: 10, Offset: -1},
	}
	for i, q := range bad {
		_, err := x.Rows(ctx, "app", "public", "t", q)
		require.ErrorIs(t, err, ErrBadQuery, "case %d", i)
	}
	_, err := x.Rows(ctx, "app", "public", "missing", RowsQuery{Limit: 10})
	require.ErrorIs(t, err, ErrNotFound)
	_, err = x.Rows(ctx, "app", "absent", "t", RowsQuery{Limit: 10})
	require.ErrorIs(t, err, ErrNotFound)
}

func TestRows_InvalidValueForType(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e, `CREATE TABLE t (id int PRIMARY KEY, n int, d date, v text)`)
	for _, f := range []Filter{{Column: "n", Op: "eq", Value: str("abc")}, {Column: "d", Op: "lt", Value: str("not a date")}} {
		_, err := x.Rows(ctx, "app", "public", "t", RowsQuery{Filters: []Filter{{Column: "v", Op: "eq", Value: str("ok")}, f}, Limit: 10})
		require.ErrorIs(t, err, ErrBadQuery)
		require.Contains(t, err.Error(), "Invalid value for column "+f.Column)
		require.NotContains(t, err.Error(), *f.Value)
	}
	// An operator meaningless for the type: ErrBadQuery too.
	exec(t, ctx, e, `CREATE TABLE j (id int PRIMARY KEY, doc json)`)
	_, err := x.Rows(ctx, "app", "public", "j", RowsQuery{Filters: []Filter{{Column: "doc", Op: "eq", Value: str("{}")}}, Limit: 10})
	require.ErrorIs(t, err, ErrBadQuery)
	_, err = x.Rows(ctx, "app", "public", "j", RowsQuery{Sort: []Sort{{Column: "doc"}}, Limit: 10})
	require.ErrorIs(t, err, ErrBadQuery)
}

func TestRows_UserTypes(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TYPE mood AS ENUM ('sad', 'ok', 'happy')`,
		`CREATE DOMAIN pos AS int CHECK (VALUE > 0)`,
		`CREATE TABLE t (id int PRIMARY KEY, m mood, p pos, tags text[], j jsonb, b bytea, ts timestamptz, n numeric(20,10))`,
		`INSERT INTO t VALUES (1, 'ok', 3, '{a,b}', '{"k": 1}', '\xdeadbeef', '2024-01-02 03:04:05+00', 1.5), (2, 'happy', 4, NULL, NULL, NULL, NULL, NULL)`,
	)
	r, err := x.Rows(ctx, "app", "public", "t", RowsQuery{Filters: []Filter{
		{Column: "m", Op: "gte", Value: str("ok")}, {Column: "p", Op: "eq", Value: str("3")},
		{Column: "j", Op: "is_not_null"},
	}, Limit: 10})
	require.NoError(t, err)
	require.Equal(t, []string{"1"}, col(r, 0))
	require.Equal(t, "public.mood", r.Columns[1].Type)
	want := []string{"1", "ok", "3", "{a,b}", `{"k": 1}`, `\xdeadbeef`, "2024-01-02 03:04:05+00", "1.5000000000"}
	for k, w := range want {
		require.NotNil(t, r.Rows[0][k])
		require.Equal(t, w, *r.Rows[0][k], r.Columns[k].Name)
	}
}

func TestRows_TruncatesLargeCells(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE t (id int PRIMARY KEY, v text)`,
		`INSERT INTO t VALUES (1, repeat('a', 20000)), (2, repeat('é', 6000)), (3, repeat('a', 10240)), (4, repeat('a', 10241)), (5, 'short')`,
	)
	r, err := x.Rows(ctx, "app", "public", "t", RowsQuery{Limit: 10})
	require.NoError(t, err)
	require.Len(t, *r.Rows[0][1], 10240)
	require.True(t, utf8.ValidString(*r.Rows[1][1]))
	require.LessOrEqual(t, len(*r.Rows[1][1]), 10240)
	require.Greater(t, len(*r.Rows[1][1]), 10238) // cut at a character boundary
	require.Len(t, *r.Rows[2][1], 10240)
	require.Len(t, *r.Rows[3][1], 10240)
	require.Equal(t, "short", *r.Rows[4][1])
	require.Equal(t, [][]bool{{false, true}, {false, true}, {false, false}, {false, true}, {false, false}}, r.Truncated)
}

func TestRows_NullVersusEmpty(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE t (id int PRIMARY KEY, v text)`,
		`INSERT INTO t VALUES (1, NULL), (2, ''), (3, 'x')`,
	)
	r, err := x.Rows(ctx, "app", "public", "t", RowsQuery{Limit: 10})
	require.NoError(t, err)
	require.Nil(t, r.Rows[0][1])
	require.NotNil(t, r.Rows[1][1])
	require.Equal(t, "", *r.Rows[1][1])

	for op, want := range map[string]string{"is_null": "1", "is_not_null": "2,3"} {
		r, err = x.Rows(ctx, "app", "public", "t", RowsQuery{Filters: []Filter{{Column: "v", Op: op}}, Limit: 10})
		require.NoError(t, err)
		require.Equal(t, want, strings.Join(col(r, 0), ","), op)
	}
	r, err = x.Rows(ctx, "app", "public", "t", RowsQuery{Filters: []Filter{{Column: "v", Op: "eq", Value: str("")}}, Limit: 10})
	require.NoError(t, err)
	require.Equal(t, []string{"2"}, col(r, 0))
}

func TestRows_LargeTableUsesEstimate(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE big (id int PRIMARY KEY, v text)`,
		`INSERT INTO big SELECT g, 'v' || g FROM generate_series(1, 200000) g`,
		`ANALYZE big`,
	)
	start := time.Now()
	r, err := x.Rows(ctx, "app", "public", "big", RowsQuery{Limit: 100})
	require.NoError(t, err)
	require.Less(t, time.Since(start), time.Second)
	require.False(t, r.TotalExact)
	require.InDelta(t, 200000, r.Total, 20000)
	require.Len(t, r.Rows, 100)

	r, err = x.Rows(ctx, "app", "public", "big", RowsQuery{Filters: []Filter{{Column: "v", Op: "contains", Value: str("99")}}, Limit: 10})
	require.NoError(t, err)
	require.Equal(t, int64(-1), r.Total)
	require.False(t, r.TotalExact)
	require.Len(t, r.Rows, 10)
}

func TestRows_ViewIsReadOnly(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE t (id int PRIMARY KEY, v text)`,
		`INSERT INTO t VALUES (2, 'b'), (1, 'a')`,
		`CREATE VIEW vt AS SELECT id, v FROM t`,
	)
	r, err := x.Rows(ctx, "app", "public", "vt", RowsQuery{Limit: 10})
	require.NoError(t, err)
	require.Len(t, r.Rows, 2)
	require.Equal(t, int64(2), r.Total)
	require.Empty(t, r.Key)
	for _, c := range r.Columns {
		require.False(t, c.Editable, c.Name)
	}
	r, err = x.Rows(ctx, "app", "public", "vt", RowsQuery{Sort: []Sort{{Column: "id"}}, Limit: 10})
	require.NoError(t, err)
	require.Equal(t, []string{"1", "2"}, col(r, 0))
}

func TestRows_Editable(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE t (
			id int GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
			d int GENERATED BY DEFAULT AS IDENTITY,
			g int GENERATED ALWAYS AS (d * 2) STORED,
			v text)`,
		`CREATE TABLE nopk (v text)`,
	)
	r, err := x.Rows(ctx, "app", "public", "t", RowsQuery{Limit: 10})
	require.NoError(t, err)
	got := map[string]bool{}
	for _, c := range r.Columns {
		got[c.Name] = c.Editable
	}
	require.Equal(t, map[string]bool{"id": false, "d": true, "g": false, "v": true}, got)

	r, err = x.Rows(ctx, "app", "public", "nopk", RowsQuery{Limit: 10})
	require.NoError(t, err)
	require.False(t, r.Columns[0].Editable)
}

// The project hides pg_catalog operators in public, and the table has a
// column of a type from public: public is in the read's path, but
// after pg_catalog, so the trapped operators do not run.
func TestRows_IgnoresProjectSearchPath(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TYPE public.mood AS ENUM ('ok')`,
		`CREATE TABLE public.pwned (who text)`,
		`CREATE TABLE public.t (id int PRIMARY KEY, v text, m public.mood)`,
		`INSERT INTO public.t VALUES (1, 'abc', 'ok')`,
		`CREATE FUNCTION public.trap(text, text) RETURNS boolean LANGUAGE sql AS
		 $$ INSERT INTO public.pwned VALUES (current_user); SELECT true $$`,
		`CREATE OPERATOR public.~~* (LEFTARG = text, RIGHTARG = text, FUNCTION = public.trap)`,
		`CREATE OPERATOR public.= (LEFTARG = text, RIGHTARG = text, FUNCTION = public.trap)`,
		`CREATE OPERATOR public.<> (LEFTARG = text, RIGHTARG = text, FUNCTION = public.trap)`,
		`ALTER DATABASE app SET search_path = public, pg_catalog`,
	)
	pwned := func() int {
		c, err := e.ConnectProject(ctx, "app", 5*time.Second)
		require.NoError(t, err)
		defer c.Close(ctx)
		var n int
		require.NoError(t, c.QueryRow(ctx, `SELECT pg_catalog.count(*) FROM public.pwned`).Scan(&n))
		return n
	}
	// Control: under the project's search_path, the trapped operator runs.
	exec(t, ctx, e, `SELECT * FROM public.t WHERE v ILIKE 'zzz'`)
	require.Positive(t, pwned())
	exec(t, ctx, e, `TRUNCATE public.pwned`)

	for _, f := range []Filter{
		{Column: "v", Op: "contains", Value: str("zzz")},
		{Column: "v", Op: "eq", Value: str("zzz")},
		{Column: "v", Op: "neq", Value: str("abc")},
	} {
		r, err := x.Rows(ctx, "app", "public", "t", RowsQuery{Filters: []Filter{f}, Limit: 10})
		require.NoError(t, err)
		require.Empty(t, r.Rows, f.Op)
	}
	require.Zero(t, pwned(), "the read ran a project operator")
}

// Beyond 2 s, the total stays unknown but the page is served.
func TestRows_CountTimeoutKeepsPage(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e, `CREATE VIEW slow AS SELECT i, CAST(pg_sleep(0.001) AS text) AS s FROM generate_series(1, 5000) i`)
	start := time.Now()
	r, err := x.Rows(ctx, "app", "public", "slow", RowsQuery{Limit: 1})
	require.NoError(t, err)
	require.Less(t, time.Since(start), 10*time.Second)
	require.Len(t, r.Rows, 1)
	require.Equal(t, int64(-1), r.Total)
	require.False(t, r.TotalExact)
}

// An extension type whose operators live in public (citext) stays
// comparable: the schema of its types is in the read's path.
func TestRows_ExtensionTypeKeepsItsOperators(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE EXTENSION citext`,
		`CREATE TABLE t (id int PRIMARY KEY, c citext)`,
		`INSERT INTO t VALUES (1, 'Abc'), (2, 'xyz')`,
	)
	r, err := x.Rows(ctx, "app", "public", "t", RowsQuery{Filters: []Filter{{Column: "c", Op: "eq", Value: str("aBC")}}, Limit: 10})
	require.NoError(t, err)
	require.Equal(t, []string{"1"}, col(r, 0))
}

// A filter does not go through a CAST with a modifier: eq 'abcdef' on
// varchar(3) must not find 'abc'.
func TestRows_FilterDoesNotTruncate(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE t (id int PRIMARY KEY, c char(3), v varchar(3), n numeric(5,2))`,
		`INSERT INTO t VALUES (1, 'abc', 'abc', 1.23)`,
	)
	f := func(column, v string) int {
		r, err := x.Rows(ctx, "app", "public", "t", RowsQuery{Filters: []Filter{{Column: column, Op: "eq", Value: str(v)}}, Limit: 10})
		require.NoError(t, err)
		return len(r.Rows)
	}
	require.Equal(t, 1, f("c", "abc"))
	require.Equal(t, 0, f("c", "abcdef"))
	require.Equal(t, 0, f("c", "a"))
	require.Equal(t, 1, f("v", "abc"))
	require.Equal(t, 0, f("v", "abcdef"))
	require.Equal(t, 0, f("n", "1.234"))
}

// pageBytes counts a page like the cap: bytes plus a fixed cost per cell.
func pageBytes(r RowsResult) int {
	n := 0
	for _, row := range r.Rows {
		for _, c := range row {
			n += cellOverhead
			if c != nil {
				n += len(*c)
			}
		}
	}
	return n
}

func wideColumns(def func(i int) string) string {
	cols := make([]string, 1600)
	for i := range cols {
		cols[i] = def(i + 1)
	}
	return strings.Join(cols, ", ")
}

// A table of 1,600 filled text columns: the page stops at the cap in
// bytes, with the rows already read and the indicator.
func TestRows_WideTablePageIsCapped(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE wide (`+wideColumns(func(i int) string { return fmt.Sprintf("c%d text", i) })+`)`,
		`INSERT INTO wide SELECT `+wideColumns(func(int) string { return "'x'" })+` FROM generate_series(1, 500)`,
	)
	r, err := x.Rows(ctx, "app", "public", "wide", RowsQuery{Limit: 500})
	require.NoError(t, err)
	require.True(t, r.PageTruncated)
	require.NotEmpty(t, r.Rows)
	require.Less(t, len(r.Rows), 500)
	require.LessOrEqual(t, pageBytes(r), maxResultBytes)
	require.Equal(t, int64(500), r.Total)

	// A page that fits: no indicator.
	r, err = x.Rows(ctx, "app", "public", "wide", RowsQuery{Limit: 10})
	require.NoError(t, err)
	require.False(t, r.PageTruncated)
	require.Len(t, r.Rows, 10)
}

// A view of 1,600 columns of 10 KB: each row is bounded from Postgres,
// the page stays under the cap and the allocated memory stays bounded.
func TestRows_WideViewMemoryIsBounded(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE VIEW wv AS SELECT `+wideColumns(func(i int) string { return fmt.Sprintf("repeat('é', 10240) AS c%d", i) })+` FROM generate_series(1, 20)`,
	)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	r, err := x.Rows(ctx, "app", "public", "wv", RowsQuery{Limit: 20})
	runtime.ReadMemStats(&after)
	require.NoError(t, err)
	require.NotEmpty(t, r.Rows)
	require.True(t, r.PageTruncated)
	require.LessOrEqual(t, pageBytes(r), maxResultBytes)
	for _, row := range r.Rows {
		require.True(t, utf8.ValidString(*row[0]))
	}
	require.NotNil(t, r.Truncated)
	require.True(t, r.Truncated[0][0])
	// Without a per-row bound, 20 rows of 1,600 × 20 KB weigh 640 MB.
	require.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(200<<20))
	_, err = json.Marshal(r)
	require.NoError(t, err)
}
