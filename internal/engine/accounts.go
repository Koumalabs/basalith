package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Preset is the ready-made role of an account, as the marker names it.
type Preset string

const (
	PresetRead   Preset = "read"
	PresetWrite  Preset = "write"
	PresetCustom Preset = "custom"
)

// TableRef designates a table or a view.
type TableRef struct{ Schema, Table string }

// TableGrant: the four rights the console can give on a table.
type TableGrant struct {
	TableRef
	Select, Insert, Update, Delete bool
}

// AccountSpec describes an account to create or to change. Name is the short name
// (without the database prefix).
type AccountSpec struct {
	Name      string
	Preset    Preset
	Tables    []TableGrant // Custom only
	ConnLimit int
}

// Account is an account read from Postgres. Name is the short name, Role the name
// of the role (<database>.<name>). If the actual rights no longer match the marker's
// ready-made role, Preset is PresetCustom, Modified is true and
// Tables gives the actual rights.
//
// Unsafe is true when the role has an attribute or membership that the
// console never grants (superuser, CREATEROLE, CREATEDB, REPLICATION,
// BYPASSRLS, INHERIT, member of a role), or owns an object (pg_shdepend
// 'o'): an Unsafe account is always Modified, UpdateAccount and
// ResetAccountPassword refuse it (ErrAccountUnsafe: the change would
// put it back in line without anyone having seen it). The console therefore
// offers neither Edit nor Regenerate on an Unsafe account (nor on an account
// with LoginRemoved). Its deletion
// (DeleteAccount) stays allowed, unless it is a superuser (ErrAccountUnsafe)
// or it owns an object outside its database, in another database or a
// shared object such as a database (ErrAccountManualFix: Basalith neither destroys nor
// transfers these objects; to be fixed by hand). What it owns in its
// database is deleted with it (DROP OWNED).
type Account struct {
	Name, Role string
	Preset     Preset
	// Marked: the marker's preset, even when the account is Modified
	// (Preset is then PresetCustom). Empty for a Deleting account.
	Marked    Preset
	Modified  bool
	AllTables bool // unmodified Read or Write: all the tables, present and future
	Tables    []TableGrant
	Unsafe    bool
	// Deleting: deletion started and not finished (marker
	// deletingAccountComment, account with no login). Only Name, Role,
	// ConnLimit and OpenConnections are meaningful; DeleteAccount finishes it.
	Deleting bool
	// LoginRemoved: the login was removed by hand (acctAttrs.loginRemoved).
	// UpdateAccount and ResetAccountPassword refuse it
	// (ErrAccountLoginRemoved): they would reopen it. Deletion stays
	// allowed.
	LoginRemoved    bool
	ConnLimit       int
	OpenConnections int
}

var accountNameRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,20}$`)

// AccountRole is the role name of an account: <database>.<name>. The dot requires
// always quoting it (pgx.Identifier).
func AccountRole(base, name string) string { return base + "." + name }

// ValidateAccountName checks the short name of an account (without the
// database prefix): ErrInvalidAccountName if it does not fit.
func ValidateAccountName(name string) error { return checkAccountName(name) }

// checkAccountName checks the short name of an account.
func checkAccountName(name string) error {
	if !accountNameRe.MatchString(name) {
		return fmt.Errorf("%w: %q must be 1 to 21 characters (lowercase letters, digits, _) and start with a letter", ErrInvalidAccountName, name)
	}
	return nil
}

// Markers set by COMMENT ON ROLE (version 2).
const (
	accountCommentPrefix = "basalith-account:v2:"
	// deletingAccountPrefix: marker of an account whose deletion
	// has started (set with NOLOGIN, in the same transaction):
	// basalith-account-deletion:v2:<database>.
	deletingAccountPrefix = "basalith-account-deletion:v2:"
	// Every account marker starts with this prefix (the queries filter
	// with LIKE on it).
	markPrefix = "basalith-account"
)

// markLike is the SQL filter of the marked roles on the marker named
// comment.
func markLike(comment string) string {
	return "(" + comment + " LIKE '" + markPrefix + "%')"
}

// isMark: comment is an account marker.
func isMark(comment string) bool {
	return strings.HasPrefix(comment, markPrefix)
}

// accountComment is the marker set by COMMENT ON ROLE.
func accountComment(base string, p Preset) string {
	return accountCommentPrefix + base + ":" + string(p)
}

// parseAccountComment reads a marker back; ok is false for anything that is
// not a complete Basalith marker (unknown version, database or role).
func parseAccountComment(comment string) (base string, p Preset, ok bool) {
	rest, found := strings.CutPrefix(comment, accountCommentPrefix)
	if !found {
		return "", "", false
	}
	base, preset, found := strings.Cut(rest, ":")
	if !found || base == "" {
		return "", "", false
	}
	switch p := Preset(preset); p {
	case PresetRead, PresetWrite, PresetCustom:
		return base, p, true
	}
	return "", "", false
}

func deletingAccountComment(base string) string { return deletingAccountPrefix + base }

// parseDeletingComment: the database of a deletion-in-progress marker.
func parseDeletingComment(comment string) (base string, ok bool) {
	base, ok = strings.CutPrefix(comment, deletingAccountPrefix)
	return base, ok && base != ""
}

// isDeleting: comment is a deletion-in-progress marker (empty database
// included).
func isDeleting(comment string) bool {
	return strings.HasPrefix(comment, deletingAccountPrefix)
}

// --- Comparing the actual rights to the ready-made role ---------------------

// Facts read from the catalog for a role: only the rights given
// to it by name (never those of PUBLIC, which AccountWarnings reports).
type tableFacts struct {
	TableGrant
	Other bool // TRUNCATE, REFERENCES, TRIGGER or MAINTAIN
}

// seqFacts: a sequence and, if it is attached to a column (serial or
// identity), its table.
type seqFacts struct {
	Schema, Name               string
	Select, Usage, Update      bool
	AttachedSchema, AttachedTb string
}

type schemaFacts struct {
	Name          string
	Usage, Create bool
}

// defaultFact: a default privilege of the owner for the role.
// ObjType: r tables, S sequences, n schemas, L large objects, T types,
// f functions. InSchema: set for a specific schema (IN SCHEMA).
type defaultFact struct {
	ObjType  string
	InSchema bool
	Priv     string
}

// acctAttrs: attributes and memberships of the role (spec § 7.2).
type acctAttrs struct {
	Super, Inherit, CreateRole, CreateDB, Replication, BypassRLS bool
	CanLogin                                                     bool
	ConnLimit                                                    int
	Member                                                       bool // member of a role
	Owns                                                         bool // owner of an object
	Connect                                                      bool // CONNECT on its database
	// ValidUntil: password expiry date (other than infinity,
	// which UpdateAccount sets by resetting the role).
	ValidUntil bool
	Settings   bool // role setting (ALTER ROLE ... SET), global or per database
}

// compliant: the role has exactly the attributes of the spec.
func (r acctAttrs) compliant() bool {
	return r.CanLogin && !r.Unsafe() && r.Connect && r.ConnLimit >= 1 && r.ConnLimit <= 20 &&
		!r.ValidUntil && !r.Settings
}

// loginRemoved: the login was closed by hand: NOLOGIN, CONNECT on
// its database removed, password expiry date (past or future), or
// connection limit under minAccountConnLimit (except -1, unlimited). Changing,
// regenerating or reapplying the account would reopen it (LOGIN, GRANT CONNECT,
// VALID UNTIL 'infinity', CONNECTION LIMIT 1 at least): refused.
func (r acctAttrs) loginRemoved() bool {
	limitClosed := r.ConnLimit != -1 && r.ConnLimit < minAccountConnLimit
	return !r.CanLogin || !r.Connect || r.ValidUntil || limitClosed
}

// Unsafe: an attribute, a membership or an owned object, which gives more
// than table rights (see Account.Unsafe).
func (r acctAttrs) Unsafe() bool {
	return r.Super || r.Inherit || r.CreateRole || r.CreateDB || r.Replication || r.BypassRLS || r.Member || r.Owns
}

type accountFacts struct {
	Role   acctAttrs
	Tables []tableFacts
	// Partitions: rights of the role on the partitions (relispartition); the
	// owner's default privileges apply to them at creation.
	Partitions []tableFacts
	Sequences  []seqFacts
	Schemas    []schemaFacts
	Defaults   []defaultFact
	// Rights the spec never gives, named to the role:
	DBExtra     bool // CREATE or TEMP on its own database, any right on another database
	ColumnPriv  bool // column right
	GrantOption bool // WITH GRANT OPTION, on any object
	// OutsidePriv: a right named on a relation or a schema outside coverage
	// (CoverageRelations, CoverageSchemas), or a default privilege of a
	// role other than the owner.
	OutsidePriv bool
	OtherNamed  bool // functions, types, languages, FDWs, servers, parameters, large objects (except SELECT)
	// OutsideSchema: rights on the owner's relations (excluding extension
	// members) in a schema outside coverage. The default privileges
	// of Read and Write are global: a table the owner then creates there
	// receives them. See outsideSchemaOK.
	OutsideSchema []outsideRel
}

// outsideRel: rights of the role on a relation of OutsideSchema.
type outsideRel struct {
	Seq                                   bool
	Select, Insert, Update, Delete, Usage bool
	Other                                 bool // TRUNCATE, REFERENCES, TRIGGER or MAINTAIN
}

// outsideSchemaOK: Read and Write accept, on a relation of
// OutsideSchema, exactly the rights their default privileges
// give (table or sequence); nothing else, and nothing for Custom, which
// has no default. GRANT OPTION is counted separately (GrantOption).
func outsideSchemaOK(marked Preset, rels []outsideRel) bool {
	if len(rels) > 0 && marked != PresetRead && marked != PresetWrite {
		return false
	}
	w := marked == PresetWrite
	for _, r := range rels {
		switch {
		case r.Other:
			return false
		case r.Seq && (!r.Select || r.Usage != w || r.Update):
			return false
		case !r.Seq && (!r.Select || r.Insert != w || r.Update != w || r.Delete != w):
			return false
		}
	}
	return true
}

// wantedDefaults: the default privileges of a ready-made role (spec § 7.3).
func wantedDefaults(p Preset) map[string][]string {
	if p == PresetWrite {
		return map[string][]string{"r": {"DELETE", "INSERT", "SELECT", "UPDATE"}, "S": {"SELECT", "USAGE"}, "n": {"USAGE"}, "L": {"SELECT"}}
	}
	return map[string][]string{"r": {"SELECT"}, "S": {"SELECT"}, "n": {"USAGE"}, "L": {"SELECT"}}
}

// classifyAccount is the only place that compares actual rights to a ready-made
// role. marked is the marker's preset. It returns the preset to
// display, whether the account was changed outside the console, and the rights per
// table to display (nil when the ready-made role is intact: all the
// tables).
//
// Everything the spec does not give is a deviation, whatever the preset:
// attribute or membership of the role (acctAttrs.compliant), owned object,
// column right, WITH GRANT OPTION, right named on anything other than a
// table (function, type, language, another database...), right on a partition beyond those of the preset (Custom: any right
// on a partition), right outside coverage, TRUNCATE/REFERENCES/TRIGGER/MAINTAIN, UPDATE on a sequence, CREATE on a
// schema, CREATE/TEMP on the database.
//
// Read and Write are also intact when each covered table has
// exactly the rights of the preset, each sequence and each schema too, and
// the owner's default privileges are those of the preset, with no
// other. A deviation, in excess or in shortfall, gives Custom modified with the
// actual rights.
//
// Custom is not "modified" because of its table rights, it
// defines them itself; it is if it has a default privilege, a right on a
// schema with no table chosen (or the reverse), or on a sequence that is not
// attached to a table with "insert" (or the reverse).
func classifyAccount(marked Preset, f accountFacts) (Preset, bool, []TableGrant) {
	granted := make([]TableGrant, 0, len(f.Tables))
	otherTable := false
	for _, t := range f.Tables {
		if t.Other {
			otherTable = true
		}
		if t.Select || t.Insert || t.Update || t.Delete {
			granted = append(granted, t.TableGrant)
		}
	}
	sort.Slice(granted, func(i, j int) bool {
		if granted[i].Schema != granted[j].Schema {
			return granted[i].Schema < granted[j].Schema
		}
		return granted[i].Table < granted[j].Table
	})

	clean := f.Role.compliant() && !otherTable && !f.DBExtra && !f.ColumnPriv &&
		!f.GrantOption && !f.OutsidePriv && !f.OtherNamed && partitionsOK(marked, f.Partitions) &&
		outsideSchemaOK(marked, f.OutsideSchema)
	for _, s := range f.Sequences {
		if s.Update {
			clean = false
		}
	}
	for _, s := range f.Schemas {
		if s.Create {
			clean = false
		}
	}

	if marked == PresetCustom {
		if !clean || len(f.Defaults) > 0 || !customScopeOK(f) {
			return PresetCustom, true, granted
		}
		return PresetCustom, false, granted
	}
	if marked != PresetRead && marked != PresetWrite {
		return PresetCustom, true, granted
	}

	write := marked == PresetWrite
	ok := clean
	for _, t := range f.Tables {
		if !t.Select || t.Insert != write || t.Update != write || t.Delete != write {
			ok = false
		}
	}
	for _, s := range f.Sequences {
		if !s.Select || s.Usage != write {
			ok = false
		}
	}
	for _, s := range f.Schemas {
		if !s.Usage {
			ok = false
		}
	}
	if ok {
		ok = defaultsMatch(marked, f.Defaults)
	}
	if ok {
		return marked, false, nil
	}
	return PresetCustom, true, granted
}

// partitionsOK: the owner's default privileges apply to partitions
// created later, so Read and Write accept on a
// partition at most the table rights of the preset; Custom has
// none (spec § 7.3: only the chosen tables).
func partitionsOK(marked Preset, parts []tableFacts) bool {
	for _, p := range parts {
		switch {
		case p.Other:
			return false
		case marked == PresetCustom && (p.Select || p.Insert || p.Update || p.Delete):
			return false
		case marked != PresetWrite && (p.Insert || p.Update || p.Delete):
			return false
		}
	}
	return true
}

// customScopeOK: for a Custom account, USAGE on a schema exactly
// when it contains a chosen table, and USAGE+SELECT on a sequence
// exactly when it is attached to a table with "insert" (spec § 7.3).
func customScopeOK(f accountFacts) bool {
	chosen := map[string]bool{}
	insert := map[TableRef]bool{}
	for _, t := range f.Tables {
		if t.Select || t.Insert || t.Update || t.Delete {
			chosen[t.Schema] = true
		}
		if t.Insert {
			insert[t.TableRef] = true
		}
	}
	for _, s := range f.Schemas {
		if s.Usage != chosen[s.Name] {
			return false
		}
	}
	for _, s := range f.Sequences {
		want := insert[TableRef{s.AttachedSchema, s.AttachedTb}]
		if want != (s.Select && s.Usage) || (!want && (s.Select || s.Usage)) {
			return false
		}
	}
	return true
}

// defaultsMatch: the default privileges are exactly those of the preset.
func defaultsMatch(p Preset, got []defaultFact) bool {
	have := map[string][]string{}
	for _, d := range got {
		if d.InSchema {
			return false
		}
		have[d.ObjType] = append(have[d.ObjType], d.Priv)
	}
	want := wantedDefaults(p)
	if len(have) != len(want) {
		return false
	}
	for typ, w := range want {
		g := have[typ]
		sort.Strings(g)
		if len(g) != len(w) {
			return false
		}
		for i := range w {
			if g[i] != w[i] {
				return false
			}
		}
	}
	return true
}

// --- Reading from Postgres ---------------------------------------------------

// userSchema: filter of the "user's" schemas (alias n).
const userSchema = `n.nspname NOT IN ('pg_catalog', 'information_schema')
  AND n.nspname NOT LIKE 'pg\_toast%' AND n.nspname NOT LIKE 'pg\_temp\_%'`

// CoverageRelations is the single rule for the relations that the ready-made roles
// cover and that AccountTables lists, reused as is by the GRANTs:
// WHERE SQL fragment, alias c (pg_class) and n (pg_namespace). A relation
// is covered if it is in a covered schema (CoverageSchemas: without
// USAGE on its schema, a right on it would have no effect), belongs to the
// database owner, and is not an extension member (pg_depend
// 'e'), except an extension configuration table (pg_extension.extconfig).
const CoverageRelations = CoverageSchemas + ` AND ` + coverageOwnerExt

// coverageOwnerExt: the part of CoverageRelations that is not about the schema.
const coverageOwnerExt = `c.relowner = (SELECT d.datdba FROM pg_catalog.pg_database d WHERE d.datname = pg_catalog.current_database())
  AND ` + relNotExtMember

// relNotExtMember: relation c is not an extension member (pg_depend
// 'e'), except an extension configuration table (pg_extension.extconfig),
// which pg_dump backs up.
const relNotExtMember = `NOT EXISTS (SELECT 1 FROM pg_catalog.pg_depend dp
                  JOIN pg_catalog.pg_extension x ON x.oid = dp.refobjid
                  WHERE dp.classid = 'pg_catalog.pg_class'::pg_catalog.regclass AND dp.objid = c.oid
                    AND dp.refclassid = 'pg_catalog.pg_extension'::pg_catalog.regclass AND dp.deptype = 'e'
                    AND c.oid <> ALL (COALESCE(x.extconfig, '{}')))`

// outsideSchemaOwned: relation of the owner, not an extension member,
// in a user schema outside coverage (aliases c and n); for a
// partition, its whole lineage is too (ancestorsOwned). Its rights are
// read separately (accountFacts.OutsideSchema), not counted as outside coverage.
var outsideSchemaOwned = `c.relkind IN ('r', 'p', 'v', 'm', 'f', 'S') AND ` + coverageOwnerExt +
	` AND NOT (` + CoverageSchemas + `) AND (NOT c.relispartition OR ` + ancestorsOwned + `)`

// ancestorsOwned: all the ancestors of partition c belong to the
// owner, not extension members, in a user schema.
// It is ancestorsCovered without the schema condition: the default
// privileges apply to a partition created by the owner whatever
// the schema, but never under a table of another role.
var ancestorsOwned = `NOT EXISTS (SELECT 1 FROM pg_catalog.pg_partition_ancestors(c.oid) pa
  JOIN pg_catalog.pg_class pc ON pc.oid = pa.relid
  JOIN pg_catalog.pg_namespace pn ON pn.oid = pc.relnamespace
  WHERE pc.oid <> c.oid AND NOT (` + aliasParent(userSchema+` AND `+coverageOwnerExt) + `))`

// ancestorsCovered: all the ancestors of partition c (parent, grandparent...,
// pg_partition_ancestors) are covered. The aliases c and n of the fragment are
// renamed pc and pn for the ancestor.
var ancestorsCovered = `NOT EXISTS (SELECT 1 FROM pg_catalog.pg_partition_ancestors(c.oid) pa
  JOIN pg_catalog.pg_class pc ON pc.oid = pa.relid
  JOIN pg_catalog.pg_namespace pn ON pn.oid = pc.relnamespace
  WHERE pc.oid <> c.oid AND NOT (` + aliasParent(CoverageRelations) + `))`

// CoveragePartitions: the covered partitions (tables, partitioned
// or foreign tables), aliases c and n. They are not listed by AccountTables
// (their root table is), but the owner's default privileges
// apply to them, and pg_dump reads each partition directly.
var CoveragePartitions = `c.relkind IN ('r', 'p', 'f') AND c.relispartition AND ` + CoverageRelations +
	` AND ` + ancestorsCovered

func aliasParent(frag string) string {
	frag = regexp.MustCompile(`\bc\.`).ReplaceAllString(frag, "pc.")
	return regexp.MustCompile(`\bn\.`).ReplaceAllString(frag, "pn.")
}

// CoverageSchemas is the single rule for the schemas on which the ready-made
// roles have USAGE, to be reused as is by the GRANTs of task 2:
// WHERE SQL fragment, alias n (pg_namespace). A schema is covered if it
// is a user schema, belongs to the database owner (or to
// pg_database_owner, owner of public since Postgres 15) and is not a
// member of an extension.
const CoverageSchemas = userSchema + `
  AND n.nspowner IN ((SELECT d.datdba FROM pg_catalog.pg_database d WHERE d.datname = pg_catalog.current_database()),
                     (SELECT r.oid FROM pg_catalog.pg_roles r WHERE r.rolname = 'pg_database_owner'))
  AND ` + nspNotExtMember

// relNotAnyExtMember: relation c is a member of no extension, configuration
// table included (unlike relNotExtMember).
const relNotAnyExtMember = `NOT EXISTS (SELECT 1 FROM pg_catalog.pg_depend dp
                  WHERE dp.classid = 'pg_catalog.pg_class'::pg_catalog.regclass AND dp.objid = c.oid
                    AND dp.refclassid = 'pg_catalog.pg_extension'::pg_catalog.regclass AND dp.deptype = 'e')`

// nspNotExtMember: schema n is not a member of an extension.
const nspNotExtMember = `NOT EXISTS (SELECT 1 FROM pg_catalog.pg_depend dp
                  WHERE dp.classid = 'pg_catalog.pg_namespace'::pg_catalog.regclass AND dp.objid = n.oid
                    AND dp.refclassid = 'pg_catalog.pg_extension'::pg_catalog.regclass AND dp.deptype = 'e')`

// checkBase checks that base is a Basalith project (read-only, without a lock).
func (e *Engine) checkBase(ctx context.Context, base string) error {
	if err := checkName(base); err != nil {
		return err
	}
	conn, err := e.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("check project %s: %w", base, err)
	}
	defer conn.Release()
	return checkProject(ctx, conn, base)
}

// AccountTables lists the covered tables and views (CoverageRelations),
// sorted. Partitions are not listed: their parent table is.
func (e *Engine) AccountTables(ctx context.Context, base string) ([]TableRef, error) {
	if err := e.checkBase(ctx, base); err != nil {
		return nil, err
	}
	c, err := e.connectDB(ctx, base)
	if err != nil {
		return nil, fmt.Errorf("list the tables of %s: %w", base, err)
	}
	defer c.Close(context.WithoutCancel(ctx))
	rows, err := c.Query(ctx, `
