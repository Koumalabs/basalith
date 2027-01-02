package poolersetup_test

import (
	osexec "os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPooler_StopDoesNotWaitForClients guards STOPSIGNAL in
// deploy/pgbouncer/Dockerfile. Since 1.23, PgBouncer waits on SIGTERM, the
// default of "docker stop", until every client has left, and refuses new ones
// meanwhile: an application keeps its connections open, so each stop lasted the
// 10 s after which Docker kills it. On SIGINT it only waits for the
// transactions in progress, which must still end normally.
func TestPooler_StopDoesNotWaitForClients(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test: skipped with -short")
	}
	s := startPause(t)
	idle, busy := s.app(t), s.app(t)
	_, err := idle.Exec(s.ctx, "SELECT 1") // stays connected, as the pool of an application does
	require.NoError(t, err)

	tx, err := busy.Begin(s.ctx)
	require.NoError(t, err)
	_, err = tx.Exec(s.ctx, "CREATE TABLE kept (id int)")
	require.NoError(t, err)
	committed := make(chan error, 1)
	go func() {
		if _, err := tx.Exec(s.ctx, "INSERT INTO kept SELECT 1 FROM pg_sleep(2)"); err != nil {
			committed <- err
			return
		}
		committed <- tx.Commit(s.ctx)
	}()
	time.Sleep(500 * time.Millisecond)

	// 10 s: the default of Docker, which the real container has; testcontainers
	// creates its own with 1 s.
	start := time.Now()
	out, err := osexec.CommandContext(s.ctx, "docker", "stop", "-t", "10", s.PoolerContainerID).CombinedOutput()
	took := time.Since(start)
	require.NoError(t, err, string(out))
	t.Logf("stopped in %s", took)
	assert.NoError(t, <-committed, "the transaction in progress must end normally")
	assert.Less(t, took, 7*time.Second, "the stop must not wait for the clients to leave")
}
