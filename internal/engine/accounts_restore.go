package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
)

// ReappliedAccount: an account whose rights are put back on the restored
// database, with the role and the tables actually given.
type ReappliedAccount struct {
	Name   string
	Preset Preset
	Tables []TableGrant // Custom only
}

// Describe: "name (Read)", or "name (Custom: public.t1
// read/insert)".
func (r ReappliedAccount) Describe() string {
	return describeSpec(r.Name, AccountSpec{Name: r.Name, Preset: r.Preset, Tables: r.Tables})
}

// AccountsReapplied is the account summary after the Replace swap.
// The names are the short names, sorted.
type AccountsReapplied struct {
	// Reapplied: accounts whose rights are put back on the restored database.
	Reapplied []ReappliedAccount
	// Missing: tables chosen by a Custom account that do not exist
	// (same schema and same name) in the restored database; their rights are
	// lost. Sorted, without duplicates.
	Missing []TableRef
	// Emptied: Custom accounts of which no table exists anymore; they
	// keep only CONNECT on the database.
	Emptied []string
	// Skipped: accounts left as they are, so with no right at all on the
	// restored database, CONNECT included: Unsafe (SkipModified), or whose
	// login had been removed by hand (SkipLoginRemoved).
	Skipped []SkippedAccount
}

// SkipReason: why an account is not reapplied (displayed text).
type SkipReason string

const (
	// SkipModified: Unsafe account (attribute, membership or owned object
	// that the console never grants).
	SkipModified SkipReason = "changed outside the console"
	// SkipLoginRemoved: CONNECT on the database removed, NOLOGIN, CONNECTION
	// LIMIT 0, or password expiry date (past or future): reapplying
	// would give the login back (GRANT CONNECT, LOGIN,
	// CONNECTION LIMIT 1 at least, VALID UNTIL 'infinity').
	SkipLoginRemoved SkipReason = "login removed by hand"
)

// SkippedAccount: an account left as it is, and why.
type SkippedAccount struct {
	Name   string
	Reason SkipReason
}

// stepCaptureAccounts: reading the accounts before the swap (test hook).
const stepCaptureAccounts = "read the accounts"

// captureAccounts reads the accounts of database base (ListAccounts) in the database still
// in place: for a Custom account, the chosen tables can only
// be read there. The table lists are already reduced to the effective
// rights (heldTables), and Account.LoginRemoved is decided before any
// capping: CONNECTION LIMIT 0 closes the login like NOLOGIN, and
// raising it to 1 would reopen it. Replace calls it under the lock, before the
// restore: no account change by Basalith can
// slip in.
func (e *Engine) captureAccounts(ctx context.Context, base string) ([]Account, error) {
	if err := e.swapHook0(stepCaptureAccounts); err != nil {
		return nil, err
	}
	c, err := e.connectDB(ctx, base)
	if err != nil {
		return nil, err
	}
	defer closeQuietly(ctx, c)
	tx, err := c.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	return listAccountsTx(ctx, tx, base)
}

// heldTables restricts the tables of a Custom (or Modified) account to
// what Custom would give back without adding anything (called by
// listAccountsTx: the console and the restore see only that): reapplying
// gives USAGE on the schema of each table, and USAGE, SELECT on the
// sequences attached to a table with "insert". A table whose account
// did not have USAGE on the schema is removed; "insert" is removed from a
// table for which it lacked USAGE or SELECT (checked separately: the form
// 'USAGE, SELECT' of has_sequence_privilege is an OR) on an attached
// sequence; a table with no
// right left is removed. Effective rights (has_*_privilege, PUBLIC included):
// fewer rights than before is allowed, never more.
func heldTables(ctx context.Context, tx pgx.Tx, role string, tables []TableGrant) ([]TableGrant, error) {
	schemas, names := make([]string, len(tables)), make([]string, len(tables))
	for i, t := range tables {
		schemas[i], names[i] = t.Schema, t.Table
	}
	rows, err := tx.Query(ctx, `
SELECT n.nspname::text, c.relname::text,
       pg_catalog.has_schema_privilege($1::text, n.oid, 'USAGE'),
       COALESCE((SELECT pg_catalog.bool_and(pg_catalog.has_sequence_privilege($1::text, s.oid, 'USAGE')
                                            AND pg_catalog.has_sequence_privilege($1::text, s.oid, 'SELECT'))
                 FROM pg_catalog.pg_depend d JOIN pg_catalog.pg_class s ON s.oid = d.objid AND s.relkind = 'S'
                 WHERE d.classid = 'pg_catalog.pg_class'::pg_catalog.regclass
                   AND d.refclassid = 'pg_catalog.pg_class'::pg_catalog.regclass
                   AND d.refobjid = c.oid AND d.deptype IN ('a', 'i')), true)
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
JOIN ROWS FROM (pg_catalog.unnest($2::text[]), pg_catalog.unnest($3::text[])) AS w(nsp, rel)
  ON w.nsp = n.nspname AND w.rel = c.relname`, role, schemas, names)
	if err != nil {
		return nil, err
	}
	type held struct{ usage, seqs bool }
	got := map[TableRef]held{}
	type row struct {
		ref TableRef
		h   held
	}
	rs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		err := r.Scan(&x.ref.Schema, &x.ref.Table, &x.h.usage, &x.h.seqs)
		return x, err
	})
	if err != nil {
		return nil, err
	}
	for _, r := range rs {
		got[r.ref] = r.h
	}
	var out []TableGrant
	for _, t := range tables {
		h, ok := got[t.TableRef]
		if !ok || !h.usage {
			continue
		}
		if t.Insert && !h.seqs {
			t.Insert = false
		}
		if t.Select || t.Insert || t.Update || t.Delete {
			out = append(out, t)
		}
	}
	return out, nil
}

