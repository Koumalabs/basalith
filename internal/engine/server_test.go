package engine

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestServer(t *testing.T) {
	e, ctx := openEngine(t, nil)

	info, err := e.Server(ctx)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(info.PostgresVersion, "18."), info.PostgresVersion)
	require.NotContains(t, info.PostgresVersion, " ")
	require.GreaterOrEqual(t, info.MaxConnections, 20)
	require.GreaterOrEqual(t, info.Connections, 1)
}

func TestSettings(t *testing.T) {
	e, _ := openEngine(t, nil)
	require.Equal(t, testSettings(e.stack), e.Settings())
}
