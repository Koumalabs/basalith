package install

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/system"
)

// PasswordOptions are the options of RotatePasswords.
type PasswordOptions struct {
	// Progress receives each line as it happens; nil: nothing. It may be called
	// from another goroutine, never twice at once.
	Progress func(string)
	// Apply applies basalith.conf again and checks the installation
	// (upgrade.Apply); nil: Reconcile alone.
	Apply func(ctx context.Context) error
}

const (
	passwordsAgain = "sudo basalith passwords rotate"
	// passwordsTimeout bounds the part that no longer listens to a stop signal,
	// way back included.
	passwordsTimeout = 10 * time.Minute
	loginTimeout     = 10 * time.Second

	msgPasswordsOldBack = " The old passwords are back."
	msgPasswordsWritten = "New passwords: written to basalith.conf and given to Postgres"
	msgPasswordsApply   = "Applying them to PgBouncer and to the console (about a minute)"
	msgPasswordsChecked = "Checked: the new passwords open Postgres and PgBouncer, the old ones are refused"
	msgPasswordsUndo    = "Failed: putting the old passwords back (about a minute)"
	msgPasswordsNoStop  = "Stopping now would lock the console out of its database: finishing first"
)

// internalPasswords are the two passwords RotatePasswords changes: the superuser
// of Postgres and the administrator of PgBouncer.
type internalPasswords struct{ postgres, admin string }

func (p internalPasswords) list() []string { return []string{p.postgres, p.admin} }

// RotatePasswords replaces the passwords of the Postgres superuser and of the
// PgBouncer administrator, then checks that the new ones open and that the old
// ones no longer do. The database passwords of the projects are not touched, and
// neither are the other internal ones (pgbouncer_auth, explorer, Valkey).
//
// The current passwords are not needed: Postgres is told through its Unix
// socket, inside its container. That is what makes the command safe to run again
// after a cut at any point. A failure puts the old passwords back. The common
// lock is held by the caller.
func (i *Installer) RotatePasswords(ctx context.Context, o PasswordOptions) error {
	b, cur, err := i.moduleBase()
	if errors.Is(err, errChangeUnfinished) {
		// Perhaps this very command, cut: applying basalith.conf finishes it.
		if b, err = i.base(); err == nil {
			cur, err = parseSettings(withLegacy(b.conf, b.st))
		}
	}
	if err != nil {
		return err
	}
	raw, err := i.Files.Read(config.DefaultFile)
	if err != nil {
		return &StepError{Cause: "Could not read " + config.DefaultFile + ": " + shortErr(err) + ". Nothing was changed.", Fix: confFix}
	}
	old := internalPasswords{postgres: b.conf[keyPostgresPw], admin: b.conf[keyAdminPw]}
	var next internalPasswords
	for _, pw := range []*string{&next.postgres, &next.admin} {
		if *pw, err = engine.GeneratePassword(); err != nil {
			return fmt.Errorf("generating a password: %w", err)
		}
	}
	p := &passwordRun{i: i, h: i.hooks.withDefaults(), o: o, settings: cur,
		redact: append(old.list(), next.list()...)}
	b.conf[keyPostgresPw], b.conf[keyAdminPw] = next.postgres, next.admin
	b.conf["BASALITH_ADMIN_DSN"], b.conf["BASALITH_POOLER_ADMIN_DSN"] = p.dsns(next)
	data, err := config.FormatFile(b.conf)
	if err != nil {
		return errors.New(system.Redact(err.Error(), p.redact))
	}

	if ctx.Err() != nil {
		return untouched(ctx)
	}
	// From here on, stopping halfway would leave a console that can no longer
	// open its database.
	defer context.AfterFunc(ctx, func() { p.say(msgPasswordsNoStop) })()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), passwordsTimeout)
	defer cancel()

	i.logf("== %s · internal passwords", i.now().UTC().Format(time.RFC3339))
	// The file first: cut right after it, the console keeps running on what it
	// has already read.
	if err := i.writeConfBytes(data); err != nil {
		return &StepError{Cause: p.because(err) + " Nothing was changed.", Fix: confFix}
	}
	if err := p.tellPostgres(ctx, next.postgres); err != nil {
		return p.notTold(ctx, raw, old, err)
	}
	p.say(msgPasswordsWritten)
	p.say(msgPasswordsApply)
	if err := p.applyAndCheck(ctx, old, next); err != nil {
		return p.undo(ctx, raw, old, err)
	}
	p.say(msgPasswordsChecked)
	return nil
}