// stepRevokeOldConnect: removing CONNECT on the old copy, for
// each role (test hook).
const stepRevokeOldConnect = "remove CONNECT on the old copy"

// lockOldCopy closes the kept old copy (<name>_rold): the accounts and the
// project's role still have CONNECT and their rights on the old
// data there. ALLOW_CONNECTIONS false, then, right away and with its own timeout
// (tenantLockTimeout), end of all its sessions: a REVOKE that fails or
// that waits never leaves them open. Finally CONNECT removed from the accounts
// and the explorer, each tried even if another fails, under a third
// timeout. All the errors are returned (errors.Join). Called under the
// Replace lock.
func (e *Engine) lockOldCopy(ctx context.Context, base, old string) error {
	ctx = context.WithoutCancel(ctx)
	oldIdent := pgx.Identifier{old}.Sanitize()
	actx, cancelA := context.WithTimeout(ctx, tenantLockTimeout)
	err := e.poolExecLockBounded(actx, "ALTER DATABASE "+oldIdent+" WITH ALLOW_CONNECTIONS false")
	cancelA()
	if err != nil {
		return err
	}
	var errs []error
	tctx, cancelT := context.WithTimeout(ctx, tenantLockTimeout)
	_, err = e.pool.Exec(tctx, `SELECT pg_catalog.pg_terminate_backend(pid) FROM pg_catalog.pg_stat_activity
WHERE datname = $1 AND pid <> pg_catalog.pg_backend_pid()`, old)
	cancelT()
	if err != nil {
		errs = append(errs, fmt.Errorf("end the sessions of %s: %w", old, err))
	}
	if err := e.revokeOldConnect(ctx, base, oldIdent); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// revokeOldConnect removes CONNECT on the old copy (oldIdent) from the accounts
// of the database, superusers included, and from the explorer: only the owner
// (the project's role) or a superuser can reopen it. Each role is tried;
// the failures are gathered.
func (e *Engine) revokeOldConnect(ctx context.Context, base, oldIdent string) error {
	ctx, cancel := context.WithTimeout(ctx, tenantLockTimeout)
	defer cancel()
	conn, err := e.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("remove CONNECT: %w", err)
	}
	roles, supers, err := baseAccountRoles(ctx, conn, base)
	conn.Release()
	if err != nil {
		return fmt.Errorf("remove CONNECT: %w", err)
	}
	var explorer bool
	if err := e.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = $1)`, ExplorerRole(base)).Scan(&explorer); err != nil {
		return fmt.Errorf("remove CONNECT: %w", err)
	}
	grantees := slices.Concat(roles, supers)
	if explorer {
		grantees = append(grantees, ExplorerRole(base))
	}
	var errs []error
	for _, r := range grantees {
		err := e.swapHook0(stepRevokeOldConnect)
		if err == nil {
			err = e.poolExecLockBounded(ctx, "REVOKE CONNECT ON DATABASE "+oldIdent+" FROM "+pgx.Identifier{r}.Sanitize())
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("remove CONNECT from %s: %w", r, err))
		}
	}
	return errors.Join(errs...)
}

// oldCopyLockText: what the output says about the kept old copy.
func (e *Engine) oldCopyLockText(ctx context.Context, base, old string) string {
	if err := e.lockOldCopy(ctx, base, old); err != nil {
		return fmt.Sprintf("WARNING: %s could not be locked (%v): the accounts can still connect to it; lock it with: %s",
			old, scrubAccountErr(err), psqlCmd("ALTER DATABASE "+old+" WITH ALLOW_CONNECTIONS false"))
	}
	return fmt.Sprintf("%s is locked: nobody can connect to it anymore, and its accounts and the explorer no longer have CONNECT. "+
		"To read it, the owner or a superuser can reopen it with: %s",
		old, psqlCmd("ALTER DATABASE "+old+" WITH ALLOW_CONNECTIONS true"))
}

// reapplyAccounts puts back, on database base which was just restored, the
// rights of the accounts read before the swap (before, see captureAccounts). The
// roles are server-wide and survive the swap; the restored database
// has none of their rights (pg_restore --no-privileges) nor any default
// privilege (pg_default_acl is specific to each database), nor CONNECT.
//
// For each account, like UpdateAccount (full revocation, grant,
// waiting for open transactions, re-read), with its ceiling:
//   - Read, Write not modified: in full, on the objects of the restored
//     database (default privileges included);
//   - Custom, and any Modified account (Account.Preset is then
//     PresetCustom): their actual table rights (Account.Tables) on the
//     tables that still exist under the same schema and name, without
//     default privileges. An account changed by hand never comes back
//     with more rights than it had. The other tables go to
//     Missing; with no table at all, the account keeps CONNECT only (Emptied).
//
// A database transaction left open (errBaseTxOpen) is waited for
// only once: the following accounts are not tried and are returned as
// to redo, rather than waiting tenantLockTimeout for each.
//
// An Unsafe account, or one whose login was removed by hand (CONNECT,
// LOGIN, CONNECTION LIMIT 0, expiry), is not touched (Skipped): reapplying it would
// give the login back. An account being
// deleted is ignored (DeleteAccount finishes it). Called under the lock,
// after the swap: canceling ctx no longer stops anything. An account that
// fails does not stop the following ones; the error (ErrAccountsNotReapplied)
// names them, with their ready-made role and their tables, to redo them by hand.
func (e *Engine) reapplyAccounts(ctx context.Context, base string, before []Account) (AccountsReapplied, error) {
	var rep AccountsReapplied
	ctx = context.WithoutCancel(ctx)
	var todo []AccountSpec
	for _, a := range before {
		switch {
		case a.Deleting:
		case a.Unsafe:
			rep.Skipped = append(rep.Skipped, SkippedAccount{Name: a.Name, Reason: SkipModified})
		case a.LoginRemoved:
			rep.Skipped = append(rep.Skipped, SkippedAccount{Name: a.Name, Reason: SkipLoginRemoved})
		default:
			s := AccountSpec{Name: a.Name, Preset: a.Preset, ConnLimit: reapplyConnLimit(a.ConnLimit)}
			if a.Preset == PresetCustom {
				s.Tables = a.Tables
			}
			todo = append(todo, s)
		}
	}
	if len(todo) == 0 {
		return rep, nil
	}

	notDone := func(cause error, specs []AccountSpec) error {
		var names []string
		for _, s := range specs {
			names = append(names, describeAccountSpec(base, s))
		}
		return fmt.Errorf("%w: %w; accounts to redo: %s", ErrAccountsNotReapplied, cause, strings.Join(names, "; "))
	}
	present, err := e.presentTables(ctx, base)
	if err != nil {
		return rep, notDone(scrubAccountErr(err), todo)
	}

	missing := map[TableRef]bool{}
	var failed []AccountSpec
	var errs []error
	busy := false
	for _, s := range todo {
		if busy {
			failed = append(failed, s)
			errs = append(errs, fmt.Errorf("%s: not tried: a transaction of the database is still open", AccountRole(base, s.Name)))
			continue
		}
		want := s
		if s.Preset == PresetCustom {
			want.Tables = nil
			for _, t := range s.Tables {
				if present[t.TableRef] {
					want.Tables = append(want.Tables, t)
				} else {
					missing[t.TableRef] = true
				}
			}
		}
		if err := e.reapplyAccount(ctx, base, want); err != nil {
			busy = errors.Is(err, errBaseTxOpen)
			failed = append(failed, s)
			errs = append(errs, fmt.Errorf("%s: %w", AccountRole(base, s.Name), scrubAccountErr(err)))
			continue
		}
		rep.Reapplied = append(rep.Reapplied, ReappliedAccount{Name: want.Name, Preset: want.Preset, Tables: want.Tables})
		if s.Preset == PresetCustom && len(want.Tables) == 0 {
			rep.Emptied = append(rep.Emptied, s.Name)
		}
	}
	for t := range missing {
		rep.Missing = append(rep.Missing, t)
	}
	sort.Slice(rep.Missing, func(i, j int) bool {
		if rep.Missing[i].Schema != rep.Missing[j].Schema {
			return rep.Missing[i].Schema < rep.Missing[j].Schema
		}
		return rep.Missing[i].Table < rep.Missing[j].Table
	})
	if len(errs) > 0 {
		return rep, notDone(errors.Join(errs...), failed)
	}
	return rep, nil
}

// reapplyConnLimit: the connection limit given back, within the bounds of the
// console and never above the old one. -1 (unlimited) becomes the ceiling
// maxAccountConnLimit. A limit under minAccountConnLimit does not get here
// (account left as it is: Account.LoginRemoved).
func reapplyConnLimit(n int) int {
	if n == -1 {
		return maxAccountConnLimit
	}
	return min(max(n, minAccountConnLimit), maxAccountConnLimit)
}

// reapplyAccount is UpdateAccount without the lock (already held by Replace):
// transaction, waiting for open transactions, re-read. Custom
// with no table is allowed here: the account keeps CONNECT only.
func (e *Engine) reapplyAccount(ctx context.Context, base string, s AccountSpec) error {
	opCtx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	c, err := e.connectDB(opCtx, base)
	if err != nil {
		return err
	}
	defer closeQuietly(ctx, c)
	role := AccountRole(base, s.Name)
	if err := e.updateAccountTx(ctx, opCtx, c, base, role, s, false); err != nil {
		return err
	}
	if err := waitBaseTransactions(opCtx, c); err != nil {
		return err
	}
	return e.settleAccount(ctx, opCtx, c, base, role, s)
}

// presentTables: the tables and views that Custom can choose in
// database base (those of AccountTables).
func (e *Engine) presentTables(ctx context.Context, base string) (map[TableRef]bool, error) {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	c, err := e.connectDB(ctx, base)
	if err != nil {
		return nil, fmt.Errorf("list the tables: %w", err)
	}
	defer closeQuietly(ctx, c)
	rows, err := c.Query(ctx, `
