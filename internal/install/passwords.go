package install

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/basalith/basalith/internal/cachesetup"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/system"
)

// PasswordOptions are the options of RotatePasswords.
type PasswordOptions struct {
	// Progress receives each line as it happens; nil: nothing. It may be called
	// from another goroutine, never twice at once.
	Progress func(string)
	// Start is called once nothing prevents the change, before the first one; nil:
	// nothing.
	Start func(ctx context.Context)
	// Apply applies basalith.conf again and checks the installation
	// (upgrade.Apply); nil: Reconcile alone.
	Apply func(ctx context.Context) error
}

const (
	passwordsAgain = "sudo basalith passwords rotate"
	// passwordsTimeout bounds the part that no longer listens to a stop signal;
	// the way back has as much for itself.
	passwordsTimeout = 10 * time.Minute
	loginTimeout     = 10 * time.Second

	msgPasswordsUntouched = " Nothing was changed."
	msgPasswordsOldBack   = " The old passwords are back."
	msgPasswordsWritten   = "New passwords: written to basalith.conf and given to Postgres"
	msgPasswordsApply     = "Applying them to the other services (about a minute)"
	msgPasswordsChecked   = "Checked: the new passwords work, the old ones are refused"
	msgPasswordsUndo      = "Failed: putting the old passwords back (about a minute)"
	msgPasswordsNoStop    = "Stopping now would lock the console out of its database: finishing first"
)

// internalPasswords are the passwords RotatePasswords changes: the superuser of
// Postgres, the administrator of PgBouncer and that of Valkey.
type internalPasswords struct{ postgres, admin, valkey string }

func (p internalPasswords) list() []string { return []string{p.postgres, p.admin, p.valkey} }

// cacheAdmin is the part of cache.Admin that changes the password of
// basalith-admin.
type cacheAdmin interface {
	AllowPassword(ctx context.Context, password string) error
	KeepPassword(ctx context.Context, password string) error
	Close()
}

// RotatePasswords replaces the passwords of the administrators of Postgres,
// PgBouncer and Valkey, then checks that the new ones open and that the old ones
// no longer do. The passwords of the databases and of the cache accesses are not
// touched, and neither are pgbouncer_auth and the explorer roles, which have no
// rights of their own and only open from the server.
//
// It can be killed at any point: run again, or followed by install or upgrade,
// it repairs the server. Postgres is told through its Unix socket, inside its
// container, without its current password; PgBouncer rereads its file on a
// signal; Valkey accepts both passwords until the last step. A failure puts the
// old passwords back. The common lock is held by the caller.
func (i *Installer) RotatePasswords(ctx context.Context, o PasswordOptions) error {
	b, cur, err := i.moduleBase()
	if errors.Is(err, errChangeUnfinished) {
		// Perhaps this very command, killed: applying basalith.conf finishes it.
		if b, err = i.base(); err == nil {
			cur, err = parseSettings(withLegacy(b.conf, b.st))
		}
	}
	if err != nil {
		return err
	}
	raw, err := i.Files.Read(config.DefaultFile)
	if err != nil {
		return &StepError{Cause: "Could not read " + config.DefaultFile + ": " + shortErr(err) + "." + msgPasswordsUntouched, Fix: confFix}
	}
	old := internalPasswords{postgres: b.conf[keyPostgresPw], admin: b.conf[keyAdminPw], valkey: b.conf[keyValkeyPw]}
	next := old
	fresh := []*string{&next.postgres, &next.admin, &next.valkey}
	cacheOn := cur.Modules.On(modules.Cache)
	if !cacheOn && aclExists(i.Files) {
		// A cache whose removal did not finish: nobody can tell it.
		fresh = fresh[:2]
	}
	for _, pw := range fresh {
		if *pw, err = engine.GeneratePassword(); err != nil {
			return fmt.Errorf("generating a password: %w", err)
		}
	}
	p := &passwordRun{i: i, h: i.hooks.withDefaults(), o: o, settings: cur, cacheOn: cacheOn,
		st: b.st, digest: b.st.SettingsDigest, raw: raw, old: old, next: next,
		redact: append(old.list(), next.list()...)}
	b.conf[keyPostgresPw], b.conf[keyAdminPw], b.conf[keyValkeyPw] = next.postgres, next.admin, next.valkey
	b.conf["BASALITH_ADMIN_DSN"], b.conf["BASALITH_POOLER_ADMIN_DSN"] = p.dsns(next)
	data, err := config.FormatFile(b.conf)
	if err != nil {
		return errors.New(system.Redact(err.Error(), p.redact))
	}
	if err := p.idle(ctx); err != nil {
		return err
	}
	if o.Start != nil {
		o.Start(ctx)
		if err := p.idle(ctx); err != nil {
			return err
		}
	}
	if ctx.Err() != nil {
		return untouched(ctx)
	}
	// From here on, stopping halfway would leave a console that can no longer
	// open its database.
	defer context.AfterFunc(ctx, func() { p.say(msgPasswordsNoStop) })()
	return p.rotate(context.WithoutCancel(ctx), data)
}

