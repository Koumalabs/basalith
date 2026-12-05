package poolersetup_test

import (
	"context"
	"errors"
	"fmt"
	osexec "os/exec"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/testenv"
)

const (
	pauseApp   = "pause_app"
	pauseAppPw = "pause-app-test-password"
	pauseNew   = "pause_new"
	pauseNewPw = "pause-new-test-password"
)

type pauseStack struct {
	*testenv.Stack
	ctx context.Context
}

// startPause: a stack with an application role and its database, reached
// through PgBouncer (auth_query, as in production).
func startPause(t *testing.T) *pauseStack {
	t.Helper()
	s := testenv.StartStack(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	t.Cleanup(cancel)
	pool, err := pgxpool.New(ctx, s.AdminDSN)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, engine.Bootstrap(ctx, pool, engine.Secrets{AuthPassword: s.AuthPassword, ExplorerPassword: s.ExplorerPassword}))
	_, err = pool.Exec(ctx, fmt.Sprintf("CREATE ROLE %s LOGIN PASSWORD '%s'", pauseApp, pauseAppPw))
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "CREATE DATABASE "+pauseApp+" OWNER "+pauseApp)
	require.NoError(t, err)
	// A role that never logs in before the pause: its password is not known
	// to PgBouncer, auth_query must ask Postgres.
	_, err = pool.Exec(ctx, fmt.Sprintf("CREATE ROLE %s LOGIN PASSWORD '%s'", pauseNew, pauseNewPw))
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "GRANT CONNECT ON DATABASE "+pauseApp+" TO "+pauseNew)
	require.NoError(t, err)
	return &pauseStack{Stack: s, ctx: ctx}
}

func (s *pauseStack) app(t *testing.T) *pgx.Conn {
	t.Helper()
	cfg, err := pgx.ParseConfig(fmt.Sprintf("postgres://%s:%s@%s:%d/%s?sslmode=disable", pauseApp, pauseAppPw, s.PoolerHost, s.PoolerPort, pauseApp))
	require.NoError(t, err)
	cfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	c, err := pgx.ConnectConfig(s.ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

// restartPostgres restarts the Postgres container and waits until it
// accepts connections again (pg_isready inside the container).
func (s *pauseStack) restartPostgres(t *testing.T) {
	t.Helper()
	out, err := osexec.CommandContext(s.ctx, "docker", "restart", s.PostgresContainer).CombinedOutput()
	require.NoError(t, err, string(out))
	require.Eventually(t, func() bool {
		return osexec.CommandContext(s.ctx, "docker", "exec", s.PostgresContainer, "pg_isready", "-q", "-h", "127.0.0.1").Run() == nil
	}, 60*time.Second, 200*time.Millisecond)
}

// The heart of the feature: an application queries PgBouncer every 100 ms,
// and another one always has a query running (pg_sleep), while Postgres
// restarts under a pause; neither sees an error, only a wait. Without the
// pause, PgBouncer alone already holds the queries sent while Postgres is
// down, but the query running at the stop is cut ("terminating connection
// due to administrator command"): that is what the pause prevents.
func TestPause_HoldsQueriesDuringPostgresRestart(t *testing.T) {
	s := startPause(t)
	app := s.app(t)
	busy := s.app(t)

	var (
		mu      sync.Mutex
		errs    []error
		queries int
		slowest time.Duration
	)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			case <-time.After(100 * time.Millisecond):
			}
			start := time.Now()
			var one int
			err := app.QueryRow(s.ctx, "SELECT 1").Scan(&one)
			d := time.Since(start)
			mu.Lock()
			queries++
			if err != nil {
				errs = append(errs, err)
			}
			if d > slowest {
				slowest = d
			}
			mu.Unlock()
		}
	}()

	busyDone := make(chan struct{})
	go func() {
		defer close(busyDone)
		for {
			select {
			case <-stop:
				return
			default:
			}
			_, err := busy.Exec(s.ctx, "SELECT pg_sleep(0.5)")
			mu.Lock()
			queries++
			if err != nil {
				errs = append(errs, err)
			}
			mu.Unlock()
		}
	}()

	time.Sleep(700 * time.Millisecond)
	resume, err := poolersetup.PauseAt(s.ctx, s.PoolerAdminDSN)
	require.NoError(t, err)
	require.NotNil(t, resume)
	paused := time.Now()
	s.restartPostgres(t)
	held := time.Since(paused)
	require.NoError(t, resume(s.ctx))
	t.Logf("pause held %s", held)
	time.Sleep(1 * time.Second)
	close(stop)
	<-done
	<-busyDone

	mu.Lock()
	defer mu.Unlock()
	assert.Empty(t, errs, "no query may fail during the restart")
	assert.Greater(t, queries, 5)
	// The restart of a small test Postgres takes about a second: a query
	// sent during the pause waits for most of it, it does not fail.
	assert.Greater(t, slowest, held/2, "a query waited for Postgres (pause held %s)", held)
}