SELECT n.nspname, c.relname
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f') AND NOT c.relispartition AND `+CoverageRelations)
	if err != nil {
		return nil, fmt.Errorf("list the tables: %w", err)
	}
	refs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (TableRef, error) {
		var t TableRef
		err := r.Scan(&t.Schema, &t.Table)
		return t, err
	})
	if err != nil {
		return nil, fmt.Errorf("list the tables: %w", err)
	}
	out := make(map[TableRef]bool, len(refs))
	for _, t := range refs {
		out[t] = true
	}
	return out, nil
}

// presetLabel: the name of the ready-made role, as the console displays it.
var presetLabel = map[Preset]string{PresetRead: "Read", PresetWrite: "Write", PresetCustom: "Custom"}

// describeAccountSpec: "base.name (Read)", or for Custom
// "base.name (Custom: public.t1 read/insert, public.t2 read)", enough to
// redo it by hand on the Accounts page.
func describeAccountSpec(base string, s AccountSpec) string {
	return describeSpec(AccountRole(base, s.Name), s)
}

// describeSpec: describeAccountSpec with the name name.
func describeSpec(name string, s AccountSpec) string {
	d := name + " (" + presetLabel[s.Preset]
	if s.Preset == PresetCustom && len(s.Tables) > 0 {
		var ts []string
		for _, t := range s.Tables {
			var p []string
			for _, x := range []struct {
				on   bool
				word string
			}{{t.Select, "read"}, {t.Insert, "insert"}, {t.Update, "update"}, {t.Delete, "delete"}} {
				if x.on {
					p = append(p, x.word)
				}
			}
			ts = append(ts, t.Schema+"."+t.Table+" "+strings.Join(p, "/"))
		}
		d += ": " + strings.Join(ts, ", ")
	}
	return d + ")"
}

