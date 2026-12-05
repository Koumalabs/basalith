// Package deploy embeds the deployment files the installer needs at run
// time.
package deploy

import "embed"

// PgBouncer is the build context of the PgBouncer image: Dockerfile,
// entrypoint.sh and pgbouncer.ini, under the "pgbouncer" folder.
//
//go:embed pgbouncer
var PgBouncer embed.FS