// passwordRun is a run of RotatePasswords.
type passwordRun struct {
	i        *Installer
	h        hooks
	o        PasswordOptions
	settings config.Settings
	redact   []string
	mu       sync.Mutex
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

// tellPostgres gives the superuser its password. Only a SCRAM verifier leaves
// this process, on the standard input: neither the process list nor the Postgres
// log can hold the password.
func (p *passwordRun) tellPostgres(ctx context.Context, password string) error {
	verifier, err := engine.ScramLiteral(password)
	if err != nil {
		return err
	}
	_, err = p.i.Runner.Run(ctx, system.Cmd{
		Name:    "docker",
		Args:    []string{"exec", "-i", pgsetup.Container, "psql", "-X", "-q", "-U", "postgres", "-d", "postgres", "-v", "ON_ERROR_STOP=1"},
		Stdin:   strings.NewReader("ALTER ROLE postgres PASSWORD " + verifier + ";\n"),
		Secrets: append([]string{verifier}, p.redact...),
	})
	if err != nil {
		return fmt.Errorf("Postgres did not take the new password: %w", err)
	}
	return nil
}

// notTold ends a run whose password Postgres did not take: basalith.conf is put
// back, and nothing else has moved.
func (p *passwordRun) notTold(ctx context.Context, raw []byte, old internalPasswords, cause error) error {
	werr := p.i.writeConfBytes(raw)
	if werr == nil {
		// The answer may have been lost after the change: tell it again. Its
		// failure does not matter if the old password still opens.
		terr := p.tellPostgres(ctx, old.postgres)
		dsn, _ := p.dsns(old)
		if werr = p.login(ctx, dsn); werr != nil && terr != nil {
			werr = terr
		}
	}
	if werr != nil {
		return p.stuck(cause, werr)
	}
	return &StepError{Cause: p.because(cause) + " Nothing was changed.", Log: LogPath,
		Fix: "Check Postgres (sudo basalith doctor), then run " + passwordsAgain + " again."}
}

// undo puts the old passwords back everywhere.
func (p *passwordRun) undo(ctx context.Context, raw []byte, old internalPasswords, cause error) error {
	p.i.logf("   failed: %s", p.because(cause))
	p.say(msgPasswordsUndo)
	err := p.i.writeConfBytes(raw)
	if err == nil {
		err = p.tellPostgres(ctx, old.postgres)
	}
	if err == nil {
		err = p.apply(ctx)
	}
	if err != nil {
		return p.stuck(cause, err)
	}
	return &StepError{Cause: p.because(cause) + msgPasswordsOldBack, Log: LogPath,
		Fix: "Fix this (details in " + LogPath + "), then run " + passwordsAgain + " again."}
}

// stuck: neither the new passwords nor the old ones could be put in place
// everywhere. The same command does it, whatever the state.
func (p *passwordRun) stuck(cause, err error) error {
	return &StepError{Cause: p.because(cause) + " The old passwords could not be put back everywhere: " + p.because(err), Log: LogPath,
		Fix: "Fix this (sudo basalith doctor says what fails), then run " + passwordsAgain + " again: it does not need the current passwords."}
}

func (p *passwordRun) apply(ctx context.Context) error {
	if p.o.Apply != nil {
		return p.o.Apply(ctx)
	}
	_, err := p.i.Reconcile(ctx)
	return err
}

// applyAndCheck applies basalith.conf, then opens both servers with the new
// passwords and tries the old ones.
func (p *passwordRun) applyAndCheck(ctx context.Context, old, next internalPasswords) error {
	if err := p.apply(ctx); err != nil {
		return err
	}
	newPg, newPooler := p.dsns(next)
	oldPg, oldPooler := p.dsns(old)
	for _, c := range []struct{ who, next, old string }{
		{"the Postgres superuser", newPg, oldPg},
		{"the PgBouncer administrator", newPooler, oldPooler},
	} {
		if err := p.login(ctx, c.next); err != nil {
			return fmt.Errorf("%s does not open with its new password: %w", c.who, err)
		}
		err := p.login(ctx, c.old)
		if err == nil {
			return fmt.Errorf("%s still opens with its old password", c.who)
		}
		// Only an answer of the server proves the refusal.
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) {
			return fmt.Errorf("could not check that %s refuses its old password: %w", c.who, err)
		}
	}
	return nil
}

func (p *passwordRun) login(ctx context.Context, dsn string) error {
	ctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()
	return p.h.login(ctx, dsn)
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

// writeConfBytes writes basalith.conf, readable by the console.
func (i *Installer) writeConfBytes(data []byte) error {
	if err := i.Files.Write(config.DefaultFile, data, 0o640, "root", "basalith"); err != nil {
		return fmt.Errorf("writing %s: %w", config.DefaultFile, err)
	}
	return nil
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
