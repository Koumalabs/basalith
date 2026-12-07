package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/backup"
	"github.com/basalith/basalith/internal/cli"
	"github.com/basalith/basalith/internal/engine"
)

type createOnly struct {
	cli.ProjectService
	err error
}

func (c createOnly) Create(context.Context, string) (engine.Credentials, error) {
	return engine.Credentials{DatabaseURL: "postgresql://x"}, c.err
}

func TestMarkNewProjects(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 12, 7, 14, 0, 0, 0, time.UTC)
	var warn bytes.Buffer
	p := markNewProjects{ProjectService: createOnly{}, dir: dir, warn: &warn, now: func() time.Time { return at }}

	creds, err := p.Create(context.Background(), "fresh")
	require.NoError(t, err)
	assert.Equal(t, "postgresql://x", creds.DatabaseURL)
	got, ok, err := backup.CreatedAt(dir, "fresh")
	require.NoError(t, err)
	require.True(t, ok)
	assert.True(t, got.Equal(at))
	assert.Empty(t, warn.String())

	// Creation refused: nothing marked.
	p.ProjectService = createOnly{err: engine.ErrProjectExists}
	_, err = p.Create(context.Background(), "other")
	assert.ErrorIs(t, err, engine.ErrProjectExists)
	assert.NoDirExists(t, filepath.Join(dir, "other"))

	// Marking fails: the project is created all the same, with a warning.
	p.ProjectService = createOnly{}
	require.NoError(t, os.Symlink(t.TempDir(), filepath.Join(dir, "linked")))
	_, err = p.Create(context.Background(), "linked")
	require.NoError(t, err)
	assert.Contains(t, warn.String(), "linked")
	assert.Contains(t, warn.String(), "sudo basalith doctor")
}
