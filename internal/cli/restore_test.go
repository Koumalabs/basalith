package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/backup"
	"github.com/basalith/basalith/internal/engine"
)

type fakeRestores struct {
	calls      []string
	backupTime time.Time
	openErr    error
	restoreErr error
	checkErr   error
}

func (f *fakeRestores) Check(_ context.Context, b backup.Backup) error {
	f.calls = append(f.calls, "check "+b.DB)
	return f.checkErr
}

func (f *fakeRestores) Open(base, selector string) (backup.Backup, error) {
	f.calls = append(f.calls, fmt.Sprintf("open %s [%s]", base, selector))
	if f.openErr != nil {
		return backup.Backup{}, f.openErr
	}
	return backup.Backup{DB: base, Time: f.backupTime}, nil
}

func (f *fakeRestores) Restore(_ context.Context, b backup.Backup, target, owner string) error {
	f.calls = append(f.calls, fmt.Sprintf("restore %s -> %s as %s", b.DB, target, owner))
	return f.restoreErr
}

// replaceFake calls the restore function like the engine, with a
// fictitious temporary database.
type replaceFake struct {
	*fakeService
	replaceErr error
	accounts   engine.AccountsReapplied
}

func (f *replaceFake) Replace(_ context.Context, n string, restore func(context.Context, string) error) (engine.AccountsReapplied, error) {
	f.calls = append(f.calls, "replace "+n)
	if err := restore(context.Background(), n+"_rtmp"); err != nil {
		return engine.AccountsReapplied{}, fmt.Errorf("%w: %w", engine.ErrUntouched, err) // like the engine
	}
	return f.accounts, f.replaceErr
}

type restoreRun struct {
	out, err string
	code     int
}

var testNow = time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC)

func execRestore(t *testing.T, ctx context.Context, svc ProjectService, rs *fakeRestores, root bool, in io.Reader, args ...string) restoreRun {
	t.Helper()
	var out, errb bytes.Buffer
	deps := Deps{
		Out: &out, Err: &errb, In: in,
		Projects: func(context.Context) (ProjectService, func(), error) { return svc, func() {}, nil },
		Restores: func() (RestoreService, error) { return rs, nil },
		Now:      func() time.Time { return testNow },
		IsRoot:   func() bool { return root },
	}
	cmd := NewRootCommand(deps)
	cmd.SetArgs(append([]string{"restore"}, args...))
	code := Run(ctx, cmd)
	return restoreRun{out.String(), errb.String(), code}
}

func newRestoreFakes() (*fakeService, *fakeRestores) {
	return &fakeService{creds: engine.Credentials{
		Role: "x", Password: "s3cretpw", DatabaseURL: "postgresql://x:s3cretpw@h:6432/x", DirectURL: "postgresql://x:s3cretpw@h:6432/x_migrate",
	}}, &fakeRestores{
		backupTime: time.Date(2026, 11, 5, 3, 0, 0, 0, time.UTC),
	}
}

func TestRestore_NewProject(t *testing.T) {
	svc, rs := newRestoreFakes()
	r := execRestore(t, context.Background(), svc, rs, true, strings.NewReader(""), "app")
	require.Equal(t, 0, r.code, r.err)
	assert.Equal(t, []string{"create app_restore_20261111"}, svc.calls)
	assert.Equal(t, []string{"open app []", "check app", "restore app -> app_restore_20261111 as app_restore_20261111"}, rs.calls)
	assert.Equal(t, "DATABASE_URL=postgresql://x:s3cretpw@h:6432/x\nDIRECT_URL=postgresql://x:s3cretpw@h:6432/x_migrate\n", r.out)
	assert.Contains(t, r.err, credsNotice)
	assert.Contains(t, r.err, "app_restore_20261111")
	assert.Contains(t, r.err, "No account is copied: create them again on the Accounts page.\n")
}

func TestRestore_NewProjectWithSelectorAndInto(t *testing.T) {
	svc, rs := newRestoreFakes()
	r := execRestore(t, context.Background(), svc, rs, true, strings.NewReader(""), "app", "20261105", "--into", "app_test")
	require.Equal(t, 0, r.code, r.err)
	assert.Equal(t, []string{"create app_test"}, svc.calls)
	assert.Equal(t, []string{"open app [20261105]", "check app", "restore app -> app_test as app_test"}, rs.calls)
}