SELECT n.nspname, c.relname
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f') AND NOT c.relispartition AND `+CoverageRelations+`
ORDER BY n.nspname COLLATE "C", c.relname COLLATE "C"`)
	if err != nil {
		return nil, fmt.Errorf("list the tables of %s: %w", base, err)
	}
	refs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (TableRef, error) {
		var t TableRef
		err := r.Scan(&t.Schema, &t.Table)
		return t, err
	})
	if err != nil {
		return nil, fmt.Errorf("list the tables of %s: %w", base, err)
	}
	return refs, nil
}

// ListAccounts lists the accounts of base: the roles that have the prefix
// <base>. and a Basalith marker for this database. The rights are read again from
// the catalog at each call (see classifyAccount), in a single
// read-only transaction. Read-only.
func (e *Engine) ListAccounts(ctx context.Context, base string) ([]Account, error) {
	if err := e.checkBase(ctx, base); err != nil {
		return nil, err
	}
	c, err := e.connectDB(ctx, base)
	if err != nil {
		return nil, fmt.Errorf("list the accounts of %s: %w", base, err)
	}
	defer c.Close(context.WithoutCancel(ctx))
	tx, err := c.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("list the accounts of %s: %w", base, err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	return listAccountsTx(ctx, tx, base)
}

// listAccountsTx is ListAccounts in transaction tx, opened on base.
func listAccountsTx(ctx context.Context, tx pgx.Tx, base string) ([]Account, error) {
	rows, err := tx.Query(ctx, `SELECT `+accountRoleCols+`
FROM pg_catalog.pg_roles r
WHERE pg_catalog.left(r.rolname, pg_catalog.length($1::text) + 1) = $1::text || '.'
  AND `+markLike("pg_catalog.shobj_description(r.oid, 'pg_authid')"), base)
	if err != nil {
		return nil, fmt.Errorf("list the accounts of %s: %w", base, err)
	}
	roles, err := pgx.CollectRows(rows, scanRoleRow)
	if err != nil {
		return nil, fmt.Errorf("list the accounts of %s: %w", base, err)
	}

	var ownerOID uint32
	if err := tx.QueryRow(ctx, `SELECT oid FROM pg_catalog.pg_roles WHERE rolname = $1`, base).Scan(&ownerOID); err != nil {
		return nil, fmt.Errorf("list the accounts of %s: owner: %w", base, err)
	}

	out := []Account{}
	for _, r := range roles {
		short := strings.TrimPrefix(r.role, base+".")
		if checkAccountName(short) != nil {
			continue
		}
		if b, ok := parseDeletingComment(r.comment); ok && b == base {
			out = append(out, Account{Name: short, Role: r.role, Deleting: true,
				ConnLimit: r.attrs.ConnLimit, OpenConnections: r.open})
			continue
		}
		markBase, marked, ok := parseAccountComment(r.comment)
		if !ok || markBase != base {
			continue
		}
		facts, err := readAccountFacts(ctx, tx, r.oid, ownerOID)
		if err != nil {
			return nil, fmt.Errorf("read the rights of %s: %w", r.role, err)
		}
		facts.Role = r.attrs
		preset, modified, tables := classifyAccount(marked, facts)
		// Effective rights only (heldTables): the console takes them
		// as is to change the account, and the restore to
		// reapply it; neither must give more (USAGE on a
		// schema, sequence) than what the account had. An Unsafe account, which
		// nothing changes, keeps its named rights.
		if preset == PresetCustom && !r.attrs.Unsafe() && len(tables) > 0 {
			if tables, err = heldTables(ctx, tx, r.role, tables); err != nil {
				return nil, fmt.Errorf("read the rights of %s: %w", r.role, err)
			}
		}
		out = append(out, Account{
			Name: short, Role: r.role, Preset: preset, Marked: marked, Modified: modified,
			AllTables: !modified && preset != PresetCustom,
			Tables:    tables, Unsafe: r.attrs.Unsafe(), LoginRemoved: r.attrs.loginRemoved(),
			ConnLimit: r.attrs.ConnLimit, OpenConnections: r.open,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// roleRow: a role read by accountRoleCols.
type roleRow struct {
	oid     uint32
	role    string
	comment string
	open    int
	attrs   acctAttrs
}

// accountRoleCols: columns of a role (alias r of pg_roles), read by scanRoleRow.
const accountRoleCols = `r.oid, r.rolname, COALESCE(pg_catalog.shobj_description(r.oid, 'pg_authid'), ''),
       r.rolconnlimit, r.rolsuper, r.rolinherit, r.rolcreaterole, r.rolcreatedb, r.rolreplication, r.rolbypassrls, r.rolcanlogin,
       EXISTS (SELECT 1 FROM pg_catalog.pg_auth_members m WHERE m.member = r.oid),
       EXISTS (SELECT 1 FROM pg_catalog.pg_shdepend s WHERE s.refclassid = 'pg_catalog.pg_authid'::pg_catalog.regclass
                 AND s.refobjid = r.oid AND s.deptype = 'o'),
       EXISTS (SELECT 1 FROM pg_catalog.pg_database d, LATERAL pg_catalog.aclexplode(d.datacl) a
                 WHERE d.datname = pg_catalog.current_database() AND a.grantee = r.oid AND a.privilege_type = 'CONNECT'),
       (SELECT pg_catalog.count(*)::int FROM pg_catalog.pg_stat_activity a WHERE a.usename = r.rolname),
       COALESCE(r.rolvaliduntil <> 'infinity'::pg_catalog.timestamptz, false),
       EXISTS (SELECT 1 FROM pg_catalog.pg_db_role_setting rs WHERE rs.setrole = r.oid)`

func scanRoleRow(r pgx.CollectableRow) (roleRow, error) {
	var x roleRow
	a := &x.attrs
	err := r.Scan(&x.oid, &x.role, &x.comment, &a.ConnLimit, &a.Super, &a.Inherit, &a.CreateRole, &a.CreateDB,
		&a.Replication, &a.BypassRLS, &a.CanLogin, &a.Member, &a.Owns, &a.Connect, &x.open, &a.ValidUntil, &a.Settings)
	return x, err
}

// readAccountFacts reads, in tx's database, the rights given by name to
// role role (aclexplode: never those of PUBLIC) and the default privileges
// of owner for it. Role (attributes) is filled in by the caller.
func readAccountFacts(ctx context.Context, tx pgx.Tx, role, owner uint32) (accountFacts, error) {
	var f accountFacts
	var grant, outside bool

	// Tables, views: covered relations, excluding partitions.
	rows, err := tx.Query(ctx, `
SELECT n.nspname, c.relname,
  COALESCE(pg_catalog.bool_or(a.privilege_type = 'SELECT'), false),
  COALESCE(pg_catalog.bool_or(a.privilege_type = 'INSERT'), false),
  COALESCE(pg_catalog.bool_or(a.privilege_type = 'UPDATE'), false),
  COALESCE(pg_catalog.bool_or(a.privilege_type = 'DELETE'), false),
  COALESCE(pg_catalog.bool_or(a.privilege_type IN ('TRUNCATE', 'REFERENCES', 'TRIGGER', 'MAINTAIN')), false),
  COALESCE(pg_catalog.bool_or(a.is_grantable), false)
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
LEFT JOIN LATERAL pg_catalog.aclexplode(c.relacl) a ON a.grantee = $1::oid
WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f') AND NOT c.relispartition AND `+CoverageRelations+`
GROUP BY n.nspname, c.relname`, role)
	if err != nil {
		return f, err
	}
	type tg struct {
		t tableFacts
		g bool
	}
	tgs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (tg, error) {
		var x tg
		err := r.Scan(&x.t.Schema, &x.t.Table, &x.t.Select, &x.t.Insert, &x.t.Update, &x.t.Delete, &x.t.Other, &x.g)
		return x, err
	})
	if err != nil {
		return f, err
	}
	for _, x := range tgs {
		f.Tables = append(f.Tables, x.t)
		grant = grant || x.g
	}

	// Partitions: the owner's default privileges apply to them.
	rows, err = tx.Query(ctx, `
SELECT n.nspname, c.relname,
  COALESCE(pg_catalog.bool_or(a.privilege_type = 'SELECT'), false),
  COALESCE(pg_catalog.bool_or(a.privilege_type = 'INSERT'), false),
  COALESCE(pg_catalog.bool_or(a.privilege_type = 'UPDATE'), false),
  COALESCE(pg_catalog.bool_or(a.privilege_type = 'DELETE'), false),
  COALESCE(pg_catalog.bool_or(a.privilege_type IN ('TRUNCATE', 'REFERENCES', 'TRIGGER', 'MAINTAIN')), false),
  COALESCE(pg_catalog.bool_or(a.is_grantable), false)
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
LEFT JOIN LATERAL pg_catalog.aclexplode(c.relacl) a ON a.grantee = $1::oid
WHERE `+CoveragePartitions+`
GROUP BY n.nspname, c.relname`, role)
	if err != nil {
		return f, err
	}
	pgs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (tg, error) {
		var x tg
		err := r.Scan(&x.t.Schema, &x.t.Table, &x.t.Select, &x.t.Insert, &x.t.Update, &x.t.Delete, &x.t.Other, &x.g)
		return x, err
	})
	if err != nil {
		return f, err
	}
	for _, x := range pgs {
		f.Partitions = append(f.Partitions, x.t)
		grant = grant || x.g
	}

	// Covered sequences, with the table they are attached to.
	rows, err = tx.Query(ctx, `
SELECT n.nspname, c.relname,
  COALESCE(pg_catalog.bool_or(a.privilege_type = 'SELECT'), false),
  COALESCE(pg_catalog.bool_or(a.privilege_type = 'USAGE'), false),
  COALESCE(pg_catalog.bool_or(a.privilege_type = 'UPDATE'), false),
  COALESCE(pg_catalog.bool_or(a.is_grantable), false),
  COALESCE(pg_catalog.max(tn.nspname), ''), COALESCE(pg_catalog.max(t.relname), '')
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
LEFT JOIN LATERAL pg_catalog.aclexplode(c.relacl) a ON a.grantee = $1::oid
LEFT JOIN pg_catalog.pg_depend d ON d.classid = 'pg_catalog.pg_class'::pg_catalog.regclass AND d.objid = c.oid
     AND d.refclassid = 'pg_catalog.pg_class'::pg_catalog.regclass AND d.deptype IN ('a', 'i')
LEFT JOIN pg_catalog.pg_class t ON t.oid = d.refobjid
LEFT JOIN pg_catalog.pg_namespace tn ON tn.oid = t.relnamespace
WHERE c.relkind = 'S' AND `+CoverageRelations+`
GROUP BY c.oid, n.nspname, c.relname`, role)
	if err != nil {
		return f, err
	}
	type sg struct {
		s seqFacts
		g bool
	}
	sgs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (sg, error) {
		var x sg
		err := r.Scan(&x.s.Schema, &x.s.Name, &x.s.Select, &x.s.Usage, &x.s.Update, &x.g, &x.s.AttachedSchema, &x.s.AttachedTb)
		return x, err
	})
	if err != nil {
		return f, err
	}
	for _, x := range sgs {
		f.Sequences = append(f.Sequences, x.s)
		grant = grant || x.g
	}

	// User schemas: the covered ones, plus any right named on a
	// schema outside coverage.
	rows, err = tx.Query(ctx, `
SELECT n.nspname, (`+CoverageSchemas+`),
       COALESCE(pg_catalog.bool_or(a.privilege_type = 'USAGE'), false),
       COALESCE(pg_catalog.bool_or(a.privilege_type = 'CREATE'), false),
       COALESCE(pg_catalog.bool_or(a.is_grantable), false),
       pg_catalog.count(a.grantee) > 0