// passwordRun is a run of RotatePasswords.
type passwordRun struct {
	i        *Installer
	h        hooks
	o        PasswordOptions
	settings config.Settings
	cacheOn  bool
	st       State
	digest   string // of the settings, before the run
	raw      []byte // basalith.conf, before the run
	old      internalPasswords
	next     internalPasswords
	redact   []string
	mu       sync.Mutex
}

func (p *passwordRun) rotate(base context.Context, data []byte) error {
	ctx, cancel := context.WithTimeout(base, passwordsTimeout)
	defer cancel()
	p.i.logf("== %s · internal passwords", p.i.now().UTC().Format(time.RFC3339))
	// Valkey first: it alone cannot be told without a password it knows.
	if err := p.allowCache(ctx, p.next.valkey); err != nil {
		// Allowed, but not saved: the new one is forgotten.
		_ = p.keepCache(ctx, p.old.valkey)
		return &StepError{Cause: p.because(err) + msgPasswordsUntouched, Fix: fixOf(err) + " Then run " + passwordsAgain + " again.", Log: LogPath}
	}
	if err := p.give(ctx, data); err != nil {
		return p.back(base, err, false)
	}
	p.say(msgPasswordsWritten)
	p.say(msgPasswordsApply)
	err := p.apply(ctx)
	if err == nil {
		err = p.keepCache(ctx, p.next.valkey)
	}
	if err == nil {
		err = p.check(ctx)
	}
	if err != nil {
		p.i.logf("   failed: %s", p.because(err))
		p.say(msgPasswordsUndo)
		return p.back(base, err, true)
	}
	p.say(msgPasswordsChecked)
	return nil
}

// give writes the new passwords. Killed at any point, it leaves a server that
// Reconcile brings back to basalith.conf: the state says that a change is not
// finished, and Valkey accepts both passwords.
func (p *passwordRun) give(ctx context.Context, data []byte) error {
	if err := p.setDigest(""); err != nil {
		return err
	}
	if err := p.write(data); err != nil {
		return err
	}
	return tellPostgres(ctx, p.i.Runner, p.next.postgres, p.redact)
}

