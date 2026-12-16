package firewall_test

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
)

const listTable = "nft list table inet basalith"

// Filtering is true only when the inet basalith table is loaded.
func TestFiltering(t *testing.T) {
	ctx := context.Background()

	got, err := firewall.Filtering(ctx, systemtest.New(t).On(listTable, system.Result{Stdout: []byte("table inet basalith {\n}\n")}, nil))
	require.NoError(t, err)
	assert.True(t, got)

	absent := &system.ExitError{Code: 1, Stderr: "Error: No such file or directory\nlist table inet basalith\n"}
	got, err = firewall.Filtering(ctx, systemtest.New(t).On(listTable, system.Result{}, absent))
	require.NoError(t, err)
	assert.False(t, got, "table absent")

	got, err = firewall.Filtering(ctx, systemtest.New(t).On(listTable, system.Result{}, fmt.Errorf("could not run: %w", exec.ErrNotFound)))
	require.NoError(t, err)
	assert.False(t, got, "nft missing: nothing filters")

	other := &system.ExitError{Code: 1, Stderr: "Error: Operation not permitted"}
	_, err = firewall.Filtering(ctx, systemtest.New(t).On(listTable, system.Result{}, other))
	require.Error(t, err)
	assert.True(t, errors.As(err, new(*system.ExitError)))
}

// Saved: firewall.json is there (written by every nftables load).
func TestSaved(t *testing.T) {
	f := system.Files{Root: t.TempDir()}
	assert.False(t, firewall.Saved(f))
	require.NoError(t, f.MkdirAll("/etc/basalith", 0o755, "", ""))
	require.NoError(t, f.Write(firewall.SpecPath, []byte("{}\n"), 0o644, "", ""))
	assert.True(t, firewall.Saved(f))
}