FROM pg_catalog.pg_namespace n
LEFT JOIN LATERAL pg_catalog.aclexplode(n.nspacl) a ON a.grantee = $1::oid
WHERE `+userSchema+`
GROUP BY n.oid, n.nspname`, role)
	if err != nil {
		return f, err
	}
	type ng struct {
		s       schemaFacts
		covered bool
		g, any  bool
	}
	ngs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (ng, error) {
		var x ng
		err := r.Scan(&x.s.Name, &x.covered, &x.s.Usage, &x.s.Create, &x.g, &x.any)
		return x, err
	})
	if err != nil {
		return f, err
	}
	for _, x := range ngs {
		if x.covered {
			f.Schemas = append(f.Schemas, x.s)
		} else if x.any {
			f.OutsidePriv = true
		}
		grant = grant || x.g
	}

	// Default privileges of the owner.
	rows, err = tx.Query(ctx, `
SELECT d.defaclobjtype::text, d.defaclnamespace <> 0, a.privilege_type, a.is_grantable
FROM pg_catalog.pg_default_acl d, LATERAL pg_catalog.aclexplode(d.defaclacl) a
WHERE d.defaclrole = $1::oid AND a.grantee = $2::oid`, owner, role)
	if err != nil {
		return f, err
	}
	type dg struct {
		d defaultFact
		g bool
	}
	dgs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (dg, error) {
		var x dg
		err := r.Scan(&x.d.ObjType, &x.d.InSchema, &x.d.Priv, &x.g)
		return x, err
	})
	if err != nil {
		return f, err
	}
	for _, x := range dgs {
		f.Defaults = append(f.Defaults, x.d)
		grant = grant || x.g
	}

	// Owner's relations in a schema outside coverage.
	rows, err = tx.Query(ctx, `
SELECT c.relkind = 'S',
  pg_catalog.bool_or(a.privilege_type = 'SELECT'), pg_catalog.bool_or(a.privilege_type = 'INSERT'),
  pg_catalog.bool_or(a.privilege_type = 'UPDATE'), pg_catalog.bool_or(a.privilege_type = 'DELETE'),
  pg_catalog.bool_or(a.privilege_type = 'USAGE'),
  pg_catalog.bool_or(a.privilege_type IN ('TRUNCATE', 'REFERENCES', 'TRIGGER', 'MAINTAIN')),
  pg_catalog.bool_or(a.is_grantable)
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace,
     LATERAL pg_catalog.aclexplode(c.relacl) a
WHERE a.grantee = $1::oid AND `+userSchema+` AND `+outsideSchemaOwned+`
GROUP BY c.oid, c.relkind`, role)
	if err != nil {
		return f, err
	}
	type og struct {
		o outsideRel
		g bool
	}
	ogs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (og, error) {
		var x og
		err := r.Scan(&x.o.Seq, &x.o.Select, &x.o.Insert, &x.o.Update, &x.o.Delete, &x.o.Usage, &x.o.Other, &x.g)
		return x, err
	})
	if err != nil {
		return f, err
	}
	for _, x := range ogs {
		f.OutsideSchema = append(f.OutsideSchema, x.o)
		grant = grant || x.g
	}

	// Everything else, named to the role: a single round trip.
	err = tx.QueryRow(ctx, `
SELECT
  -- column right (non-dropped columns of the user schemas)
  EXISTS (SELECT 1 FROM pg_catalog.pg_attribute at
            JOIN pg_catalog.pg_class c ON c.oid = at.attrelid JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace,
            LATERAL pg_catalog.aclexplode(at.attacl) a
          WHERE a.grantee = $1::oid AND at.attnum > 0 AND NOT at.attisdropped AND `+userSchema+`),
  -- right named on a relation outside coverage, or a default privilege of another role
  EXISTS (SELECT 1 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace,
            LATERAL pg_catalog.aclexplode(c.relacl) a
          WHERE a.grantee = $1::oid AND `+userSchema+`
            AND NOT (c.relkind IN ('r', 'p', 'v', 'm', 'f', 'S') AND `+CoverageRelations+`
                     AND (NOT c.relispartition OR `+ancestorsCovered+`))
            AND NOT (`+outsideSchemaOwned+`))
  OR EXISTS (SELECT 1 FROM pg_catalog.pg_default_acl d, LATERAL pg_catalog.aclexplode(d.defaclacl) a
          WHERE a.grantee = $1::oid AND d.defaclrole <> $2::oid),
  -- CREATE/TEMP on its own database, any right on another (pg_database is shared)
  EXISTS (SELECT 1 FROM pg_catalog.pg_database d, LATERAL pg_catalog.aclexplode(d.datacl) a
          WHERE a.grantee = $1::oid
            AND NOT (d.datname = pg_catalog.current_database() AND a.privilege_type = 'CONNECT')),
  -- WITH GRANT OPTION on the database
  EXISTS (SELECT 1 FROM pg_catalog.pg_database d, LATERAL pg_catalog.aclexplode(d.datacl) a
          WHERE a.grantee = $1::oid AND a.is_grantable),
  -- functions, types, languages, FDWs, servers, parameters, large objects (except SELECT)
  EXISTS (SELECT 1 FROM pg_catalog.pg_proc p, LATERAL pg_catalog.aclexplode(p.proacl) a WHERE a.grantee = $1::oid)
  OR EXISTS (SELECT 1 FROM pg_catalog.pg_type t, LATERAL pg_catalog.aclexplode(t.typacl) a WHERE a.grantee = $1::oid)
  OR EXISTS (SELECT 1 FROM pg_catalog.pg_language l, LATERAL pg_catalog.aclexplode(l.lanacl) a WHERE a.grantee = $1::oid)
  OR EXISTS (SELECT 1 FROM pg_catalog.pg_foreign_data_wrapper w, LATERAL pg_catalog.aclexplode(w.fdwacl) a WHERE a.grantee = $1::oid)
  OR EXISTS (SELECT 1 FROM pg_catalog.pg_foreign_server s, LATERAL pg_catalog.aclexplode(s.srvacl) a WHERE a.grantee = $1::oid)
  OR EXISTS (SELECT 1 FROM pg_catalog.pg_parameter_acl p, LATERAL pg_catalog.aclexplode(p.paracl) a WHERE a.grantee = $1::oid)
  OR EXISTS (SELECT 1 FROM pg_catalog.pg_largeobject_metadata m, LATERAL pg_catalog.aclexplode(m.lomacl) a
             WHERE a.grantee = $1::oid AND (a.privilege_type <> 'SELECT' OR a.is_grantable))`, role, owner).
		Scan(&f.ColumnPriv, &outside, &f.DBExtra, &f.GrantOption, &f.OtherNamed)
	if err != nil {
		return f, err
	}
	f.OutsidePriv = f.OutsidePriv || outside
	f.GrantOption = f.GrantOption || grant
	return f, nil
}

// --- Creating and changing ---------------------------------------------------

// Connection ceiling of an account (spec § 7.2).
const (
	minAccountConnLimit = 1
	maxAccountConnLimit = 20
)

// Steps of CreateAccount and UpdateAccount, all in one transaction.
const (
	stepAccountRevoke  = "revoke the account's rights"
	stepAccountRole    = "set the account's role"
	stepAccountGrant   = "grant the account's rights"
	stepAccountDefiner = "restrict the SECURITY DEFINER functions"
)

// validateAccountSpec checks what does not need the database. An
// unknown table is refused later, in the transaction (grantAccount).
func validateAccountSpec(s AccountSpec) error {
	if err := checkAccountName(s.Name); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidAccountSpec, err)
	}
	if s.ConnLimit < minAccountConnLimit || s.ConnLimit > maxAccountConnLimit {
		return fmt.Errorf("%w: the connection ceiling must be between %d and %d (got %d)",
			ErrInvalidAccountSpec, minAccountConnLimit, maxAccountConnLimit, s.ConnLimit)
	}
	switch s.Preset {
	case PresetRead, PresetWrite:
		if len(s.Tables) > 0 {
			return fmt.Errorf("%w: role %s covers all tables, without a table list", ErrInvalidAccountSpec, s.Preset)
		}
	case PresetCustom:
		if len(s.Tables) == 0 {
			return fmt.Errorf("%w: a custom account must have at least one table", ErrInvalidAccountSpec)
		}
		seen := map[TableRef]bool{}
		for _, t := range s.Tables {
			if !t.Select && !t.Insert && !t.Update && !t.Delete {
				return fmt.Errorf("%w: table %s.%s has no right", ErrInvalidAccountSpec, t.Schema, t.Table)
			}
			if seen[t.TableRef] {
				return fmt.Errorf("%w: table %s.%s appears twice", ErrInvalidAccountSpec, t.Schema, t.Table)
			}
			seen[t.TableRef] = true
		}
	default:
		return fmt.Errorf("%w: unknown ready-made role %q", ErrInvalidAccountSpec, s.Preset)
	}
	return nil
}

// accountSentinels: the marker errors that an error from CreateAccount or
// UpdateAccount keeps (errors.Is) once cleaned.
var accountSentinels = []error{ErrInvalidAccountSpec, ErrInvalidAccountName, ErrAccountExists,
	ErrAccountNotFound, ErrAccountUnsafe, ErrAccountBusy, ErrAccountDeleting, ErrAccountLoginRemoved, ErrAccountManualFix,
	ErrProjectNotFound, ErrNotAProject, ErrInvalidName, ErrPoolerUnreachable,
	ErrWarningNotFound, context.Canceled, context.DeadlineExceeded}

// busyCodes: SQLSTATE of an operation to retry as is:
// lock_not_available (lock_timeout), serialization_failure, deadlock_detected.
var busyCodes = map[string]bool{"55P03": true, "40001": true, "40P01": true}

// scrubbedError: message already cleaned, and only the marker errors of the
// original error, plus its SQLSTATE (a *pgconn.PgError that carries only
// Code: the API log keeps it): nothing else of it (server message,
// detail, URL...) is reachable.
type scrubbedError struct {
	msg  string
	keep []error
}

func (e *scrubbedError) Error() string   { return e.msg }
func (e *scrubbedError) Unwrap() []error { return e.keep }

// scrubAccountErr is redact for the accounts: the password is removed
// from the message, and the marker errors (accountSentinels) stay visible,
// like the SQLSTATE of a server error (which is not a secret); a
// server error in busyCodes also gives ErrAccountBusy.
func scrubAccountErr(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	msg := redact(errors.New(err.Error()), secrets...).Error()
	var keep []error
	for _, k := range accountSentinels {
		if errors.Is(err, k) {
			keep = append(keep, k)
		}
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		keep = append(keep, &pgconn.PgError{Code: pgErr.Code})
		if busyCodes[pgErr.Code] && !errors.Is(err, ErrAccountBusy) {
			keep = append(keep, ErrAccountBusy)
		}
	}
	return &scrubbedError{msg: msg, keep: keep}
}

// accountRoleSQL: the attributes of an account (spec § 7.2).
func accountRoleSQL(n int) string {
	return fmt.Sprintf("LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS NOINHERIT CONNECTION LIMIT %d", n)
}

// sqlLiteral quotes an SQL string literal (standard_conforming_strings).
func sqlLiteral(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// CreateAccount creates account s.Name of database base and returns its
// credentials (the password is returned only here). The creation happens
// in a transaction, in the database: on failure or cancellation, nothing
// remains. The name must not be taken by any role of the server
// (ErrAccountExists); an invalid description, unknown table included,
// gives ErrInvalidAccountSpec.
//
// After the COMMIT, the rights are read again (see settleAccount). If the account
// exists but its rights could not be brought into line, the
// credentials are returned with the error: without them, the account would be
// unusable.
func (e *Engine) CreateAccount(ctx context.Context, base string, s AccountSpec) (AccountCredentials, error) {
	role := AccountRole(base, s.Name)
	var password string
	wrap := func(err error) error {
		return fmt.Errorf("create account %q: %w", role, scrubAccountErr(err, password))
	}
	if err := checkName(base); err != nil {
		return AccountCredentials{}, wrap(err)
	}
	if err := validateAccountSpec(s); err != nil {
		return AccountCredentials{}, wrap(err)
	}
	conn, unlock, err := e.lock(ctx)
	if err != nil {
		return AccountCredentials{}, wrap(err)
	}
	defer unlock()
	opCtx, cancelOp := context.WithTimeout(context.WithoutCancel(ctx), opTimeout)
	defer cancelOp()

	if err := checkProject(opCtx, conn, base); err != nil {
		return AccountCredentials{}, wrap(err)
	}
	var taken bool
	if err := conn.QueryRow(opCtx, `SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = $1)`, role).Scan(&taken); err != nil {
		return AccountCredentials{}, wrap(err)
	}
	if taken {
		return AccountCredentials{}, wrap(fmt.Errorf("%w: a role %q already exists", ErrAccountExists, role))
	}
	password, err = e.newPassword()
	if err != nil {
		return AccountCredentials{}, wrap(fmt.Errorf("generate the password: %w", err))
	}
	literal, err := scramLiteral(password)
	if err != nil {
		return AccountCredentials{}, wrap(err)
	}

	c, err := e.connectDB(opCtx, base)
	if err != nil {
		return AccountCredentials{}, wrap(err)
	}
	defer closeQuietly(opCtx, c)
	id := pgx.Identifier{role}.Sanitize()
	err = e.inTx(opCtx, c, func(tx pgx.Tx) error {
		if err := e.step(ctx, stepAccountRole); err != nil {
			return err
		}
		if _, err := tx.Exec(opCtx, "CREATE ROLE "+id+" "+accountRoleSQL(s.ConnLimit)+" PASSWORD "+literal); err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "42710" { // duplicate_object: created in the meantime outside Basalith
				return fmt.Errorf("%w: a role %q already exists", ErrAccountExists, role)
			}
			return fmt.Errorf("%s: %w", stepAccountRole, err)
		}
		if err := setAccountRole(opCtx, tx, base, id, s); err != nil {
			return err
		}
		return e.grantAccount(ctx, opCtx, tx, base, role, s)
	})
	if err != nil {
		return AccountCredentials{}, wrap(err)
	}
	creds := BuildAccountCredentials(e.settings, base, role, password)
	if err := waitBaseTransactions(opCtx, c); err != nil {
		return creds, wrap(fmt.Errorf("account created, but: %w", err))
	}
	if err := e.settleAccount(ctx, opCtx, c, base, role, s); err != nil {
		return creds, wrap(fmt.Errorf("account created, but: %w", err))
	}
	return creds, nil
}

// UpdateAccount replaces the rights and the ceiling of account s.Name of base
// (the name does not change, nor does the password): full revocation then
// new grant, in a single transaction, then re-read (see
// settleAccount). An unknown account, or a role without this database's
// Basalith marker, gives ErrAccountNotFound; an Unsafe account (Account.Unsafe),
// ErrAccountUnsafe; an account whose login was removed by hand
// (Account.LoginRemoved), ErrAccountLoginRemoved; nothing changes.
func (e *Engine) UpdateAccount(ctx context.Context, base string, s AccountSpec) error {
	role := AccountRole(base, s.Name)
	wrap := func(err error) error { return fmt.Errorf("change account %q: %w", role, scrubAccountErr(err)) }
	if err := checkName(base); err != nil {
		return wrap(err)
	}
	if err := validateAccountSpec(s); err != nil {
		return wrap(err)
	}
	conn, unlock, err := e.lock(ctx)
	if err != nil {
		return wrap(err)
	}
	defer unlock()
	opCtx, cancelOp := context.WithTimeout(context.WithoutCancel(ctx), opTimeout)
	defer cancelOp()

	if err := checkProject(opCtx, conn, base); err != nil {
		return wrap(err)
	}
	c, err := e.connectDB(opCtx, base)
	if err != nil {
		return wrap(err)
	}
	defer closeQuietly(opCtx, c)
	if err := e.updateAccountTx(ctx, opCtx, c, base, role, s, true); err != nil {
		return wrap(err)
	}
	if err := waitBaseTransactions(opCtx, c); err != nil {
		return wrap(err)
	}
	if err := e.settleAccount(ctx, opCtx, c, base, role, s); err != nil {
		return wrap(err)
	}
	return nil
}

// updateAccountTx is the UpdateAccount transaction: full revocation
// (rights, expiry, settings), then attributes, marker and rights of s.
// refuseLoginRemoved: see lookupAccount, checked in the transaction.
func (e *Engine) updateAccountTx(ctx, opCtx context.Context, c *pgx.Conn, base, role string, s AccountSpec, refuseLoginRemoved bool) error {
	id := pgx.Identifier{role}.Sanitize()
	return e.inTx(opCtx, c, func(tx pgx.Tx) error {
		oid, err := lookupAccount(opCtx, tx, base, role, refuseLoginRemoved)
		if err != nil {
			return err
		}
		if err := e.step(ctx, stepAccountRevoke); err != nil {
			return err
		}
		if err := revokeAccount(opCtx, tx, oid, id); err != nil {
			return fmt.Errorf("%s: %w", stepAccountRevoke, err)
		}
		if err := resetAccountRole(opCtx, tx, oid, id); err != nil {
			return fmt.Errorf("%s: %w", stepAccountRevoke, err)
		}
		if err := e.step(ctx, stepAccountRole); err != nil {
			return err
		}
		if _, err := tx.Exec(opCtx, "ALTER ROLE "+id+" "+accountRoleSQL(s.ConnLimit)); err != nil {
			return fmt.Errorf("%s: %w", stepAccountRole, err)
		}
		if err := setAccountRole(opCtx, tx, base, id, s); err != nil {
			return err
		}
		return e.grantAccount(ctx, opCtx, tx, base, role, s)
	})
}

// resetAccountRole removes the password expiry (VALID UNTIL
// 'infinity') and any setting of the role, global or per database
// (pg_db_role_setting, shared catalog).
func resetAccountRole(ctx context.Context, tx pgx.Tx, oid uint32, id string) error {
	rows, err := tx.Query(ctx, `
