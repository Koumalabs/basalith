package engine

import (
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

func TestClassifyTooManyConnections(t *testing.T) {
	pg := func(msg string) error {
		return fmt.Errorf("connect: %w", &pgconn.PgError{Code: "53300", Message: msg})
	}
	require.ErrorIs(t, classifyTooManyConnections(pg(`too many connections for role "basalith_x_app"`)), ErrExplorerBusy)
	for _, m := range []string{"sorry, too many clients already", "remaining connection slots are reserved for roles with the SUPERUSER attribute"} {
		got := classifyTooManyConnections(pg(m))
		require.ErrorIs(t, got, ErrServerFull, m)
		require.NotErrorIs(t, got, ErrExplorerBusy, m)
	}
	require.ErrorIs(t, classifyTooManyConnections(fmt.Errorf("other")), ErrServerFull)
}
