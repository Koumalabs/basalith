package main

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/basalith/basalith/internal/backup"
	"github.com/basalith/basalith/internal/cli"
	"github.com/basalith/basalith/internal/engine"
)

// markNewProjects marks the backups folder of each project it creates
// (backup.MarkCreated), like the console: doctor and the alerts then wait for
// the night's backup instead of reporting it missing.
type markNewProjects struct {
	cli.ProjectService
	dir  string
	warn io.Writer
	now  func() time.Time
}

func (p markNewProjects) Create(ctx context.Context, name string) (engine.Credentials, error) {
	creds, err := p.ProjectService.Create(ctx, name)
	if err != nil {
		return creds, err
	}
	if err := backup.MarkCreated(p.dir, name, p.now()); err != nil {
		// The project exists and its password is only shown now: a warning.
		fmt.Fprintf(p.warn, "Warning: the backups folder of %s is not marked as new (%s): until tonight's backup, sudo basalith doctor reports its backup as missing.\n", name, err)
	}
	return creds, nil
}