SELECT d.datname::text FROM pg_catalog.pg_db_role_setting rs
JOIN pg_catalog.pg_database d ON d.oid = rs.setdatabase
WHERE rs.setrole = $1::oid ORDER BY 1`, oid)
	if err != nil {
		return err
	}
	dbs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	stmts := []string{"ALTER ROLE " + id + " VALID UNTIL 'infinity'", "ALTER ROLE " + id + " RESET ALL"}
	for _, d := range dbs {
		stmts = append(stmts, "ALTER ROLE "+id+" IN DATABASE "+pgx.Identifier{d}.Sanitize()+" RESET ALL")
	}
	for _, q := range stmts {
		if _, err := tx.Exec(ctx, q); err != nil {
			return fmt.Errorf("%s: %w", q, err)
		}
	}
	return nil
}

// rowsQuerier: *pgx.Conn, or a fake in tests.
type rowsQuerier interface {
	querier
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// errBaseTxOpen: fixed message of the failed wait (waitBaseTransactions).
var errBaseTxOpen = fmt.Errorf("%w: a transaction of the database is still open (migration in progress?); the rights were set but cannot be verified", ErrAccountBusy)

// waitBaseTransactions waits for the end of the transactions of c's database (and
// that one only) in progress at the time of the call, that is, right after our COMMIT.
// A table created by a transaction opened before this COMMIT received the
// old default privileges, and is visible only once committed:
// settleAccount can see it only after. Only the transactions
// that have an id count (backend_xid: they wrote, CREATE TABLE
// included); a transaction that has not written anything yet will read the new
// defaults (they are committed, and the catalog is read again at each
// statement). Waiting by polling, bounded by tenantLockTimeout (like
// execLockBounded): it holds the global lock, and a transaction left
// open by a project must not block the others until opTimeout.
// Beyond that, errBaseTxOpen, as when the operation's timeout (ctx) expires,
// including during the first read.
func waitBaseTransactions(ctx context.Context, c rowsQuerier) error {
	rows, err := c.Query(ctx, `
SELECT a.pid, a.backend_xid::text FROM pg_catalog.pg_stat_activity a
WHERE a.datname = pg_catalog.current_database() AND a.pid <> pg_catalog.pg_backend_pid()
  AND a.backend_type = 'client backend' AND a.backend_xid IS NOT NULL`)
	if err != nil {
		if ctx.Err() != nil {
			return errBaseTxOpen
		}
		return fmt.Errorf("list the open transactions: %w", err)
	}
	type open struct {
		pid int32
		xid string
	}
	txs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (open, error) {
		var o open
		err := r.Scan(&o.pid, &o.xid)
		return o, err
	})
	if err != nil {
		if ctx.Err() != nil {
			return errBaseTxOpen
		}
		return fmt.Errorf("list the open transactions: %w", err)
	}
	if len(txs) == 0 {
		return nil
	}
	pids, xids := make([]int32, len(txs)), make([]string, len(txs))
	for i, o := range txs {
		pids[i], xids[i] = o.pid, o.xid
	}
	deadline := time.Now().Add(tenantLockTimeout)
	for {
		var left int
		if err := c.QueryRow(ctx, `
SELECT pg_catalog.count(*)::int FROM pg_catalog.pg_stat_activity a,
       ROWS FROM (pg_catalog.unnest($1::int4[]), pg_catalog.unnest($2::text[])) AS w(pid, xid)
WHERE a.pid = w.pid AND a.backend_xid::text = w.xid`, pids, xids).Scan(&left); err != nil {
			if ctx.Err() != nil {
				return errBaseTxOpen
			}
			return fmt.Errorf("wait for the open transactions: %w", err)
		}
		if left == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return errBaseTxOpen
		}
		select {
		case <-ctx.Done():
			return errBaseTxOpen
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// settleAccount reads again the committed rights of the account and compares them to s
// (accountMatches). A table created by the owner during the
// transaction received the old default privileges (the new ones
// apply only at COMMIT) and was missing from the list of covered objects: a
// second pass of UpdateAccount, under the same lock, catches it (the
// defaults are then committed, the table visible). If the rights are still
// not those of s, an ErrAccountBusy error: the application is changing
// its structure right now, the operation is to be retried.
func (e *Engine) settleAccount(ctx, opCtx context.Context, c *pgx.Conn, base, role string, s AccountSpec) error {
	busy := func(err error) error {
		if opCtx.Err() != nil {
			return fmt.Errorf("%w: operation timeout exceeded during the rights check: %w", ErrAccountBusy, err)
		}
		return err
	}
	for pass := 0; ; pass++ {
		ok, err := accountMatches(opCtx, c, base, role, s)
		if err != nil {
			return busy(fmt.Errorf("read the rights again: %w", err))
		}
		if ok {
			return nil
		}
		if pass == 1 {
			return fmt.Errorf("%w: the rights read back do not match the request (database structure changed during the operation)", ErrAccountBusy)
		}
		// Second pass on what the first just set (login
		// included): nothing more to refuse.
		if err := e.updateAccountTx(ctx, opCtx, c, base, role, s, false); err != nil {
			return busy(err)
		}
	}
}

// accountMatches: read again in a read-only transaction, the account's
// rights are intact (classifyAccount) and are exactly those of s
// (preset, ceiling; chosen tables for Custom, which classifyAccount
// compares to nothing).
func accountMatches(ctx context.Context, c *pgx.Conn, base, role string, s AccountSpec) (bool, error) {
	tx, err := c.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	rows, err := tx.Query(ctx, `SELECT `+accountRoleCols+` FROM pg_catalog.pg_roles r WHERE r.rolname = $1`, role)
	if err != nil {
		return false, err
	}
	r, err := pgx.CollectExactlyOneRow(rows, scanRoleRow)
	if err != nil {
		return false, err
	}
	markBase, marked, ok := parseAccountComment(r.comment)
	if !ok || markBase != base || marked != s.Preset || r.attrs.ConnLimit != s.ConnLimit {
		return false, nil
	}
	var ownerOID uint32
	if err := tx.QueryRow(ctx, `SELECT oid FROM pg_catalog.pg_roles WHERE rolname = $1`, base).Scan(&ownerOID); err != nil {
		return false, err
	}
	facts, err := readAccountFacts(ctx, tx, r.oid, ownerOID)
	if err != nil {
		return false, err
	}
	facts.Role = r.attrs
	preset, modified, tables := classifyAccount(marked, facts)
	if modified || preset != s.Preset {
		return false, nil
	}
	if s.Preset != PresetCustom {
		return true, nil
	}
	want := map[TableGrant]bool{}
	for _, t := range s.Tables {
		want[t] = true
	}
	if len(tables) != len(want) {
		return false, nil
	}
	for _, t := range tables {
		if !want[t] {
			return false, nil
		}
	}
	return true, nil
}

// findAccount returns the oid and attributes of account role of base, if it carries
// the marker of this database, or that of a deletion in progress (deleting);
// otherwise ErrAccountNotFound. Connect: CONNECT named on database base, read from
// pg_database (shared): q can be opened on any database.
// Settings is not read.
func findAccount(ctx context.Context, q querier, base, role string) (oid uint32, a acctAttrs, deleting bool, _ error) {
	var comment string
	err := q.QueryRow(ctx, `
SELECT r.oid, COALESCE(pg_catalog.shobj_description(r.oid, 'pg_authid'), ''),
       r.rolsuper, r.rolinherit, r.rolcreaterole, r.rolcreatedb, r.rolreplication, r.rolbypassrls, r.rolcanlogin,
       EXISTS (SELECT 1 FROM pg_catalog.pg_auth_members m WHERE m.member = r.oid),
       EXISTS (SELECT 1 FROM pg_catalog.pg_shdepend s WHERE s.refclassid = 'pg_catalog.pg_authid'::pg_catalog.regclass
                 AND s.refobjid = r.oid AND s.deptype = 'o'),
       r.rolconnlimit, COALESCE(r.rolvaliduntil <> 'infinity'::pg_catalog.timestamptz, false),
       EXISTS (SELECT 1 FROM pg_catalog.pg_database d, LATERAL pg_catalog.aclexplode(d.datacl) x
                 WHERE d.datname = $2 AND x.grantee = r.oid AND x.privilege_type = 'CONNECT')
FROM pg_catalog.pg_roles r WHERE r.rolname = $1`, role, base).
		Scan(&oid, &comment, &a.Super, &a.Inherit, &a.CreateRole, &a.CreateDB, &a.Replication, &a.BypassRLS, &a.CanLogin, &a.Member, &a.Owns,
			&a.ConnLimit, &a.ValidUntil, &a.Connect)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, a, false, fmt.Errorf("%w: %q", ErrAccountNotFound, role)
	}
	if err != nil {
		return 0, a, false, err
	}
	if b, ok := parseDeletingComment(comment); ok && b == base {
		return oid, a, true, nil
	}
	if markBase, _, ok := parseAccountComment(comment); !ok || markBase != base {
		return 0, a, false, fmt.Errorf("%w: %q is not an account of %s", ErrAccountNotFound, role, base)
	}
	return oid, a, false, nil
}

// lookupAccount returns the oid of account role of base, if it carries the marker of
// this database and can be changed: neither being deleted (marker
// deletingAccountComment: changing or regenerating it would give it LOGIN back),
// nor Unsafe, nor owner of an object; with refuseLoginRemoved, nor one whose
// login was removed by hand (acctAttrs.loginRemoved,
// ErrAccountLoginRemoved). The restore skips this: the restored database
// has no CONNECT yet, and these accounts were set aside before the swap
// (captureAccounts).
func lookupAccount(ctx context.Context, tx pgx.Tx, base, role string, refuseLoginRemoved bool) (uint32, error) {
	oid, a, deleting, err := findAccount(ctx, tx, base, role)
	if err != nil {
		return 0, err
	}
	if deleting {
		return 0, fmt.Errorf("%w: %q", ErrAccountDeleting, role)
	}
	if a.Owns {
		return 0, fmt.Errorf("%w: %q owns objects", ErrAccountUnsafe, role)
	}
	if a.Unsafe() {
		return 0, fmt.Errorf("%w: %q has an attribute or membership that the console never grants", ErrAccountUnsafe, role)
	}
	if refuseLoginRemoved && a.loginRemoved() {
		return 0, fmt.Errorf("%w: %q", ErrAccountLoginRemoved, role)
	}
	return oid, nil
}

// setAccountRole sets the marker and CONNECT on the database (nothing else at the
// database level: the full revocation removed the rest).
func setAccountRole(ctx context.Context, tx pgx.Tx, base, id string, s AccountSpec) error {
	for _, q := range []string{
		"COMMENT ON ROLE " + id + " IS " + sqlLiteral(accountComment(base, s.Preset)),
		"GRANT CONNECT ON DATABASE " + pgx.Identifier{base}.Sanitize() + " TO " + id,
	} {
		if _, err := tx.Exec(ctx, q); err != nil {
			return fmt.Errorf("%s: %w", stepAccountRole, err)
		}
	}
	return nil
}

// revokeAccount removes from the role (oid, quoted id) every named right that
// readAccountFacts can see: relations (columns included), schemas,
// routines, types, languages, FDWs, servers, large objects, parameters, databases
// of the server, and default privileges of any role. Memberships are
// not touched (an account that has some is refused, see lookupAccount).
//
// As superuser, REVOKE acts as the owner of the object and removes only
// what the owner granted (REVOKE ALL, columns included). A right
// granted by a third party is removed under that third party (SET LOCAL ROLE, like
// repairDatabaseACL), right by right and column by column: a REVOKE ALL
// under the third party would fail on the rights it does not have GRANT OPTION for.
// With CASCADE, for what the account would have passed on. Large objects are
// handled by the server (revokeLargeObjectsSQL), same rules.
func revokeAccount(ctx context.Context, tx pgx.Tx, oid uint32, id string) error {
	rows, err := tx.Query(ctx, `
SELECT o.obj, g.rolname::text, o.grantor = o.owner,
       pg_catalog.string_agg(DISTINCT o.priv, ', ' ORDER BY o.priv), COALESCE(o.col, '')
FROM (
  SELECT CASE WHEN c.relkind = 'S' THEN 'SEQUENCE ' ELSE 'TABLE ' END
           || pg_catalog.format('%I.%I', n.nspname, c.relname) AS obj,
         a.grantor, c.relowner AS owner, a.privilege_type AS priv, NULL::text AS col
    FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace,
    LATERAL pg_catalog.aclexplode(c.relacl) a WHERE a.grantee = $1::oid
  UNION ALL
  SELECT 'TABLE ' || pg_catalog.format('%I.%I', n.nspname, c.relname),
         a.grantor, c.relowner, a.privilege_type, pg_catalog.quote_ident(at.attname)
    FROM pg_catalog.pg_attribute at
    JOIN pg_catalog.pg_class c ON c.oid = at.attrelid JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace,
    LATERAL pg_catalog.aclexplode(at.attacl) a WHERE a.grantee = $1::oid
  UNION ALL
  SELECT 'SCHEMA ' || pg_catalog.quote_ident(n.nspname), a.grantor, n.nspowner, a.privilege_type, NULL
    FROM pg_catalog.pg_namespace n, LATERAL pg_catalog.aclexplode(n.nspacl) a WHERE a.grantee = $1::oid
  UNION ALL
  SELECT 'ROUTINE ' || p.oid::pg_catalog.regprocedure::text, a.grantor, p.proowner, a.privilege_type, NULL
    FROM pg_catalog.pg_proc p, LATERAL pg_catalog.aclexplode(p.proacl) a WHERE a.grantee = $1::oid
  UNION ALL
  SELECT CASE WHEN t.typtype = 'd' THEN 'DOMAIN ' ELSE 'TYPE ' END || t.oid::pg_catalog.regtype::text,
         a.grantor, t.typowner, a.privilege_type, NULL
    FROM pg_catalog.pg_type t, LATERAL pg_catalog.aclexplode(t.typacl) a WHERE a.grantee = $1::oid
  UNION ALL
  SELECT 'LANGUAGE ' || pg_catalog.quote_ident(l.lanname), a.grantor, l.lanowner, a.privilege_type, NULL
    FROM pg_catalog.pg_language l, LATERAL pg_catalog.aclexplode(l.lanacl) a WHERE a.grantee = $1::oid
  UNION ALL
  SELECT 'FOREIGN DATA WRAPPER ' || pg_catalog.quote_ident(w.fdwname), a.grantor, w.fdwowner, a.privilege_type, NULL
    FROM pg_catalog.pg_foreign_data_wrapper w, LATERAL pg_catalog.aclexplode(w.fdwacl) a WHERE a.grantee = $1::oid
  UNION ALL
  SELECT 'FOREIGN SERVER ' || pg_catalog.quote_ident(s.srvname), a.grantor, s.srvowner, a.privilege_type, NULL
    FROM pg_catalog.pg_foreign_server s, LATERAL pg_catalog.aclexplode(s.srvacl) a WHERE a.grantee = $1::oid
  UNION ALL
  -- Parameters: no owner, rights set by a superuser.
  SELECT 'PARAMETER ' || pg_catalog.quote_ident(p.parname), a.grantor, a.grantor, a.privilege_type, NULL
    FROM pg_catalog.pg_parameter_acl p, LATERAL pg_catalog.aclexplode(p.paracl) a WHERE a.grantee = $1::oid
  UNION ALL
  SELECT 'DATABASE ' || pg_catalog.quote_ident(d.datname), a.grantor, d.datdba, a.privilege_type, NULL
    FROM pg_catalog.pg_database d, LATERAL pg_catalog.aclexplode(d.datacl) a WHERE a.grantee = $1::oid
) o JOIN pg_catalog.pg_roles g ON g.oid = o.grantor
GROUP BY o.obj, g.rolname, o.grantor = o.owner, o.col
ORDER BY 1, 2, 5`, oid)
	if err != nil {
		return err
	}
	type grant struct {
		obj, grantor string
		owner        bool
		privs, col   string
	}
	grants, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (grant, error) {
		var g grant
		err := r.Scan(&g.obj, &g.grantor, &g.owner, &g.privs, &g.col)
		return g, err
	})
	if err != nil {
		return err
	}
	var stmts []string
	done := map[string]bool{}
	for _, g := range grants {
		switch {
		case g.owner && !done[g.obj]:
			done[g.obj] = true
			stmts = append(stmts, "REVOKE ALL ON "+g.obj+" FROM "+id+" CASCADE")
		case g.owner:
		case g.col != "":
			stmts = append(stmts, "SET LOCAL ROLE "+pgx.Identifier{g.grantor}.Sanitize(),
				"REVOKE "+g.privs+" ("+g.col+") ON "+g.obj+" FROM "+id+" CASCADE", "RESET ROLE")
		default:
			stmts = append(stmts, "SET LOCAL ROLE "+pgx.Identifier{g.grantor}.Sanitize(),
				"REVOKE "+g.privs+" ON "+g.obj+" FROM "+id+" CASCADE", "RESET ROLE")
		}
	}

	// Default privileges, of any role and in any schema.
	rows, err = tx.Query(ctx, `