// sharedAccountList: the accounts of base read from the shared catalog
// (pg_roles and their markers, common to the server), without entering the database:
// "base.name (read), base.other (deletion in progress)". Used when
// the old database could not be read.
func (e *Engine) sharedAccountList(ctx context.Context, base string) string {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	rows, err := e.pool.Query(ctx, `
SELECT r.rolname::text, COALESCE(pg_catalog.shobj_description(r.oid, 'pg_authid'), '')
FROM pg_catalog.pg_roles r
WHERE pg_catalog.left(r.rolname, pg_catalog.length($1::text) + 1) = $1::text || '.'
  AND `+markLike("pg_catalog.shobj_description(r.oid, 'pg_authid')")+`
ORDER BY 1`, base)
	if err != nil {
		return "list unavailable (" + scrubAccountErr(err).Error() + ")"
	}
	type row struct{ role, comment string }
	rs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		err := r.Scan(&x.role, &x.comment)
		return x, err
	})
	if err != nil {
		return "list unavailable (" + scrubAccountErr(err).Error() + ")"
	}
	var out []string
	for _, r := range rs {
		if b, ok := parseDeletingComment(r.comment); ok && b == base {
			out = append(out, r.role+" (deletion in progress)")
		} else if b, p, ok := parseAccountComment(r.comment); ok && b == base {
			out = append(out, r.role+" ("+presetLabel[p]+")")
		}
	}
	if len(out) == 0 {
		return "none"
	}
	return strings.Join(out, ", ")
}