func TestRestore_Refusals(t *testing.T) {
	long := strings.Repeat("a", 30)
	cases := []struct {
		name string
		args []string
		root bool
		want string
	}{
		{"no argument", nil, true, "basalith restore <database>"},
		{"three arguments", []string{"a", "b", "c"}, true, "basalith restore <database>"},
		{"into and replace", []string{"app", "--into", "x", "--replace"}, true, "--into and --replace"},
		{"invalid into", []string{"app", "--into", "Not Valid"}, true, "invalid project name"},
		{"reserved into", []string{"app", "--into", "postgres"}, true, "reserved"},
		{"name too long", []string{long}, true, "--into <name>"},
		{"not root", []string{"app"}, false, "sudo basalith restore"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc, rs := newRestoreFakes()
			r := execRestore(t, context.Background(), svc, rs, c.root, strings.NewReader(""), c.args...)
			assert.Equal(t, 1, r.code)
			assert.Contains(t, r.err, c.want)
			assert.Empty(t, svc.calls, "nothing is created")
			assert.Empty(t, rs.calls, "no backup is opened")
		})
	}
}

func TestRestore_OpenFailureShowsCauseActionAndDoctor(t *testing.T) {
	svc, rs := newRestoreFakes()
	rs.openErr = errors.New("no backup of app in /var/lib/basalith/backups")
	r := execRestore(t, context.Background(), svc, rs, true, strings.NewReader(""), "app")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "no backup of app")
	assert.Contains(t, r.err, "basalith backup list app")
	assert.Contains(t, r.err, "sudo basalith doctor")
	assert.Empty(t, svc.calls)
}

func TestRestore_ProjectExists(t *testing.T) {
	svc, rs := newRestoreFakes()
	svc.err = fmt.Errorf("create: %w", engine.ErrProjectExists)
	r := execRestore(t, context.Background(), svc, rs, true, strings.NewReader(""), "app")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "project app_restore_20261111 already exists")
	assert.Contains(t, r.err, "--into <name>")
	assert.Empty(t, r.out)
	assert.Equal(t, []string{"open app []", "check app"}, rs.calls, "nothing is restored")
}

func TestRestore_FailureRemovesNewProjectAndPrintsNoPassword(t *testing.T) {
	svc, rs := newRestoreFakes()
	rs.restoreErr = errors.New("pg_restore to app_restore_20261111: the command failed")
	r := execRestore(t, context.Background(), svc, rs, true, strings.NewReader(""), "app")
	assert.Equal(t, 1, r.code)
	assert.Equal(t, []string{"create app_restore_20261111", "delete app_restore_20261111"}, svc.calls)
	assert.Empty(t, r.out, "no URL")
	assert.NotContains(t, r.err, "s3cretpw")
	assert.Contains(t, r.err, "the command failed")
	assert.Contains(t, r.err, "run the same command again")
	assert.Contains(t, r.err, "sudo basalith doctor")
}

func TestRestore_FailureWhenCleanupAlsoFails(t *testing.T) {
	svc, rs := newRestoreFakes()
	rs.restoreErr = errors.New("pg_restore failed")
	cleanup := &deleteFails{fakeService: svc}
	r := execRestore(t, context.Background(), cleanup, rs, true, strings.NewReader(""), "app")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "basalith project delete app_restore_20261111")
	assert.NotContains(t, r.err, "s3cretpw")
}

type deleteFails struct{ *fakeService }

func (d *deleteFails) Delete(context.Context, string) error {
	return errors.New("postgres unreachable")
}

func TestRestore_Replace(t *testing.T) {
	svc, rs := newRestoreFakes()
	rf := &replaceFake{fakeService: svc}
	r := execRestore(t, context.Background(), rf, rs, true, strings.NewReader("app\n"), "app", "--replace")
	require.Equal(t, 0, r.code, r.err)
	assert.Equal(t, []string{"replace app"}, svc.calls)
	assert.Equal(t, []string{"open app []", "check app", "restore app -> app_rtmp as app"}, rs.calls)
	// The URLs carry PASSWORD; the real password does not appear.
	assert.Equal(t, "DATABASE_URL=url-app-PASSWORD\nDIRECT_URL=direct-app-PASSWORD\n", r.out)
	assert.NotContains(t, r.out+r.err, "s3cretpw")
	assert.Contains(t, r.err, "The password did not change")
	// The date is the local time of the backup.
	want := "Type app to replace the app database with the backup of " +
		rs.backupTime.In(time.Local).Format("2006-01-02 15:04") + ": "
	assert.Contains(t, r.err, want)
}