SELECT g.rolname::text, d.defaclobjtype::text, COALESCE(n.nspname::text, '')
FROM pg_catalog.pg_default_acl d
JOIN pg_catalog.pg_roles g ON g.oid = d.defaclrole
LEFT JOIN pg_catalog.pg_namespace n ON n.oid = d.defaclnamespace
WHERE EXISTS (SELECT 1 FROM pg_catalog.aclexplode(d.defaclacl) a WHERE a.grantee = $1::oid)
ORDER BY 1, 2, 3`, oid)
	if err != nil {
		return err
	}
	type defacl struct{ role, typ, schema string }
	defs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (defacl, error) {
		var d defacl
		err := r.Scan(&d.role, &d.typ, &d.schema)
		return d, err
	})
	if err != nil {
		return err
	}
	for _, d := range defs {
		kw, ok := defaclKeyword[d.typ]
		if !ok {
			return fmt.Errorf("default privilege of unknown type %q", d.typ)
		}
		q := "ALTER DEFAULT PRIVILEGES FOR ROLE " + pgx.Identifier{d.role}.Sanitize()
		if d.schema != "" {
			q += " IN SCHEMA " + pgx.Identifier{d.schema}.Sanitize()
		}
		stmts = append(stmts, q+" REVOKE ALL ON "+kw+" FROM "+id+" CASCADE")
	}
	// Large objects: server-side, their number has no bound.
	stmts = append(stmts, revokeLargeObjectsSQL(oid, id))
	for _, q := range stmts {
		if _, err := tx.Exec(ctx, q); err != nil {
			return fmt.Errorf("%s: %w", q, err)
		}
	}
	return nil
}

// defaclKeyword: ALTER DEFAULT PRIVILEGES keyword for pg_default_acl.defaclobjtype.
var defaclKeyword = map[string]string{
	"r": "TABLES", "S": "SEQUENCES", "f": "FUNCTIONS", "T": "TYPES", "n": "SCHEMAS", "L": "LARGE OBJECTS",
}

// coverage: what the ready-made roles cover in the current database,
// per CoverageRelations, CoveragePartitions and CoverageSchemas.
type coverage struct {
	schemas    []string
	tables     []TableRef // tables and views, excluding partitions (those of AccountTables)
	partitions []TableRef
	sequences  []coveredSeq
	// The owner's large objects are not there: their number has no
	// bound, they are handled by the server (grantLargeObjectsSQL).
}

// coveredSeq: a covered sequence and the tables it is
// attached to (serial, identity: pg_depend 'a' or 'i').
type coveredSeq struct {
	TableRef
	attached []TableRef
}

func readCoverage(ctx context.Context, tx pgx.Tx) (coverage, error) {
	var cv coverage
	rows, err := tx.Query(ctx, `SELECT n.nspname::text FROM pg_catalog.pg_namespace n WHERE `+CoverageSchemas+`
ORDER BY n.nspname COLLATE "C"`)
	if err != nil {
		return cv, err
	}
	if cv.schemas, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
		return cv, err
	}

	rows, err = tx.Query(ctx, `
SELECT n.nspname::text, c.relname::text, c.relispartition
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE (c.relkind IN ('r', 'p', 'v', 'm', 'f') AND NOT c.relispartition AND `+CoverageRelations+`)
   OR (`+CoveragePartitions+`)
ORDER BY n.nspname COLLATE "C", c.relname COLLATE "C"`)
	if err != nil {
		return cv, err
	}
	type rel struct {
		TableRef
		part bool
	}
	rels, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (rel, error) {
		var x rel
		err := r.Scan(&x.Schema, &x.Table, &x.part)
		return x, err
	})
	if err != nil {
		return cv, err
	}
	for _, r := range rels {
		if r.part {
			cv.partitions = append(cv.partitions, r.TableRef)
		} else {
			cv.tables = append(cv.tables, r.TableRef)
		}
	}

	rows, err = tx.Query(ctx, `
SELECT n.nspname::text, c.relname::text, COALESCE(tn.nspname::text, ''), COALESCE(t.relname::text, '')
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
LEFT JOIN pg_catalog.pg_depend d ON d.classid = 'pg_catalog.pg_class'::pg_catalog.regclass AND d.objid = c.oid
     AND d.refclassid = 'pg_catalog.pg_class'::pg_catalog.regclass AND d.deptype IN ('a', 'i')
LEFT JOIN pg_catalog.pg_class t ON t.oid = d.refobjid
LEFT JOIN pg_catalog.pg_namespace tn ON tn.oid = t.relnamespace
WHERE c.relkind = 'S' AND `+CoverageRelations+`
ORDER BY n.nspname COLLATE "C", c.relname COLLATE "C"`)
	if err != nil {
		return cv, err
	}
	type seqRow struct{ seq, tbl TableRef }
	seqs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (seqRow, error) {
		var x seqRow
		err := r.Scan(&x.seq.Schema, &x.seq.Table, &x.tbl.Schema, &x.tbl.Table)
		return x, err
	})
	if err != nil {
		return cv, err
	}
	for _, s := range seqs {
		if n := len(cv.sequences); n == 0 || cv.sequences[n-1].TableRef != s.seq {
			cv.sequences = append(cv.sequences, coveredSeq{TableRef: s.seq})
		}
		if s.tbl.Table != "" {
			last := &cv.sequences[len(cv.sequences)-1]
			last.attached = append(last.attached, s.tbl)
		}
	}
	return cv, nil
}

// grantLargeObjectsSQL: SELECT to id (role already quoted) on each large object
// of the database owner, in chunks of grantChunk, in a single block
// run by the server: the list, which a project can make grow without
// limit, never goes through the console. Same objects as the old list
// read by readCoverage (lomowner = datdba), nothing more.
func grantLargeObjectsSQL(id string) string {
	return `DO $basalith$
DECLARE q text;
BEGIN
  FOR q IN
    SELECT 'GRANT SELECT ON LARGE OBJECT ' || pg_catalog.string_agg(s.o::text, ', ' ORDER BY s.o) || ' TO ' || ` + sqlLiteral(id) + `
    FROM (SELECT m.oid AS o, (pg_catalog.row_number() OVER (ORDER BY m.oid) - 1) / ` + fmt.Sprint(grantChunk) + ` AS g
          FROM pg_catalog.pg_largeobject_metadata m
          WHERE m.lomowner = (SELECT d.datdba FROM pg_catalog.pg_database d
                              WHERE d.datname = pg_catalog.current_database())) s
    GROUP BY s.g ORDER BY s.g
  LOOP
    EXECUTE q;
  END LOOP;
END
$basalith$`
}

// revokeLargeObjectsSQL: revokeAccount for large objects, in a single
// block run by the server (like grantLargeObjectsSQL): for each
// right named to role oid (quoted id), REVOKE ALL ... CASCADE if it comes from
// the owner, otherwise, under the one who gave it (SET LOCAL ROLE), REVOKE of
// those rights only ... CASCADE.
func revokeLargeObjectsSQL(oid uint32, id string) string {
	lit := sqlLiteral(id)
	return `DO $basalith$
DECLARE r record;
BEGIN
  FOR r IN
    SELECT m.oid::text AS lo, g.rolname::text AS grantor, a.grantor = m.lomowner AS by_owner,
           pg_catalog.string_agg(DISTINCT a.privilege_type, ', ') AS privs
    FROM pg_catalog.pg_largeobject_metadata m
    CROSS JOIN LATERAL pg_catalog.aclexplode(m.lomacl) a
    JOIN pg_catalog.pg_roles g ON g.oid = a.grantor
    WHERE a.grantee = ` + fmt.Sprint(oid) + `::pg_catalog.oid
    GROUP BY m.oid, g.rolname, a.grantor = m.lomowner
    ORDER BY m.oid, 2
  LOOP
    IF r.by_owner THEN
      EXECUTE 'REVOKE ALL ON LARGE OBJECT ' || r.lo || ' FROM ' || ` + lit + ` || ' CASCADE';
    ELSE
      EXECUTE 'SET LOCAL ROLE ' || pg_catalog.quote_ident(r.grantor);
      EXECUTE 'REVOKE ' || r.privs || ' ON LARGE OBJECT ' || r.lo || ' FROM ' || ` + lit + ` || ' CASCADE';
      EXECUTE 'RESET ROLE';
    END IF;
  END LOOP;
END
$basalith$`
}

// grantChunk: number of objects named per GRANT statement.
const grantChunk = 500

// grantOn returns the GRANT privs ON kind <objects> TO id statements, in chunks.
func grantOn(privs, kind string, objs []string, id string) []string {
	var out []string
	for len(objs) > 0 {
		n := min(len(objs), grantChunk)
		out = append(out, "GRANT "+privs+" ON "+kind+" "+strings.Join(objs[:n], ", ")+" TO "+id)
		objs = objs[n:]
	}
	return out
}

func relIdents(refs []TableRef) []string {
	out := make([]string, len(refs))
	for i, r := range refs {
		out[i] = pgx.Identifier{r.Schema, r.Table}.Sanitize()
	}
	return out
}

// tablePrivs: the SQL list of the rights on a chosen table.
func tablePrivs(t TableGrant) string {
	var p []string
	for _, x := range []struct {
		on   bool
		priv string
	}{{t.Select, "SELECT"}, {t.Insert, "INSERT"}, {t.Update, "UPDATE"}, {t.Delete, "DELETE"}} {
		if x.on {
			p = append(p, x.priv)
		}
	}
	return strings.Join(p, ", ")
}

// grantAccount sets the rights of s on role role (spec § 7.3), on
// exactly what CoverageRelations, CoveragePartitions and
// CoverageSchemas cover: never "ON ALL TABLES IN SCHEMA", which would reach the
// views of an extension. Then removes EXECUTE from PUBLIC on the
// SECURITY DEFINER functions (spec § 7.4). owner is the database owner.
func (e *Engine) grantAccount(ctx, opCtx context.Context, tx pgx.Tx, owner, role string, s AccountSpec) error {
	if err := e.step(ctx, stepAccountGrant); err != nil {
		return err
	}
	id := pgx.Identifier{role}.Sanitize()
	cv, err := readCoverage(opCtx, tx)
	if err != nil {
		return fmt.Errorf("%s: read the covered objects: %w", stepAccountGrant, err)
	}
	var stmts []string
	switch s.Preset {
	case PresetRead, PresetWrite:
		tbl, seq := "SELECT", "SELECT"
		if s.Preset == PresetWrite {
			tbl, seq = "SELECT, INSERT, UPDATE, DELETE", "SELECT, USAGE"
		}
		schemas := make([]string, len(cv.schemas))
		for i, n := range cv.schemas {
			schemas[i] = pgx.Identifier{n}.Sanitize()
		}
		seqs := make([]TableRef, len(cv.sequences))
		for i, q := range cv.sequences {
			seqs[i] = q.TableRef
		}
		stmts = append(stmts, grantOn("USAGE", "SCHEMA", schemas, id)...)
		stmts = append(stmts, grantOn(tbl, "TABLE", relIdents(slices.Concat(cv.tables, cv.partitions)), id)...)
		stmts = append(stmts, grantOn(seq, "SEQUENCE", relIdents(seqs), id)...)
		stmts = append(stmts, grantLargeObjectsSQL(id))
		// Default privileges of the owner, without IN SCHEMA: exactly
		// those classifyAccount expects.
		defaults := wantedDefaults(s.Preset)
		types := make([]string, 0, len(defaults))
		for typ := range defaults {
			types = append(types, typ)
		}
		sort.Strings(types)
		for _, typ := range types {
			stmts = append(stmts, "ALTER DEFAULT PRIVILEGES FOR ROLE "+pgx.Identifier{owner}.Sanitize()+
				" GRANT "+strings.Join(defaults[typ], ", ")+" ON "+defaclKeyword[typ]+" TO "+id)
		}
	case PresetCustom:
		known := map[TableRef]bool{}
		for _, t := range cv.tables {
			known[t] = true
		}
		usage := map[string]bool{}
		insert := map[TableRef]bool{}
		for _, t := range s.Tables {
			if !known[t.TableRef] {
				return unknownTable(opCtx, tx, t.TableRef)
			}
			stmts = append(stmts, "GRANT "+tablePrivs(t)+" ON TABLE "+pgx.Identifier{t.Schema, t.Table}.Sanitize()+" TO "+id)
			usage[t.Schema] = true
			if t.Insert {
				insert[t.TableRef] = true
			}
		}
		var schemas []string
		for _, n := range cv.schemas {
			if usage[n] {
				schemas = append(schemas, pgx.Identifier{n}.Sanitize())
			}
		}
		var seqs []TableRef
		for _, q := range cv.sequences {
			for _, a := range q.attached {
				if insert[a] {
					seqs = append(seqs, q.TableRef)
					break
				}
			}
		}
		stmts = append(stmts, grantOn("USAGE", "SCHEMA", schemas, id)...)
		stmts = append(stmts, grantOn("USAGE, SELECT", "SEQUENCE", relIdents(seqs), id)...)
	}
	for _, q := range stmts {
		if _, err := tx.Exec(opCtx, q); err != nil {
			return fmt.Errorf("%s: %w", stepAccountGrant, err)
		}
	}

	if err := e.step(ctx, stepAccountDefiner); err != nil {
		return err
	}
	if err := restrictSecurityDefiners(opCtx, tx); err != nil {
		return fmt.Errorf("%s: %w", stepAccountDefiner, err)
	}
	return nil
}

// unknownTable: the error for a chosen table outside coverage. A table of the
// owner in a schema outside coverage (CoverageSchemas) is named
// as such: without USAGE on its schema, giving it would have no effect.
func unknownTable(ctx context.Context, tx pgx.Tx, t TableRef) error {
	var inOtherSchema bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = $1 AND c.relname = $2 AND c.relkind IN ('r', 'p', 'v', 'm', 'f') AND NOT c.relispartition
  AND `+userSchema+` AND `+coverageOwnerExt+`)`, t.Schema, t.Table).Scan(&inOtherSchema)
	if err != nil {
		return err
	}
	if inOtherSchema {
		return fmt.Errorf("%w: table %s.%s is in a schema outside coverage", ErrInvalidAccountSpec, t.Schema, t.Table)
	}
	return fmt.Errorf("%w: unknown table %s.%s", ErrInvalidAccountSpec, t.Schema, t.Table)
}

// restrictSecurityDefiners removes EXECUTE from PUBLIC on the SECURITY DEFINER
// functions and procedures of the database whose owner is not a
// superuser, when PUBLIC has it (spec § 7.4). The owner keeps its right.
// Same selection as the WarningSecurityDefiner warning
// (readSecurityDefiners): what an account creation restricts is
// exactly what the page reports, and the other way around.
func restrictSecurityDefiners(ctx context.Context, tx pgx.Tx) error {
	defs, err := readSecurityDefiners(ctx, tx)
	if err != nil {
		return err
	}
	for _, d := range defs {
		if err := execAllTx(ctx, tx, d.revoke); err != nil {
			return fmt.Errorf("%s: %w", d.Object, err)
		}
	}
	return nil
}

// --- Password and deletion ---------------------------------------------------

// Steps of ResetAccountPassword, DeleteAccount and of the deletion of the
// accounts of a database (Delete).
const (
	stepAccountPassword  = "change the account's password"
	stepAccountNoLogin   = "remove the account's login"
	stepAccountCut       = "cut the account's connections"
	stepAccountDropOwned = "remove the account's rights and objects"
	stepAccountDrop      = "drop the account's role"
)