// A client that connects during the pause, with a role PgBouncer has never
// seen (its password goes through auth_query, so through Postgres, which is
// stopped meanwhile), gets in after the resume.
func TestPause_NewClientDuringPause(t *testing.T) {
	s := startPause(t)
	_ = s.app(t) // PgBouncer already has a server connection for this database

	resume, err := poolersetup.PauseAt(s.ctx, s.PoolerAdminDSN)
	require.NoError(t, err)
	require.NotNil(t, resume)

	type result struct {
		one int
		err error
	}
	got := make(chan result, 1)
	go func() {
		cfg, err := pgx.ParseConfig(fmt.Sprintf("postgres://%s:%s@%s:%d/%s?sslmode=disable&connect_timeout=60", pauseNew, pauseNewPw, s.PoolerHost, s.PoolerPort, pauseApp))
		if err != nil {
			got <- result{err: err}
			return
		}
		cfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
		c, err := pgx.ConnectConfig(s.ctx, cfg)
		if err != nil {
			got <- result{err: err}
			return
		}
		defer c.Close(context.Background())
		var one int
		err = c.QueryRow(s.ctx, "SELECT 1").Scan(&one)
		got <- result{one, err}
	}()

	time.Sleep(500 * time.Millisecond)
	s.restartPostgres(t)
	require.NoError(t, resume(s.ctx))
	select {
	case r := <-got:
		require.NoError(t, r.err)
		assert.Equal(t, 1, r.one)
	case <-time.After(60 * time.Second):
		t.Fatal("the new client never got an answer")
	}
}

// A transaction left open blocks the pause: after the limit, Pause names
// it, and PgBouncer is no longer paused (another client gets through).
func TestPause_BlockedByOpenTransaction(t *testing.T) {
	defer poolersetup.SetPauseTimeout(3 * time.Second)()
	s := startPause(t)
	holder := s.app(t)
	connected := time.Now()
	// The connection is older than its transaction: "since" must name the
	// transaction, not the connection.
	time.Sleep(3 * time.Second)
	_, err := holder.Exec(s.ctx, "BEGIN")
	require.NoError(t, err)
	_, err = holder.Exec(s.ctx, "SELECT 1")
	require.NoError(t, err)

	start := time.Now()
	resume, err := poolersetup.PauseAt(s.ctx, s.PoolerAdminDSN)
	took := time.Since(start)
	assert.Nil(t, resume)
	var pb *poolersetup.PauseBlocked
	require.True(t, errors.As(err, &pb), "%v", err)
	require.Len(t, pb.Clients, 1, "%+v", pb.Clients)
	assert.Equal(t, pauseApp, pb.Clients[0].User)
	assert.Equal(t, pauseApp, pb.Clients[0].Database)
	assert.NotEmpty(t, pb.Clients[0].Addr)
	assert.False(t, pb.Clients[0].Since.IsZero())
	assert.True(t, pb.Clients[0].Since.After(connected.Add(1500*time.Millisecond)),
		"since %s, connected at %s", pb.Clients[0].Since, connected)
	assert.Less(t, took, 10*time.Second)
	assert.NotContains(t, err.Error(), adminPwIT)

	other := s.app(t)
	ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancel()
	var one int
	require.NoError(t, other.QueryRow(ctx, "SELECT 1").Scan(&one), "PgBouncer is no longer paused")
}

// A pause left by a killed run ("already suspended/paused"): the next pause
// takes it over, and its resume releases PgBouncer.
func TestPause_AlreadyPausedIsTakenOver(t *testing.T) {
	s := startPause(t)
	app := s.app(t)
	admin, err := pgx.ParseConfig(s.PoolerAdminDSN)
	require.NoError(t, err)
	admin.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	c, err := pgx.ConnectConfig(s.ctx, admin)
	require.NoError(t, err)
	_, err = c.Exec(s.ctx, "PAUSE")
	require.NoError(t, err)
	require.NoError(t, c.Close(s.ctx))

	resume, err := poolersetup.PauseAt(s.ctx, s.PoolerAdminDSN)
	require.NoError(t, err)
	require.NotNil(t, resume)
	require.NoError(t, resume(s.ctx))
	ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancel()
	var one int
	require.NoError(t, app.QueryRow(ctx, "SELECT 1").Scan(&one), "PgBouncer is no longer paused")
}

// Resume after each RELOAD must not write an ERROR in the PgBouncer log when
// nothing is paused: the console lists those lines as pooler errors.
func TestResume_NotPausedLogsNoError(t *testing.T) {
	s := startPause(t)
	since := time.Now().Add(-time.Second).UTC().Format(time.RFC3339)
	require.NoError(t, poolersetup.Resume(s.ctx, s.PoolerAdminDSN))
	out, err := osexec.CommandContext(s.ctx, "docker", "logs", "--since", since, s.PoolerContainerID).CombinedOutput()
	require.NoError(t, err)
	assert.NotContains(t, string(out), "not paused")
	assert.NotContains(t, string(out), "ERROR")

	// Paused, Resume does release it.
	resume, err := poolersetup.PauseAt(s.ctx, s.PoolerAdminDSN)
	require.NoError(t, err)
	require.NotNil(t, resume)
	require.NoError(t, poolersetup.Resume(s.ctx, s.PoolerAdminDSN))
	app := s.app(t)
	ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancel()
	var one int
	require.NoError(t, app.QueryRow(ctx, "SELECT 1").Scan(&one), "PgBouncer is no longer paused")
	require.NoError(t, resume(s.ctx), "the owner's resume afterwards is harmless")
}