func TestRestore_ReplaceReportsAccounts(t *testing.T) {
	svc, rs := newRestoreFakes()
	rf := &replaceFake{fakeService: svc, accounts: engine.AccountsReapplied{
		Reapplied: []engine.ReappliedAccount{
			{Name: "chosen", Preset: engine.PresetCustom, Tables: []engine.TableGrant{{TableRef: engine.TableRef{Schema: "public", Table: "t1"}, Select: true, Insert: true}}},
			{Name: "reader", Preset: engine.PresetRead},
			{Name: "empty", Preset: engine.PresetCustom},
		},
		Missing: []engine.TableRef{{Schema: "public", Table: "t2"}, {Schema: "stats", Table: "jours"}},
		Emptied: []string{"empty"},
		Skipped: []engine.SkippedAccount{{Name: "odd", Reason: engine.SkipModified},
			{Name: "cut", Reason: engine.SkipLoginRemoved}},
	}}
	r := execRestore(t, context.Background(), rf, rs, true, strings.NewReader("app\n"), "app", "--replace")
	require.Equal(t, 0, r.code, r.err)
	assert.Contains(t, r.err, "Account permissions reapplied: chosen (Custom: public.t1 read/insert), reader (Read), empty (Custom).\n")
	assert.Contains(t, r.err, "Tables missing from the backup, removed from the custom accounts: public.t2, stats.jours.\n")
	assert.Contains(t, r.err, "Account empty no longer has any table: it keeps only the connection to the database. Choose its tables on the Accounts page.\n")
	assert.Contains(t, r.err, "Account odd left as is (changed outside the console): Basalith gave it no permission on the restored database. Fix it by hand or delete it on the Accounts page.\n")
	assert.Contains(t, r.err, "Account cut left as is (login removed by hand): Basalith gave it no permission on the restored database. Fix it by hand or delete it on the Accounts page.\n")
	assert.NotContains(t, r.err, "No account is copied")
	assert.Equal(t, "DATABASE_URL=url-app-PASSWORD\nDIRECT_URL=direct-app-PASSWORD\n", r.out)

	// Without accounts: no line about accounts.
	svc, rs = newRestoreFakes()
	r = execRestore(t, context.Background(), &replaceFake{fakeService: svc}, rs, true, strings.NewReader("app\n"), "app", "--replace")
	require.Equal(t, 0, r.code, r.err)
	assert.NotContains(t, r.err, "ccount")
}

// The permissions of an account could not be set again: the database is replaced
// (nothing to undo), the output says so and says what to run again.
func TestRestore_ReplaceAccountsNotReapplied(t *testing.T) {
	svc, rs := newRestoreFakes()
	err := fmt.Errorf("replace project app: %w: app.lost: the database is busy; accounts to redo: app.lost (Custom: public.t1 read)",
		engine.ErrAccountsNotReapplied)
	rf := &replaceFake{fakeService: svc, replaceErr: err, accounts: engine.AccountsReapplied{Reapplied: []engine.ReappliedAccount{{Name: "reader", Preset: engine.PresetRead}}}}
	r := execRestore(t, context.Background(), rf, rs, true, strings.NewReader("app\n"), "app", "--replace")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "Account permissions reapplied: reader (Read).")
	assert.Contains(t, r.err, "Database app replaced, but the permissions of some accounts were not reapplied")
	assert.Contains(t, r.err, "app.lost (Custom: public.t1 read)")
	assert.Contains(t, r.err, accountsRetryHint)
	assert.Contains(t, r.err, "sudo basalith doctor")
	assert.NotContains(t, r.err, "still contains")
	assert.NotContains(t, r.err, "The state of the databases is not known")

	// With PgBouncer paused: both are said.
	svc, rs = newRestoreFakes()
	both := errors.Join(fmt.Errorf("%w: console unreachable", engine.ErrPoolerPaused), err)
	r = execRestore(t, context.Background(), &replaceFake{fakeService: svc, replaceErr: both}, rs, true, strings.NewReader("app\n"), "app", "--replace")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "PgBouncer is still paused")
	assert.Contains(t, r.err, "app.lost (Custom: public.t1 read)")
	assert.Contains(t, r.err, accountsRetryHint)

	// With the old copy left behind: same.
	svc, rs = newRestoreFakes()
	both = errors.Join(fmt.Errorf("%w: app_rold: disk", engine.ErrOldCopyLeft), err)
	r = execRestore(t, context.Background(), &replaceFake{fakeService: svc, replaceErr: both}, rs, true, strings.NewReader("app\n"), "app", "--replace")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "the old copy app_rold")
	assert.Contains(t, r.err, accountsRetryHint)
}