// ResetAccountPassword replaces the password of account name of base and
// returns its new credentials (the password is returned only here).
// Only the SCRAM verifier is sent to Postgres.
//
// After ALTER ROLE, the open connections of the account, and of it alone, are
// cut (cutAccount): the application continues. Cut after, never before:
// a connection opened with the old password after ALTER ROLE is
// refused, but an authentication already under way could succeed.
//
// Like ResetPassword, once the password is changed, the credentials
// are always returned, even with an error. An account without the
// database marker gives ErrAccountNotFound; an Unsafe account, ErrAccountUnsafe; an
// account whose login was removed by hand, ErrAccountLoginRemoved;
// nothing changes.
func (e *Engine) ResetAccountPassword(ctx context.Context, base, name string) (AccountCredentials, error) {
	role := AccountRole(base, name)
	var password string
	wrap := func(err error) error {
		return fmt.Errorf("regenerate the password of account %q: %w", role, scrubAccountErr(err, password))
	}
	if err := checkName(base); err != nil {
		return AccountCredentials{}, wrap(err)
	}
	if err := checkAccountName(name); err != nil {
		return AccountCredentials{}, wrap(err)
	}
	conn, unlock, err := e.lock(ctx)
	if err != nil {
		return AccountCredentials{}, wrap(err)
	}
	defer unlock()
	opCtx, cancelOp := context.WithTimeout(context.WithoutCancel(ctx), opTimeout)
	defer cancelOp()

	if err := checkProject(opCtx, conn, base); err != nil {
		return AccountCredentials{}, wrap(err)
	}
	password, err = e.newPassword()
	if err != nil {
		return AccountCredentials{}, wrap(fmt.Errorf("generate the password: %w", err))
	}
	literal, err := scramLiteral(password)
	if err != nil {
		return AccountCredentials{}, wrap(err)
	}
	id := pgx.Identifier{role}.Sanitize()
	// Check and change in the same transaction: the account cannot
	// become Unsafe, or lose its login, between the two.
	err = e.inTx(opCtx, conn, func(tx pgx.Tx) error {
		if _, err := lookupAccount(opCtx, tx, base, role, true); err != nil {
			return err
		}
		if err := e.step(ctx, stepAccountPassword); err != nil {
			return err
		}
		if _, err := tx.Exec(opCtx, "ALTER ROLE "+id+" WITH PASSWORD "+literal); err != nil {
			return fmt.Errorf("%s: %w", stepAccountPassword, err)
		}
		return nil
	})
	if err != nil {
		return AccountCredentials{}, wrap(err)
	}
	creds := BuildAccountCredentials(e.settings, base, role, password)

	// No more cancellation from here: the password is changed.
	if err := e.cutAccount(opCtx, conn, role, false); err != nil {
		return creds, wrap(fmt.Errorf("password changed, but: %w", err))
	}
	return creds, nil
}

// cutAccount cuts the connections of role role, and of it alone: its PgBouncer
// clients (KillUserClients, on the database as on the session alias), then
// its Postgres sessions on all databases (pg_terminate_backend on
// usename). PgBouncer does not reauthenticate an already connected client: cutting
// on the Postgres side would not be enough. Never killSessions, which cuts the whole
// database, application included. Both cuts are attempted, even if the
// first fails.
//
// With wait (deletion), each session is waited for until it ends
// (pg_terminate_backend(pid, timeout)), the whole bounded by
// tenantLockTimeout, since the global lock is held: DROP OWNED starts
// only once the account's sessions are gone. A session still
// there beyond that gives ErrAccountBusy.
func (e *Engine) cutAccount(ctx context.Context, conn *pgxpool.Conn, role string, wait bool) error {
	if e.beforeStep != nil {
		e.beforeStep(stepAccountCut)
	}
	var errs []error
	if err := e.pooler.KillUserClients(ctx, role); err != nil {
		errs = append(errs, fmt.Errorf("%s in PgBouncer: %w", stepAccountCut, err))
	}
	if err := terminateRole(ctx, conn, role, wait); err != nil {
		errs = append(errs, fmt.Errorf("%s in Postgres: %w", stepAccountCut, err))
	}
	return errors.Join(errs...)
}

// terminateRole ends the Postgres sessions of role (see cutAccount).
func terminateRole(ctx context.Context, conn *pgxpool.Conn, role string, wait bool) error {
	const sessions = `FROM pg_catalog.pg_stat_activity a WHERE a.usename = $1 AND a.pid <> pg_catalog.pg_backend_pid()`
	if !wait {
		_, err := conn.Exec(ctx, `SELECT pg_catalog.pg_terminate_backend(a.pid) `+sessions, role)
		return err
	}
	rows, err := conn.Query(ctx, `SELECT a.pid `+sessions, role)
	if err != nil {
		return err
	}
	pids, err := pgx.CollectRows(rows, pgx.RowTo[int32])
	if err != nil || len(pids) == 0 {
		return err
	}
	// All signaled first, then each waited for on its share of the timeout.
	if _, err := conn.Exec(ctx, `SELECT pg_catalog.pg_terminate_backend(p) FROM pg_catalog.unnest($1::int4[]) AS p`, pids); err != nil {
		return err
	}
	per := max(tenantLockTimeout.Milliseconds()/int64(len(pids)), 100)
	for _, pid := range pids {
		// A session already gone returns false (with a warning): no effect.
		if _, err := conn.Exec(ctx, `SELECT pg_catalog.pg_terminate_backend($1::int4, $2::int8)`, pid, per); err != nil {
			return err
		}
	}
	var left int
	if err := conn.QueryRow(ctx, `SELECT pg_catalog.count(*)::int `+sessions, role).Scan(&left); err != nil {
		return err
	}
	if left > 0 {
		return fmt.Errorf("%w: %d session(s) of the account still open", ErrAccountBusy, left)
	}
	return nil
}

// disableAccount removes the login from the role (NOLOGIN, no password),
// before any cut: no reconnection possible anymore. In the same
// transaction, the marker becomes deletingAccountComment: the deletion in
// progress is visible (Account.Deleting) and refused by Reset and Update.
func (e *Engine) disableAccount(ctx context.Context, tx pgx.Tx, base, role string) error {
	id := pgx.Identifier{role}.Sanitize()
	for _, q := range []string{
		"ALTER ROLE " + id + " WITH NOLOGIN PASSWORD NULL",
		"COMMENT ON ROLE " + id + " IS " + sqlLiteral(deletingAccountComment(base)),
	} {
		if _, err := tx.Exec(ctx, q); err != nil {
			return fmt.Errorf("%s: %w", stepAccountNoLogin, err)
		}
	}
	return nil
}

// DeleteAccount deletes account name of base: login removed
// (NOLOGIN), connections of the account alone cut (cutAccount), DROP OWNED BY
// in the database and in any other database where pg_shdepend finds rights for it
// (in the other databases: rights only), then DROP OWNED (shared
// objects) and DROP ROLE. An Unsafe account can be deleted (DROP OWNED removes
// what it owns in its database), except a superuser (ErrAccountUnsafe); a
// role without the database marker, ErrAccountNotFound.
//
// An account that owns an object outside its database (another database, or a
// shared object such as a database) is refused before any change
// (ErrAccountManualFix, the message names the databases and counts the objects):
// never a destruction or a REASSIGN OWNED outside the database. The check
// is done again in each DROP OWNED transaction outside the database; if an
// object appeared in the meantime, the account stays disabled, nothing is destroyed.
//
// Once the login is removed, DeleteAccount goes all the way. On
// failure (lock held by the application: ErrAccountBusy), the account stays,
// with no possible login, and a new deletion finishes the job.
func (e *Engine) DeleteAccount(ctx context.Context, base, name string) error {
	role := AccountRole(base, name)
	wrap := func(err error) error { return fmt.Errorf("delete account %q: %w", role, scrubAccountErr(err)) }
	if err := checkName(base); err != nil {
		return wrap(err)
	}
	if err := checkAccountName(name); err != nil {
		return wrap(err)
	}
	conn, unlock, err := e.lock(ctx)
	if err != nil {
		return wrap(err)
	}
	defer unlock()
	opCtx, cancelOp := context.WithTimeout(context.WithoutCancel(ctx), opTimeout)
	defer cancelOp()

	if err := checkProject(opCtx, conn, base); err != nil {
		return wrap(err)
	}
	var oid uint32
	err = e.inTx(opCtx, conn, func(tx pgx.Tx) error {
		var a acctAttrs
		var err error
		oid, a, _, err = findAccount(opCtx, tx, base, role)
		if err != nil {
			return err
		}
		if a.Super {
			return fmt.Errorf("%w: %q is a superuser, deletion refused", ErrAccountUnsafe, role)
		}
		if err := ownedOutside(opCtx, tx, base, role, oid); err != nil {
			return err
		}
		if err := e.step(ctx, stepAccountNoLogin); err != nil {
			return err
		}
		return e.disableAccount(opCtx, tx, base, role)
	})
	if err != nil {
		return wrap(err)
	}
	// No more cancellation from here: the account no longer connects.
	again := func(err error) error {
		return wrap(fmt.Errorf("account disabled but not deleted: %w; run the deletion again", err))
	}
	if err := e.cutAccount(opCtx, conn, role, true); err != nil {
		return again(err)
	}
	if err := e.dropOwnedInDatabases(opCtx, conn, base, role, oid); err != nil {
		return again(err)
	}
	if e.beforeStep != nil {
		e.beforeStep(stepAccountDrop)
	}
	id := pgx.Identifier{role}.Sanitize()
	if err := e.inTx(opCtx, conn, func(tx pgx.Tx) error {
		// The postgres database is outside the account's database: same recheck.
		if err := ownedOutside(opCtx, tx, base, role, oid); err != nil {
			return err
		}
		for _, q := range []string{"DROP OWNED BY " + id, "DROP ROLE " + id} {
			if _, err := tx.Exec(opCtx, q); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		if pgCode(err) == "2BP01" {
			return again(fmt.Errorf("%s: rights or objects in an unreachable database still depend on it: %w", stepAccountDrop, err))
		}
		return again(fmt.Errorf("%s: %w", stepAccountDrop, err))
	}
	return nil
}

// manualFixError: a refusal that a new attempt will not fix
// (objects of the account outside its database); the message says what to fix. It is
// recognized by ErrAccountManualFix, even once cleaned
// (scrubAccountErr).
type manualFixError struct{ error }

func (m manualFixError) Unwrap() error        { return m.error }
func (m manualFixError) Is(target error) bool { return target == ErrAccountManualFix }

// ownedOutside refuses (manualFixError) an account that owns an object outside
// its database base: in another database, or a shared object (a database,
// dbid = 0). Basalith never destroys another project's object, and never
// gives it to anyone (REASSIGN OWNED would make code written by the account
// (SECURITY DEFINER function, view, trigger) that of another
// owner). Rights (deptype 'a') elsewhere do not block: DROP
// OWNED removes them. To call before any destructive step.
func ownedOutside(ctx context.Context, q interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}, base, role string, oid uint32) error {
	rows, err := q.Query(ctx, `
SELECT CASE WHEN s.dbid = 0 THEN '' ELSE COALESCE(d.datname::text, 'oid ' || s.dbid::text) END, pg_catalog.count(*)::int
FROM pg_catalog.pg_shdepend s LEFT JOIN pg_catalog.pg_database d ON d.oid = s.dbid
WHERE s.refclassid = 'pg_catalog.pg_authid'::pg_catalog.regclass AND s.refobjid = $1::oid AND s.deptype = 'o'
  AND (s.dbid = 0 OR d.datname IS DISTINCT FROM $2::text)
GROUP BY 1 ORDER BY 1`, oid, base)
	if err != nil {
		return fmt.Errorf("list the objects of the account: %w", err)
	}
	type where struct {
		db string
		n  int
	}
	ws, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (where, error) {
		var w where
		err := r.Scan(&w.db, &w.n)
		return w, err
	})
	if err != nil {
		return fmt.Errorf("list the objects of the account: %w", err)
	}
	if len(ws) == 0 {
		return nil
	}
	parts := make([]string, 0, len(ws))
	for _, w := range ws {
		if w.db == "" {
			parts = append(parts, fmt.Sprintf("%d shared object(s) (database, tablespace...)", w.n))
		} else {
			parts = append(parts, fmt.Sprintf("%d object(s) in database %s", w.n, w.db))
		}
	}
	return manualFixError{fmt.Errorf("%q owns %s: delete them or change their owner by hand, then run again; nothing was destroyed outside the database",
		role, strings.Join(parts, ", "))}
}

// dropOwnedInDatabases runs DROP OWNED BY role in base, then in each
// other database where pg_shdepend finds a right or an object for it (granted outside
// the console), each in its own transaction under tenantLockTimeout. In another
// database, the account owns nothing (ownedOutside checked it before):
// DROP OWNED removes only rights there.
func (e *Engine) dropOwnedInDatabases(ctx context.Context, conn *pgxpool.Conn, base, role string, oid uint32) error {
	if e.beforeStep != nil {
		e.beforeStep(stepAccountDropOwned)
	}
	rows, err := conn.Query(ctx, `
SELECT DISTINCT d.datname::text FROM pg_catalog.pg_shdepend s JOIN pg_catalog.pg_database d ON d.oid = s.dbid
WHERE s.refclassid = 'pg_catalog.pg_authid'::pg_catalog.regclass AND s.refobjid = $1::oid
  AND d.datallowconn AND d.datname <> $2
ORDER BY 1`, oid, base)
	if err != nil {
		return fmt.Errorf("%s: list the databases: %w", stepAccountDropOwned, err)
	}
	others, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("%s: list the databases: %w", stepAccountDropOwned, err)
	}
	id := pgx.Identifier{role}.Sanitize()
	for _, db := range append([]string{base}, others...) {
		c, err := e.connectDB(ctx, db)
		if err != nil {
			return fmt.Errorf("%s (%s): %w", stepAccountDropOwned, db, err)
		}
		err = e.inTx(ctx, c, func(tx pgx.Tx) error {
			// Rechecked in the transaction itself: an object that appeared outside the
			// database since the DeleteAccount check is never destroyed.
			if db != base {
				if err := ownedOutside(ctx, tx, base, role, oid); err != nil {
					return err
				}
			}
			_, err := tx.Exec(ctx, "DROP OWNED BY "+id)
			return err
		})
		closeQuietly(ctx, c)
		if err != nil {
			return fmt.Errorf("%s (%s): %w", stepAccountDropOwned, db, err)
		}
	}
	return nil
}

// baseAccountRoles returns, sorted, the roles of the accounts of base: prefix
// <base>. and marker of this database, like ListAccounts. Superuser accounts
// are returned separately (supers): Basalith does not delete a superuser slipped
// in on it, even with its database (see superAccountsErr). Roles with the
// prefix but no marker are not Basalith's and are not returned.
func baseAccountRoles(ctx context.Context, conn *pgxpool.Conn, base string) (roles, supers []string, _ error) {
	rows, err := conn.Query(ctx, `
SELECT r.rolname::text, COALESCE(pg_catalog.shobj_description(r.oid, 'pg_authid'), ''), r.rolsuper
FROM pg_catalog.pg_roles r
WHERE pg_catalog.left(r.rolname, pg_catalog.length($1::text) + 1) = $1::text || '.'
ORDER BY 1`, base)
	if err != nil {
		return nil, nil, fmt.Errorf("list the accounts: %w", err)
	}
	type row struct {
		role, comment string
		super         bool
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		err := r.Scan(&x.role, &x.comment, &x.super)
		return x, err
	})
	if err != nil {
		return nil, nil, fmt.Errorf("list the accounts: %w", err)
	}
	for _, x := range all {
		markBase, _, ok := parseAccountComment(x.comment)
		if b, del := parseDeletingComment(x.comment); del {
			markBase, ok = b, true
		}
		if !ok || markBase != base || checkAccountName(strings.TrimPrefix(x.role, base+".")) != nil {
			continue
		}
		if x.super {
			supers = append(supers, x.role)
		} else {
			roles = append(roles, x.role)
		}
	}
	return roles, supers, nil
}

// superAccountsErr: ErrAccountUnsafe naming the superuser accounts, nil
// if there are none.
func superAccountsErr(supers []string) error {
	if len(supers) == 0 {
		return nil
	}
	return fmt.Errorf("%w: superuser account(s) %s; set them back to NOSUPERUSER before dropping the database", ErrAccountUnsafe, strings.Join(supers, ", "))
}

// retiredAccountComment replaces the marker of an account that the deletion of
// its database could only neutralize: parseAccountComment refuses it, so a
// database recreated with the same name does not take it over (nor ListAccounts, nor
// UpdateAccount, which would give it LOGIN back), and its name stays taken.
const retiredAccountComment = "basalith-account-removed:v2"

