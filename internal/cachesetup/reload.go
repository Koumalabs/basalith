package cachesetup

import (
	"context"

	"github.com/basalith/basalith/internal/cache"
)

// Reload makes the running Valkey read the served certificate again, over its
// Unix socket as basalith-admin (CONFIG SET tls-cert-file and tls-key-file):
// Valkey does not watch the files. Connections already open are not cut. The
// error never contains the password.
func Reload(ctx context.Context, socket, adminPassword, certFile, keyFile string) error {
	a, err := cache.Dial(ctx, socket, adminPassword)
	if err != nil {
		return err
	}
	defer a.Close()
	return a.ReloadTLS(ctx, certFile, keyFile)
}