// back puts the old passwords back everywhere, going to the end whatever fails,
// then says what became of the server. applied: the new ones may have reached
// the services, so the configuration is applied again.
func (p *passwordRun) back(base context.Context, cause error, applied bool) error {
	ctx, cancel := context.WithTimeout(base, passwordsTimeout)
	defer cancel()
	var failed error
	try := func(err error) {
		if err != nil && failed == nil {
			failed = err
		}
	}
	try(p.allowCache(ctx, p.old.valkey))
	try(p.write(p.raw))
	try(tellPostgres(ctx, p.i.Runner, p.old.postgres, p.redact))
	if applied {
		try(p.apply(ctx))
	}
	try(p.keepCache(ctx, p.old.valkey))

	if err := p.opens(ctx, p.old); err != nil {
		if failed == nil {
			failed = err
		}
		return &StepError{Cause: p.because(cause) + " The old passwords could not be put back everywhere: " + p.because(failed), Log: LogPath,
			Fix: "Fix this (sudo basalith doctor says what fails), then run " + passwordsAgain + " again: it does not need the current passwords."}
	}
	end := msgPasswordsOldBack
	switch {
	case !applied:
		end = msgPasswordsUntouched
		if err := p.setDigest(p.digest); err != nil {
			p.i.logf("   state not saved: %s", p.because(err))
		}
	case failed != nil && p.because(failed) != p.because(cause):
		end += " The configuration could not be applied again: " + p.because(failed)
	}
	return &StepError{Cause: p.because(cause) + end, Fix: fixOf(cause) + " Then run " + passwordsAgain + " again.", Log: LogPath}
}

func fixOf(err error) string {
	var se *StepError
	if errors.As(err, &se) && se.Fix != "" {
		return se.Fix
	}
	return "Fix this (details in " + LogPath + ")."
}

func (p *passwordRun) say(line string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.i.logf("   %s", line)
	if p.o.Progress != nil {
		p.o.Progress(line)
	}
}

func (p *passwordRun) dsns(pw internalPasswords) (postgres, pooler string) {
	return localDSN("postgres", pw.postgres, p.settings.PostgresPort, "postgres"),
		localDSN("pgbouncer_admin", pw.admin, p.settings.PoolerPort, "pgbouncer")
}

// idle refuses to start during a creation, a deletion or a restore in place:
// they read the password of PgBouncer when they start and need it at the end.
func (p *passwordRun) idle(ctx context.Context) error {
	res, err := p.i.Runner.Run(ctx, system.Cmd{Name: "docker",
		Args: []string{"exec", pgsetup.Container, "psql", "-X", "-U", "postgres", "-d", "postgres", "-tAc", engine.TryLockSQL}})
	if ctx.Err() != nil {
		return untouched(ctx)
	}
	if err != nil {
		return &StepError{Cause: "Postgres does not answer: " + p.because(err) + msgPasswordsUntouched,
			Fix: "Run sudo basalith doctor, fix what it reports, then run " + passwordsAgain + " again."}
	}
	if strings.TrimSpace(string(res.Stdout)) != "t" {
		return &StepError{Cause: "A database is being created, deleted or changed, or a restore is running." + msgPasswordsUntouched,
			Fix: "Wait for it to finish, then run " + passwordsAgain + " again."}
	}
	return nil
}

func (p *passwordRun) setDigest(digest string) error {
	p.st.SettingsDigest = digest
	return p.st.Save()
}

// write writes basalith.conf, readable by the console.
func (p *passwordRun) write(data []byte) error {
	if err := p.i.Files.Write(config.DefaultFile, data, 0o640, "root", "basalith"); err != nil {
		return fmt.Errorf("writing %s: %w", config.DefaultFile, err)
	}
	return nil
}