// retireAccount removes an account of an already deleted database (Delete):
// login removed, connections cut, then retireRole (DROP OWNED from
// the postgres database, DROP ROLE; neutralized if it cannot be dropped). An
// account kept because rights of another database depend on it
// (2BP01) loses its marker in the same transaction (retiredAccountComment).
// Any other failure leaves it: a new deletion takes it up again.
//
// An account that owns an object outside its database (ownedOutside) is
// disabled (NOLOGIN, deletion-in-progress marker) and cut, but neither DROP
// OWNED nor DROP ROLE is run: manualFixError. The check
// is done again in the DROP OWNED transaction.
func (e *Engine) retireAccount(ctx context.Context, conn *pgxpool.Conn, base, role string) error {
	var oid uint32
	var blocked error
	err := e.inTx(ctx, conn, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT oid FROM pg_catalog.pg_roles WHERE rolname = $1`, role).Scan(&oid); err != nil {
			return err
		}
		// Only the refusal (manualFixError, a message of ours) is kept in
		// blocked; a read error comes out through err, cleaned by redact.
		if err := ownedOutside(ctx, tx, base, role, oid); err != nil {
			if !errors.Is(err, ErrAccountManualFix) {
				return err
			}
			blocked = err
		}
		// Disabled even if blocked: NOLOGIN and the deletion-in-progress marker
		// destroy nothing, and the database is no longer there to take it up again.
		return e.disableAccount(ctx, tx, base, role)
	})
	if err != nil {
		return fmt.Errorf("%s: %w: run the operation again", role, redact(err))
	}
	if err := e.cutAccount(ctx, conn, role, true); err != nil {
		return fmt.Errorf("%s: %w: run the operation again", role, err)
	}
	if blocked != nil {
		return blocked // neither DROP OWNED nor DROP ROLE
	}
	scrub := func(err error) error { return redact(err) }
	var dropErr error
	err = e.inTx(ctx, conn, func(tx pgx.Tx) error {
		// Rechecked in the DROP OWNED transaction (postgres database): an
		// object that appeared in the meantime outside the database is never destroyed.
		if err := ownedOutside(ctx, tx, base, role, oid); err != nil {
			// Only the refusal (a message of ours) is returned as is; a read
			// error goes through scrub, like any other.
			if errors.Is(err, ErrAccountManualFix) {
				blocked = err
			}
			return err
		}
		var err error
		dropErr, err = retireRole(ctx, tx, role, e.log, scrub)
		if err != nil || pgCode(dropErr) != "2BP01" {
			return err
		}
		_, err = tx.Exec(ctx, "COMMENT ON ROLE "+pgx.Identifier{role}.Sanitize()+" IS "+sqlLiteral(retiredAccountComment))
		return err
	})
	switch {
	case blocked != nil:
		return blocked
	case err != nil:
		return fmt.Errorf("%s: %w", role, scrub(err))
	case dropErr == nil:
		return nil
	case pgCode(dropErr) == "2BP01":
		e.log.Warn("account kept but neutralized and unmarked: rights or objects of another database depend on it", "role", role)
		return nil
	}
	return fmt.Errorf("%s: role neutralized but not dropped (%w): run the operation again", role, scrub(dropErr))
}

// lockObject: shared object whose lock holders withLockHolders looks for.
type lockObject struct{ catalog, oidQuery string }

var (
	holderDatabase = lockObject{"pg_catalog.pg_database", `SELECT oid FROM pg_catalog.pg_database WHERE datname = $1`}
	holderRole     = lockObject{"pg_catalog.pg_authid", `SELECT oid FROM pg_catalog.pg_roles WHERE rolname = $1`}
)

// withLockHolders adds to err the roles of the other sessions that hold a
// lock on the shared object name (database or role): enough to name who prevents
// a deletion. Role names only, never a password. Best effort: if the read fails,
// err is returned as is.
func withLockHolders(ctx context.Context, conn *pgxpool.Conn, err error, obj lockObject, name string) error {
	var oid uint32
	if conn.QueryRow(ctx, obj.oidQuery, name).Scan(&oid) != nil {
		return err
	}
	rows, qErr := conn.Query(ctx, `
SELECT DISTINCT a.usename::text FROM pg_catalog.pg_locks l JOIN pg_catalog.pg_stat_activity a ON a.pid = l.pid
WHERE l.locktype = 'object' AND l.granted AND l.classid = $1::pg_catalog.regclass AND l.objid = $2::oid
  AND a.usename IS NOT NULL AND l.pid <> pg_catalog.pg_backend_pid()
ORDER BY 1`, obj.catalog, oid)
	if qErr != nil {
		return err
	}
	names, qErr := pgx.CollectRows(rows, pgx.RowTo[string])
	if qErr != nil || len(names) == 0 {
		return err
	}
	return fmt.Errorf("%w (lock held by: %s)", err, strings.Join(names, ", "))
}

// accountsOwnedOutside: ownedOutside for each account, errors gathered.
func accountsOwnedOutside(ctx context.Context, conn *pgxpool.Conn, base string, roles []string) error {
	var errs []error
	for _, r := range roles {
		var oid uint32
		if err := conn.QueryRow(ctx, `SELECT oid FROM pg_catalog.pg_roles WHERE rolname = $1`, r).Scan(&oid); err != nil {
			return fmt.Errorf("read account %s: %w", r, err)
		}
		if err := ownedOutside(ctx, conn, base, r, oid); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// --- Detour paths (spec § 7.4, § 7.4 bis) ------------------------------------

// WarningKind: the kind of a detour path reported by AccountWarnings.
type WarningKind string

const (
	// WarningSecurityDefiner: SECURITY DEFINER function or procedure of a
	// non-superuser owner, still executable by PUBLIC.
	WarningSecurityDefiner WarningKind = "security_definer"
	// WarningPublicGrant: right given to PUBLIC on a relation (columns
	// included), CREATE on a schema, or default privilege to PUBLIC.
	WarningPublicGrant WarningKind = "public_grant"
	// WarningRLS: row-level security table, which the pg_dump of a Read
	// account cannot back up (NOBYPASSRLS).
	WarningRLS WarningKind = "rls"
)

// warningKindRank: the order of the kinds in AccountWarnings.
var warningKindRank = map[WarningKind]int{WarningSecurityDefiner: 0, WarningPublicGrant: 1, WarningRLS: 2}

// AccountWarning: a path by which an account, whatever its ready-made
// role, has more than its rights, or a backup that will fail.
//
// Object names the object, identifiers quoted as needed (quote_ident):
// schema.name for a relation, schema.name(args) for a function
// (regprocedure), the schema name for CREATE, "database <name>" for the database,
// "large objects" for all the large objects together (largeObjectsWarning),
// "and N more" for the summary of a kind that is too long (capWarnings), and
// "future tables of
// <role> [in <schema>]" (sequences, schemas, future large objects) for
// a default privilege. Privileges: the rights of PUBLIC, SQL keywords
// ("UPDATE (col)" for a column right). Restrictable: RestrictPublic
// knows how to remove it.
type AccountWarning struct {
	Kind         WarningKind
	Object       string
	Privileges   []string
	Text         string
	Restrictable bool
}

// warning: an AccountWarning and the statements that remove from PUBLIC
// exactly its Privileges.
type warning struct {
	AccountWarning
	revoke []string
}

// sortWarnings: by kind (warningKindRank), then by object.
func sortWarnings(ws []warning) {
	sort.SliceStable(ws, func(i, j int) bool {
		if ws[i].Kind != ws[j].Kind {
			return warningKindRank[ws[i].Kind] < warningKindRank[ws[j].Kind]
		}
		return ws[i].Object < ws[j].Object
	})
}

func securityDefinerText(fn string) string {
	return "Function " + fn + " can write with the owner's rights, whichever account calls it"
}

func rlsText(table string) string {
	return "pg_dump will fail: table " + table + " has row-level security enabled"
}

// privRank: the order of the rights in Privileges and in the text.
var privRank = map[string]int{"SELECT": 0, "INSERT": 1, "UPDATE": 2, "DELETE": 3, "TRUNCATE": 4,
	"REFERENCES": 5, "TRIGGER": 6, "MAINTAIN": 7, "USAGE": 8, "CREATE": 9, "TEMPORARY": 10, "CONNECT": 11}

func sortPrivs(p []string) {
	sort.SliceStable(p, func(i, j int) bool { return privRank[p[i]] < privRank[p[j]] })
}

// Rights in words: tables (and schemas, for CREATE), sequences, large objects.
var (
	privWords = map[string]string{
		"SELECT": "read rows", "INSERT": "add rows", "UPDATE": "change rows",
		"DELETE": "delete rows", "TRUNCATE": "empty the table",
		"REFERENCES": "reference it through a foreign key", "TRIGGER": "create triggers",
		"MAINTAIN": "run VACUUM, ANALYZE or REINDEX", "CREATE": "create objects",
	}
	seqPrivWords = map[string]string{"SELECT": "read the value", "USAGE": "draw values", "UPDATE": "change the value"}
	loPrivWords  = map[string]string{"SELECT": "read the content", "UPDATE": "change the content"}
	dbPrivWords  = map[string]string{"CREATE": "create schemas", "TEMPORARY": "create temporary tables", "CONNECT": "connect"}
)

// publicKindWords: the rights in words, by REVOKE keyword.
var publicKindWords = map[string]map[string]string{
	"TABLE": privWords, "SEQUENCE": seqPrivWords, "SCHEMA": privWords, "DATABASE": dbPrivWords,
}

// joinAnd: "a", "a and b", "a, b, and c".
func joinAnd(parts []string) string { return joinWith(parts, " and ") }

// joinOr: "a", "a or b", "a, b, or c".
func joinOr(parts []string) string { return joinWith(parts, " or ") }

func joinWith(parts []string, last string) string {
	switch len(parts) {
	case 0, 1:
		return strings.Join(parts, "")
	case 2:
		return parts[0] + last + parts[1]
	}
	return strings.Join(parts[:len(parts)-1], ", ") + "," + last + parts[len(parts)-1]
}

// publicGrantText: "On <target>, any account can <rights in words>", and
// the matching Privileges, sorted: rights on the object, then column
// rights (cols: right -> quoted columns).
func publicGrantText(target string, words map[string]string, privs []string, cols map[string][]string) (string, []string) {
	privs = slices.Clone(privs)
	sortPrivs(privs)
	word := func(p string) string {
		if w, ok := words[p]; ok {
			return w
		}
		return strings.ToLower(p)
	}
	var phrases, out []string
	for _, p := range privs {
		phrases = append(phrases, word(p))
		out = append(out, p)
	}
	colPrivs := make([]string, 0, len(cols))
	for p := range cols {
		colPrivs = append(colPrivs, p)
	}
	sort.Strings(colPrivs)
	sortPrivs(colPrivs)
	for _, p := range colPrivs {
		cs := slices.Compact(slices.Sorted(slices.Values(cols[p])))
		label := "column "
		if len(cs) > 1 {
			label = "columns "
		}
		phrases = append(phrases, word(p)+" ("+label+strings.Join(cs, ", ")+")")
		for _, c := range cs {
			out = append(out, p+" ("+c+")")
		}
	}
	return "On " + target + ", any account can " + joinAnd(phrases), out
}

// revokeAs: stmt, run as the one who gave the right. As superuser,
// REVOKE acts as the owner of the object and removes only what the
// owner granted; a right given by a third party is removed under that third party
// (like revokeAccount).
func revokeAs(grantor string, byOwner bool, stmt string) []string {
	if byOwner {
		return []string{stmt}
	}
	return []string{"SET LOCAL ROLE " + pgx.Identifier{grantor}.Sanitize(), stmt, "RESET ROLE"}
}

func execAllTx(ctx context.Context, tx pgx.Tx, stmts []string) error {
	for _, q := range stmts {
		if _, err := tx.Exec(ctx, q); err != nil {
			return fmt.Errorf("%s: %w", q, err)
		}
	}
	return nil
}

// readSecurityDefiners: the SECURITY DEFINER functions and procedures of the
// database whose owner is not a superuser and that PUBLIC can execute
// (proacl NULL: default rights, EXECUTE to PUBLIC). Single selection,
// shared by restrictSecurityDefiners (account creation and change)
// and AccountWarnings.
func readSecurityDefiners(ctx context.Context, tx pgx.Tx) ([]warning, error) {
	rows, err := tx.Query(ctx, `
SELECT p.oid::pg_catalog.regprocedure::text, g.rolname::text, a.grantor = p.proowner
FROM pg_catalog.pg_proc p JOIN pg_catalog.pg_roles o ON o.oid = p.proowner
CROSS JOIN LATERAL pg_catalog.aclexplode(COALESCE(p.proacl, pg_catalog.acldefault('f', p.proowner))) a
JOIN pg_catalog.pg_roles g ON g.oid = a.grantor
WHERE p.prosecdef AND NOT o.rolsuper AND a.grantee = 0 AND a.privilege_type = 'EXECUTE'
ORDER BY 1, 2`)
	if err != nil {
		return nil, err
	}
	type def struct {
		fn, grantor string
		byOwner     bool
	}
	defs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (def, error) {
		var d def
		err := r.Scan(&d.fn, &d.grantor, &d.byOwner)
		return d, err
	})
	if err != nil {
		return nil, err
	}
	var out []warning
	for _, d := range defs {
		// regprocedure quotes the schema: search_path pinned to pg_catalog (connectDB).
		stmt := revokeAs(d.grantor, d.byOwner, "REVOKE EXECUTE ON ROUTINE "+d.fn+" FROM PUBLIC")
		if n := len(out); n > 0 && out[n-1].Object == d.fn {
			out[n-1].revoke = append(out[n-1].revoke, stmt...)
			continue
		}
		out = append(out, warning{AccountWarning: AccountWarning{
			Kind: WarningSecurityDefiner, Object: d.fn, Privileges: []string{"EXECUTE"},
			Text: securityDefinerText(d.fn), Restrictable: true,
		}, revoke: stmt})
	}
	return out, nil
}

// publicGrantRow: a right of PUBLIC read from the catalog.
type publicGrantRow struct {
	object, grantor string
	shown, sqlName  string // target of the text, name in REVOKE
	byOwner         bool
	priv, col       string
}

// publicObject: the rights of PUBLIC on an object, gathered for a
// warning.
type publicObject struct {
	object          string // AccountWarning.Object
	target, sqlKind string // target of the text, REVOKE keyword (TABLE, SEQUENCE, SCHEMA, DATABASE)
	sqlName         string // name of the object in REVOKE, already quoted
	words           map[string]string
	privs           []string
	cols            map[string][]string
	// byGrantor: by grantor, then by column ("": the object), the rights.
	byGrantor map[string]map[string][]string
	owner     map[string]bool
}

func (o *publicObject) add(g publicGrantRow) {
	if g.col == "" {
		if !slices.Contains(o.privs, g.priv) {
			o.privs = append(o.privs, g.priv)
		}
	} else if !slices.Contains(o.cols[g.priv], g.col) {
		o.cols[g.priv] = append(o.cols[g.priv], g.col)
	}
	if o.byGrantor[g.grantor] == nil {
		o.byGrantor[g.grantor] = map[string][]string{}
	}
	o.byGrantor[g.grantor][g.col] = append(o.byGrantor[g.grantor][g.col], g.priv)
	o.owner[g.grantor] = g.byOwner
}

func (o *publicObject) warning() warning {
	text, privs := publicGrantText(o.target, o.words, o.privs, o.cols)
	var revoke []string
	for _, grantor := range slices.Sorted(maps.Keys(o.byGrantor)) {
		byCol := o.byGrantor[grantor]
		for _, col := range slices.Sorted(maps.Keys(byCol)) {
			ps := slices.Clone(byCol[col])
			sortPrivs(ps)
			if col != "" {
				for i := range ps {
					ps[i] += " (" + col + ")"
				}
			}
			revoke = append(revoke, revokeAs(grantor, o.owner[grantor],
				"REVOKE "+strings.Join(ps, ", ")+" ON "+o.sqlKind+" "+o.sqlName+" FROM PUBLIC")...)
		}
	}
	return warning{AccountWarning: AccountWarning{
		Kind: WarningPublicGrant, Object: o.object, Privileges: privs, Text: text, Restrictable: true,
	}, revoke: revoke}
}

// readPublicGrants: the rights of PUBLIC on relations (columns
// included) and CREATE on schemas, in the user's schemas;
// on the current database (CONNECT, CREATE, TEMPORARY); on the existing large
// objects, gathered into a single warning (readPublicLargeObjects). Never an extension member, configuration table included
// (relNotAnyExtMember, nspNotExtMember): its rights are those of the
// extension (SELECT of spatial_ref_sys for PostGIS), removing them would
// break it. USAGE on a schema is not reported: alone, it gives nothing
// (public has it by default).
func readPublicGrants(ctx context.Context, tx pgx.Tx) ([]warning, error) {
	const rels = `c.relkind IN ('r', 'p', 'v', 'm', 'f', 'S') AND ` + userSchema + ` AND ` + relNotAnyExtMember
	const relName = `pg_catalog.format('%I.%I', n.nspname, c.relname)`
	rows, err := tx.Query(ctx, `
SELECT `+relName+`, `+relName+`, `+relName+`, CASE WHEN c.relkind = 'S' THEN 'SEQUENCE' ELSE 'TABLE' END,
       g.rolname::text, a.grantor = c.relowner, a.privilege_type, ''::text
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
CROSS JOIN LATERAL pg_catalog.aclexplode(c.relacl) a
JOIN pg_catalog.pg_roles g ON g.oid = a.grantor
WHERE a.grantee = 0 AND `+rels+`
UNION ALL
SELECT `+relName+`, `+relName+`, `+relName+`, 'TABLE',
       g.rolname::text, a.grantor = c.relowner, a.privilege_type, pg_catalog.quote_ident(at.attname)
FROM pg_catalog.pg_attribute at
JOIN pg_catalog.pg_class c ON c.oid = at.attrelid JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
CROSS JOIN LATERAL pg_catalog.aclexplode(at.attacl) a
JOIN pg_catalog.pg_roles g ON g.oid = a.grantor
WHERE a.grantee = 0 AND at.attnum > 0 AND NOT at.attisdropped AND `+rels+`
UNION ALL
SELECT pg_catalog.quote_ident(n.nspname), pg_catalog.quote_ident(n.nspname), pg_catalog.quote_ident(n.nspname), 'SCHEMA',
       g.rolname::text, a.grantor = n.nspowner, a.privilege_type, ''
FROM pg_catalog.pg_namespace n
CROSS JOIN LATERAL pg_catalog.aclexplode(n.nspacl) a
JOIN pg_catalog.pg_roles g ON g.oid = a.grantor
WHERE a.grantee = 0 AND a.privilege_type = 'CREATE' AND `+userSchema+` AND `+nspNotExtMember+`
UNION ALL
-- datacl NULL: default rights, CONNECT and TEMPORARY to PUBLIC.
SELECT 'database ' || pg_catalog.quote_ident(d.datname), 'the database ' || pg_catalog.quote_ident(d.datname),
       pg_catalog.quote_ident(d.datname), 'DATABASE', g.rolname::text, a.grantor = d.datdba, a.privilege_type, ''
FROM pg_catalog.pg_database d
CROSS JOIN LATERAL pg_catalog.aclexplode(COALESCE(d.datacl, pg_catalog.acldefault('d', d.datdba))) a
JOIN pg_catalog.pg_roles g ON g.oid = a.grantor
WHERE a.grantee = 0 AND d.datname = pg_catalog.current_database()`)
	if err != nil {
		return nil, err
	}
	type row struct {
		publicGrantRow
		kind string
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		err := r.Scan(&x.object, &x.shown, &x.sqlName, &x.kind, &x.grantor, &x.byOwner, &x.priv, &x.col)
		return x, err
	})
	if err != nil {
		return nil, err
	}
	objs := map[string]*publicObject{}
	for _, x := range all {
		key := x.kind + " " + x.object
		o := objs[key]
		if o == nil {
			o = &publicObject{object: x.object, target: x.shown, sqlKind: x.kind, sqlName: x.sqlName,
				words: publicKindWords[x.kind], cols: map[string][]string{},
				byGrantor: map[string]map[string][]string{}, owner: map[string]bool{}}
			objs[key] = o
		}
		o.add(x.publicGrantRow)
	}
	out := make([]warning, 0, len(objs)+1)
	for _, k := range slices.Sorted(maps.Keys(objs)) {
		out = append(out, objs[k].warning())
	}
	lo, err := readPublicLargeObjects(ctx, tx)
	if err != nil {
		return nil, err
	}
	if lo != nil {
		out = append(out, *lo)
	}
	return out, nil
}

// largeObjectsWarning: Object of the single warning for the large objects
// given to PUBLIC.
const largeObjectsWarning = "large objects"

// readPublicLargeObjects: a single warning for all the large objects
// on which PUBLIC has a right (nil if there are none), counted by the
// server: a project can create them without limit, the list never goes
// through the console. Privileges: the rights of PUBLIC, on one or the other.
// "Restrict" removes them all (restrictLargeObjectsSQL).
func readPublicLargeObjects(ctx context.Context, tx pgx.Tx) (*warning, error) {
	var n int
	var privs []string
	err := tx.QueryRow(ctx, `
SELECT pg_catalog.count(DISTINCT m.oid)::int,
       COALESCE(pg_catalog.array_agg(DISTINCT a.privilege_type::text), '{}'::text[])
FROM pg_catalog.pg_largeobject_metadata m
CROSS JOIN LATERAL pg_catalog.aclexplode(m.lomacl) a
WHERE a.grantee = 0`).Scan(&n, &privs)
	if err != nil || n == 0 {
		return nil, err
	}
	sortPrivs(privs)
	words := make([]string, len(privs))
	for i, p := range privs {
		if words[i] = loPrivWords[p]; words[i] == "" {
			words[i] = strings.ToLower(p)
		}
	}
	what := fmt.Sprintf("%d large objects accessible", n)
	if n == 1 {
		what = "1 large object accessible"
	}
	text := what + " to everyone: any account can " + joinOr(words)
	return &warning{AccountWarning: AccountWarning{
		Kind: WarningPublicGrant, Object: largeObjectsWarning, Privileges: privs, Text: text, Restrictable: true,
	}, revoke: []string{restrictLargeObjectsSQL}}, nil
}

// restrictLargeObjectsSQL removes from PUBLIC all its rights on the large
// objects, each under the one who gave it (like revokeAs), in a single block
// run by the server: exactly the rights that readPublicLargeObjects
// counts, in the same transaction, and nothing else.
const restrictLargeObjectsSQL = `DO $basalith$
DECLARE r record;
BEGIN
  FOR r IN
    SELECT m.oid::text AS lo, g.rolname::text AS grantor, a.grantor = m.lomowner AS by_owner,
           pg_catalog.string_agg(DISTINCT a.privilege_type, ', ') AS privs
    FROM pg_catalog.pg_largeobject_metadata m
    CROSS JOIN LATERAL pg_catalog.aclexplode(m.lomacl) a
    JOIN pg_catalog.pg_roles g ON g.oid = a.grantor
    WHERE a.grantee = 0
    GROUP BY m.oid, g.rolname, a.grantor = m.lomowner
    ORDER BY m.oid, 2
  LOOP
    IF NOT r.by_owner THEN
      EXECUTE 'SET LOCAL ROLE ' || pg_catalog.quote_ident(r.grantor);
    END IF;
    EXECUTE 'REVOKE ' || r.privs || ' ON LARGE OBJECT ' || r.lo || ' FROM PUBLIC';
    IF NOT r.by_owner THEN
      EXECUTE 'RESET ROLE';
    END IF;
  END LOOP;
END
$basalith$`

// defaultKinds: for a default privilege to PUBLIC, by defaclobjtype:
// object name of the warning, target of the text, rights in words. Functions
// and types are not there: Postgres gives EXECUTE and USAGE to PUBLIC by default,
// and a SECURITY DEFINER function is reported by itself.
var defaultKinds = map[string]struct {
	object, target string
	words          map[string]string
}{
	"r": {"future tables", "the tables", privWords},
	"S": {"future sequences", "the sequences", seqPrivWords},
	"n": {"future schemas", "the schemas", privWords},
	"L": {"future large objects", "the large objects", loPrivWords},
}

// readPublicDefaults: the default privileges given to PUBLIC (pg_default_acl,
// grantee 0), of any role, global or per schema; for schemas, CREATE
// only (see readPublicGrants).
func readPublicDefaults(ctx context.Context, tx pgx.Tx) ([]warning, error) {
	rows, err := tx.Query(ctx, `
SELECT g.rolname::text, d.defaclobjtype::text, COALESCE(n.nspname::text, ''),
       pg_catalog.quote_ident(g.rolname), COALESCE(pg_catalog.quote_ident(n.nspname), ''),
       pg_catalog.array_agg(a.privilege_type::text ORDER BY a.privilege_type)
FROM pg_catalog.pg_default_acl d JOIN pg_catalog.pg_roles g ON g.oid = d.defaclrole
LEFT JOIN pg_catalog.pg_namespace n ON n.oid = d.defaclnamespace
CROSS JOIN LATERAL pg_catalog.aclexplode(d.defaclacl) a
WHERE a.grantee = 0
  AND (d.defaclobjtype IN ('r', 'S', 'L') OR (d.defaclobjtype = 'n' AND a.privilege_type = 'CREATE'))
GROUP BY d.oid, g.rolname, d.defaclobjtype, n.nspname`)
	if err != nil {
		return nil, err
	}
	var out []warning
	for rows.Next() {
		var role, typ, schema, roleShown, schemaShown string
		var privs []string
		if err := rows.Scan(&role, &typ, &schema, &roleShown, &schemaShown, &privs); err != nil {
			rows.Close()
			return nil, err
		}
		k := defaultKinds[typ]
		object := k.object + " of " + roleShown
		target := k.target + " that " + roleShown + " will create"
		q := "ALTER DEFAULT PRIVILEGES FOR ROLE " + pgx.Identifier{role}.Sanitize()
		if schema != "" {
			object += " in " + schemaShown
			target += " in " + schemaShown
			q += " IN SCHEMA " + pgx.Identifier{schema}.Sanitize()
		}
		text, sorted := publicGrantText(target, k.words, privs, nil)
		out = append(out, warning{AccountWarning: AccountWarning{
			Kind: WarningPublicGrant, Object: object, Privileges: sorted, Text: text, Restrictable: true,
		}, revoke: []string{q + " REVOKE " + strings.Join(sorted, ", ") + " ON " + defaclKeyword[typ] + " FROM PUBLIC"}})
	}
	return out, rows.Err()
}

// readRLSTables: the row-level security tables of the user's
// schemas, excluding extension members.
func readRLSTables(ctx context.Context, tx pgx.Tx) ([]warning, error) {
	rows, err := tx.Query(ctx, `
SELECT pg_catalog.format('%I.%I', n.nspname, c.relname)
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r', 'p') AND c.relrowsecurity AND `+userSchema+` AND `+relNotExtMember)
	if err != nil {
		return nil, err
	}
	tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	out := make([]warning, len(tables))
	for i, t := range tables {
		out[i] = warning{AccountWarning: AccountWarning{Kind: WarningRLS, Object: t, Text: rlsText(t)}}
	}
	return out, nil
}

// readWarnings reads, in tx (current database), the detour paths, sorted
// (sortWarnings); the RLS tables only with withRLS.
func readWarnings(ctx context.Context, tx pgx.Tx, withRLS bool) ([]warning, error) {
	readers := []func(context.Context, pgx.Tx) ([]warning, error){readSecurityDefiners, readPublicGrants, readPublicDefaults}
	if withRLS {
		readers = append(readers, readRLSTables)
	}
	var out []warning
	for _, read := range readers {
		ws, err := read(ctx, tx)
		if err != nil {
			return nil, err
		}
		out = append(out, ws...)
	}
	sortWarnings(out)
	return out, nil
}

// AccountWarnings lists the paths by which any account of base has more
// than its rights (spec § 7.4, § 7.4 bis): SECURITY DEFINER functions
// executable by PUBLIC, rights and default privileges given to PUBLIC;
// and, if a Read account exists (not being deleted), the row-level
// security tables, which its pg_dump will not be able to read (Restrictable
// false). Sorted by kind then by object, at most maxWarningsPerKind per
// kind (capWarnings). Nothing is fixed: only
// RestrictPublic removes a right. Read-only, without a lock, in a single
// transaction (like ListAccounts).
func (e *Engine) AccountWarnings(ctx context.Context, base string) ([]AccountWarning, error) {
	if err := e.checkBase(ctx, base); err != nil {
		return nil, err
	}
	wrap := func(err error) error { return fmt.Errorf("list the detour paths of %s: %w", base, err) }
	c, err := e.connectDB(ctx, base)
	if err != nil {
		return nil, wrap(err)
	}
	defer c.Close(context.WithoutCancel(ctx))
	tx, err := c.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, wrap(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	accts, err := listAccountsTx(ctx, tx, base)
	if err != nil {
		return nil, wrap(err)
	}
	// Read marker, even when changed outside the console: it is the backup account.
	reader := slices.ContainsFunc(accts, func(a Account) bool { return a.Marked == PresetRead && !a.Deleting })
	ws, err := readWarnings(ctx, tx, reader)
	if err != nil {
		return nil, wrap(err)
	}
	return capWarnings(ws), nil
}

// maxWarningsPerKind: at most this many warnings of the same kind in
// AccountWarnings; a project can make them appear without limit (a table
// per right given to PUBLIC), and the page shows them all.
const maxWarningsPerKind = 200

// capWarnings: ws (sorted by kind, sortWarnings), at most
// maxWarningsPerKind per kind. Beyond that, a last warning of the
// kind, "and N more", counts those that are not listed. It is not
// restrictable: removing in one click rights that nobody has seen would be
// too broad. RestrictPublic, however, reads the whole list: restricting those
// that are listed makes the next ones appear.
func capWarnings(ws []warning) []AccountWarning {
	out := make([]AccountWarning, 0, min(len(ws), 3*(maxWarningsPerKind+1)))
	for i := 0; i < len(ws); {
		j := i
		for j < len(ws) && ws[j].Kind == ws[i].Kind {
			j++
		}
		for _, w := range ws[i:min(j, i+maxWarningsPerKind)] {
			out = append(out, w.AccountWarning)
		}
		if n := j - i - maxWarningsPerKind; n > 0 {
			out = append(out, othersWarning(ws[i].Kind, n))
		}
		i = j
	}
	return out
}

// othersWarning: the summary of capWarnings for n warnings of kind.
func othersWarning(kind WarningKind, n int) AccountWarning {
	object := fmt.Sprintf("and %d more", n)
	var text string
	switch {
	case kind == WarningSecurityDefiner && n == 1:
		text = "and 1 more SECURITY DEFINER function that everyone can execute, not listed: restrict these to see the next one"
	case kind == WarningSecurityDefiner:
		text = object + " SECURITY DEFINER functions that everyone can execute, not listed: restrict these to see the next ones"
	case kind == WarningRLS && n == 1:
		text = "and 1 more table with row-level security, not listed"
	case kind == WarningRLS:
		text = object + " tables with row-level security, not listed"
	case n == 1:
		text = "and 1 more right granted to everyone, not listed: restrict these to see the next one"
	default:
		text = object + " rights granted to everyone, not listed: restrict these to see the next ones"
	}
	if n == 1 {
		object = "and 1 more"
	}
	return AccountWarning{Kind: kind, Object: object, Text: text}
}

// stepRestrictPublic: step of RestrictPublic, before the first REVOKE.
const stepRestrictPublic = "revoke the rights of PUBLIC"

// RestrictPublic removes from PUBLIC exactly the rights that AccountWarnings
// reports for (kind, object) in base, and nothing else: for a SECURITY DEFINER
// function, EXECUTE (the owner keeps its own); for a public right,
// each reported right, removed under the one who gave it; for a
// default privilege, ALTER DEFAULT PRIVILEGES ... REVOKE ... FROM PUBLIC.
// This is the only path by which Basalith removes a right from PUBLIC outside the
// SECURITY DEFINER functions that an account creation restricts.
//
// The warnings are read again in the transaction itself: an object that is
// not there (or no longer) gives ErrWarningNotFound; an unknown kind, or
// WarningRLS (nothing to remove), ErrInvalidAccountSpec. After the REVOKEs,
// the object must no longer be reported, otherwise nothing is committed
// (ErrAccountBusy: a right was given in the meantime). Global lock and
// opTimeout like the other writes, lock_timeout tenantLockTimeout: a
// lock held by the application gives ErrAccountBusy, with no change.
func (e *Engine) RestrictPublic(ctx context.Context, base string, kind WarningKind, object string) error {
	wrap := func(err error) error { return fmt.Errorf("restrict %q: %w", object, scrubAccountErr(err)) }
	if err := checkName(base); err != nil {
		return wrap(err)
	}
	switch kind {
	case WarningSecurityDefiner, WarningPublicGrant:
	case WarningRLS:
		return wrap(fmt.Errorf("%w: row-level security cannot be restricted (no PUBLIC right to remove)", ErrInvalidAccountSpec))
	default:
		return wrap(fmt.Errorf("%w: unknown detour path kind %q", ErrInvalidAccountSpec, kind))
	}
	conn, unlock, err := e.lock(ctx)
	if err != nil {
		return wrap(err)
	}
	defer unlock()
	opCtx, cancelOp := context.WithTimeout(context.WithoutCancel(ctx), opTimeout)
	defer cancelOp()

	if err := checkProject(opCtx, conn, base); err != nil {
		return wrap(err)
	}
	c, err := e.connectDB(opCtx, base)
	if err != nil {
		return wrap(err)
	}
	defer closeQuietly(opCtx, c)
	find := func(ws []warning) (warning, bool) {
		i := slices.IndexFunc(ws, func(w warning) bool { return w.Kind == kind && w.Object == object })
		if i < 0 {
			return warning{}, false
		}
		return ws[i], true
	}
	err = e.inTx(opCtx, c, func(tx pgx.Tx) error {
		ws, err := readWarnings(opCtx, tx, false)
		if err != nil {
			return err
		}
		w, ok := find(ws)
		if !ok {
			return fmt.Errorf("%w: %s %q", ErrWarningNotFound, kind, object)
		}
		if err := e.step(ctx, stepRestrictPublic); err != nil {
			return err
		}
		if err := execAllTx(opCtx, tx, w.revoke); err != nil {
			return fmt.Errorf("%s: %w", stepRestrictPublic, err)
		}
		if ws, err = readWarnings(opCtx, tx, false); err != nil {
			return err
		}
		if _, still := find(ws); still {
			return fmt.Errorf("%w: rights of PUBLIC remain on %s after their removal (given during the operation?)", ErrAccountBusy, object)
		}
		return nil
	})
	if err != nil {
		return wrap(err)
	}
	return nil
}