// Accounts unreadable before the swap: the old copy is kept, the
// output says so, without talking about a failed deletion or "listed" tables.
func TestRestore_ReplaceAccountsUnreadableKeepsOldCopy(t *testing.T) {
	err := fmt.Errorf("replace project app: %w: %w: app_rold: the accounts could not be read before the swap (boom); "+
		"their earlier permissions are in app_rold. Accounts to redo: app.reader (Read). Once redone, delete it with: DROP DATABASE app_rold",
		engine.ErrAccountsNotReapplied, engine.ErrOldCopyKept)
	for _, c := range []struct {
		name string
		err  error
	}{{"alone", err}, {"PgBouncer paused", errors.Join(fmt.Errorf("%w: console unreachable", engine.ErrPoolerPaused), err)}} {
		t.Run(c.name, func(t *testing.T) {
			svc, rs := newRestoreFakes()
			r := execRestore(t, context.Background(), &replaceFake{fakeService: svc, replaceErr: c.err}, rs, true, strings.NewReader("app\n"), "app", "--replace")
			assert.Equal(t, 1, r.code)
			assert.Contains(t, r.err, "app.reader (Read)")
			assert.Contains(t, r.err, "DROP DATABASE app_rold")
			assert.Contains(t, r.err, oldCopyKeptHint)
			assert.Contains(t, r.err, "may not match the real permissions: check each account listed in the old copy")
			assert.NotContains(t, r.err, accountsRetryHint)
			assert.NotContains(t, r.err, "could not be deleted")
			assert.Contains(t, r.err, "sudo basalith doctor")
		})
	}
	svc, rs := newRestoreFakes()
	r := execRestore(t, context.Background(), &replaceFake{fakeService: svc, replaceErr: err}, rs, true, strings.NewReader("app\n"), "app", "--replace")
	assert.Contains(t, r.err, "Database app replaced, but its accounts could not be read before the swap: the old copy app_rold is kept.")
}

func TestRestore_ReplaceWrongConfirmationChangesNothing(t *testing.T) {
	for _, in := range []string{"other\n", "", "App\n", "yes\n", "app extra\n"} {
		t.Run(fmt.Sprintf("%q", in), func(t *testing.T) {
			svc, rs := newRestoreFakes()
			rf := &replaceFake{fakeService: svc}
			r := execRestore(t, context.Background(), rf, rs, true, strings.NewReader(in), "app", "--replace")
			assert.Equal(t, 1, r.code)
			assert.Contains(t, r.err, "Canceled: nothing was changed.")
			assert.Empty(t, svc.calls, "neither Create, nor Replace, nor Delete")
			assert.Equal(t, []string{"open app []", "check app"}, rs.calls, "nothing is restored")
			assert.Empty(t, r.out)
		})
	}
}

func TestRestore_ReplaceCtrlCWhileWaitingGives130(t *testing.T) {
	svc, rs := newRestoreFakes()
	rf := &replaceFake{fakeService: svc}
	pr, pw := io.Pipe()
	defer pw.Close()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	r := execRestore(t, ctx, rf, rs, true, pr, "app", "--replace")
	assert.Equal(t, 130, r.code)
	assert.Empty(t, svc.calls)
}

func TestRestore_ReplaceFailureStatesWhatRemains(t *testing.T) {
	svc, rs := newRestoreFakes()
	rs.restoreErr = errors.New("pg_restore failed: ERROR: syntax")
	rf := &replaceFake{fakeService: svc}
	r := execRestore(t, context.Background(), rf, rs, true, strings.NewReader("app\n"), "app", "--replace")
	assert.Equal(t, 1, r.code)
	assert.Empty(t, r.out)
	assert.Contains(t, r.err, "pg_restore failed")
	assert.Contains(t, r.err, "still contains its original data")
	assert.NotContains(t, r.err, "put the databases back in place")
	assert.Contains(t, r.err, "sudo basalith doctor")
}

func TestRestore_ReplaceOfNonProject(t *testing.T) {
	svc, rs := newRestoreFakes()
	svc.err = fmt.Errorf("replace: %w", engine.ErrNotAProject)
	rf := &replaceFake{fakeService: svc, replaceErr: svc.err}
	r := execRestore(t, context.Background(), rf, rs, true, strings.NewReader("basalith\n"), "basalith", "--replace")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "basalith is not a Basalith project")
	assert.Contains(t, r.err, "\"basalith project list\"")
}