// withCache runs do as basalith-admin, with whichever password opens Valkey.
func (p *passwordRun) withCache(ctx context.Context, do func(cacheAdmin) error) error {
	if !p.cacheOn {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()
	a, err := p.h.cacheAdmin(ctx, p.next.valkey)
	if cachesetup.IsAuthError(err) {
		a, err = p.h.cacheAdmin(ctx, p.old.valkey)
	}
	if err == nil {
		defer a.Close()
		err = do(a)
	}
	if err != nil {
		return fmt.Errorf("the password of the cache administrator could not be changed: %w", err)
	}
	return nil
}

func (p *passwordRun) allowCache(ctx context.Context, password string) error {
	return p.withCache(ctx, func(a cacheAdmin) error { return a.AllowPassword(ctx, password) })
}

func (p *passwordRun) keepCache(ctx context.Context, password string) error {
	return p.withCache(ctx, func(a cacheAdmin) error { return a.KeepPassword(ctx, password) })
}

func (p *passwordRun) apply(ctx context.Context) error {
	if p.o.Apply != nil {
		return p.o.Apply(ctx)
	}
	_, err := p.i.Reconcile(ctx)
	return err
}

// door is a server and the password that opens it.
type door struct {
	who     string
	open    func(ctx context.Context) error
	refused func(error) bool
}

func (p *passwordRun) doors(pw internalPasswords) []door {
	pg, pooler := p.dsns(pw)
	ds := []door{
		{"the Postgres superuser", func(ctx context.Context) error { return p.h.login(ctx, pg) }, isRefusal},
		{"the PgBouncer administrator", func(ctx context.Context) error { return p.h.login(ctx, pooler) }, isRefusal},
	}
	if p.cacheOn {
		ds = append(ds, door{"the cache administrator", func(ctx context.Context) error {
			a, err := p.h.cacheAdmin(ctx, pw.valkey)
			if err == nil {
				a.Close()
			}
			return err
		}, cachesetup.IsAuthError})
	}
	return ds
}

func (d door) try(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()
	return d.open(ctx)
}

// opens says whether pw opens every server.
func (p *passwordRun) opens(ctx context.Context, pw internalPasswords) error {
	for _, d := range p.doors(pw) {
		if err := d.try(ctx); err != nil {
			return fmt.Errorf("%s does not open: %w", d.who, err)
		}
	}
	return nil
}

// check opens each server with its new password, then tries the old one.
func (p *passwordRun) check(ctx context.Context) error {
	was := p.doors(p.old)
	for n, d := range p.doors(p.next) {
		if err := d.try(ctx); err != nil {
			return fmt.Errorf("%s does not open with its new password: %w", d.who, err)
		}
		err := was[n].try(ctx)
		if err == nil {
			return fmt.Errorf("%s still opens with its old password", d.who)
		}
		// Only an answer of the server proves the refusal.
		if !d.refused(err) {
			return fmt.Errorf("could not check that %s refuses its old password: %w", d.who, err)
		}
	}
	return nil
}

// because returns the cause of err as a sentence, without any password.
func (p *passwordRun) because(err error) string {
	msg := shortErr(err)
	var se *StepError
	if errors.As(err, &se) {
		msg = shortErr(se)
	}
	return strings.TrimSuffix(capitalize(system.Redact(msg, p.redact)), ".") + "."
}

// tellPostgres gives the superuser its password, without the current one. Only a
// SCRAM verifier leaves this process, on the standard input: neither the process
// list nor the Postgres log can hold the password.
func tellPostgres(ctx context.Context, r system.Runner, password string, redact []string) error {
	verifier, err := engine.ScramLiteral(password)
	if err != nil {
		return err
	}
	_, err = r.Run(ctx, system.Cmd{
		Name:    "docker",
		Args:    []string{"exec", "-i", pgsetup.Container, "psql", "-X", "-q", "-U", "postgres", "-d", "postgres", "-v", "ON_ERROR_STOP=1"},
		Stdin:   strings.NewReader("ALTER ROLE postgres PASSWORD " + verifier + ";\n"),
		Secrets: append([]string{verifier}, redact...),
	})
	if err != nil {
		return fmt.Errorf("Postgres did not take its password: %w", err)
	}
	return nil
}

// isRefusal says whether the server answered, and refused the password: 28P01
// for Postgres, 08P01 for PgBouncer.
func isRefusal(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && strings.Contains(pgErr.Message, "authentication failed")
}

// login opens then closes a connection, without sending any query: the PgBouncer
// console refuses the extended protocol.
func login(ctx context.Context, dsn string) error {
	conn, err := pgconn.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	return conn.Close(ctx)
}