func TestRestore_ReplaceErrorMessages(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want []string
		not  []string
	}{
		{"project not found", engine.ErrProjectNotFound, []string{"No project app.", "\"basalith project list\""}, nil},
		{"incomplete swap", fmt.Errorf("%w: cause. ALTER DATABASE app_rold RENAME TO app", engine.ErrSwapIncomplete),
			[]string{"ALTER DATABASE app_rold RENAME TO app", "Nothing was deleted"}, []string{"still contains"}},
		{"interrupted swap", fmt.Errorf("%w: app is missing", engine.ErrSwapInterrupted),
			[]string{"app is missing", "Nothing was deleted"}, []string{"still contains"}},
		{"PgBouncer paused", fmt.Errorf("%w: console unreachable", engine.ErrPoolerPaused),
			[]string{"Database replaced, but PgBouncer is still paused: run \"sudo docker restart basalith-pgbouncer\" or \"RESUME app\" on the admin console."},
			[]string{"still contains"}},
		{"old copy", fmt.Errorf("%w: app_rold: disk (delete it with: DROP DATABASE app_rold)", engine.ErrOldCopyLeft),
			[]string{"Database replaced, but the old copy app_rold could not be deleted", "DROP DATABASE app_rold"}, []string{"still contains"}},
		{"leftover", fmt.Errorf("%w: app_rtmp exists", engine.ErrRestoreLeftover), []string{"app_rtmp exists"}, []string{"still contains"}},
		{"unknown cause", errors.New("boom"), []string{"boom", "The state of the databases is not known"},
			[]string{"still contains", "put the databases back in place"}},
		{"nothing changed", fmt.Errorf("%w: boom", engine.ErrUntouched), []string{"app still contains its original data"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc, rs := newRestoreFakes()
			rf := &replaceFake{fakeService: svc, replaceErr: c.err}
			r := execRestore(t, context.Background(), rf, rs, true, strings.NewReader("app\n"), "app", "--replace")
			assert.Equal(t, 1, r.code)
			assert.Empty(t, r.out)
			for _, w := range c.want {
				assert.Contains(t, r.err, w)
			}
			for _, w := range c.not {
				assert.NotContains(t, r.err, w)
			}
		})
	}
}

func TestRestore_LockNoticeOnlyForReplace(t *testing.T) {
	const notice = "During the replacement, creating and deleting projects is blocked."
	svc, rs := newRestoreFakes()
	r := execRestore(t, context.Background(), svc, rs, true, strings.NewReader(""), "app")
	assert.NotContains(t, r.err, "is blocked")

	svc, rs = newRestoreFakes()
	r = execRestore(t, context.Background(), &replaceFake{fakeService: svc}, rs, true, strings.NewReader("app\n"), "app", "--replace")
	assert.Contains(t, r.err, notice)
	assert.Contains(t, newRestoreCommand(Deps{}).Long, notice)
}

func TestRestore_StateUnknownDoesNotPointToCommandsAbove(t *testing.T) {
	svc, rs := newRestoreFakes()
	err := fmt.Errorf("%w: %w: boom", engine.ErrSwapIncomplete, engine.ErrStateUnknown)
	rf := &replaceFake{fakeService: svc, replaceErr: err}
	r := execRestore(t, context.Background(), rf, rs, true, strings.NewReader("app\n"), "app", "--replace")
	assert.Equal(t, 1, r.code)
	assert.NotContains(t, r.err, "commands above")
	assert.Contains(t, r.err, "(\\l)")
	assert.Contains(t, r.err, "sudo basalith doctor")
}

// Ambiguous COMMIT: the engine does not know whether the swap succeeded on the server side.
// Its error carries ErrStateUnknown (M3 of the final review): the CLI points
// to \l and doctor, without claiming anything or falling back on its
// generic message.
func TestRestore_AmbiguousCommitShowsStateUnknownAdvice(t *testing.T) {
	svc, rs := newRestoreFakes()
	err := fmt.Errorf("replace project app: %w: COMMIT: connection lost; according to the re-read app still contains the old database and app_rtmp the restore, "+
		"but the swap may have succeeded on the server side. Check with: sudo docker exec -it basalith-postgres psql -U postgres -c '\\l'", engine.ErrStateUnknown)
	rf := &replaceFake{fakeService: svc, replaceErr: err}
	r := execRestore(t, context.Background(), rf, rs, true, strings.NewReader("app\n"), "app", "--replace")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "the swap may have succeeded on the server side")
	assert.Contains(t, r.err, "(\\l)")
	assert.Contains(t, r.err, "sudo basalith doctor")
	assert.NotContains(t, r.err, "\"basalith project list\"", "not the generic message")
	assert.NotContains(t, r.err, "still contains its original data")
	assert.NotContains(t, r.err, "Nothing was deleted: put")
}
