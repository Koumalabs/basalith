// Command reloadcheck is built by reload_test.go and run in a container that
// shares the socket folder of a real Valkey: Docker Desktop does not share
// Unix sockets with the host. "ping" dials the socket as basalith-admin
// (cache.Dial), "reload" runs cachesetup.Reload. The password comes from
// VALKEY_ADMIN_PASSWORD.
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/basalith/basalith/internal/cache"
	"github.com/basalith/basalith/internal/cachesetup"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: reloadcheck ping|reload")
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pw := os.Getenv("VALKEY_ADMIN_PASSWORD")
	var err error
	switch os.Args[1] {
	case "ping":
		var a *cache.Admin
		if a, err = cache.Dial(ctx, cachesetup.Socket, pw); err == nil {
			a.Close()
		}
	case "reload":
		err = cachesetup.Reload(ctx, cachesetup.Socket, pw, cachesetup.CertFile, cachesetup.KeyFile)
	default:
		err = fmt.Errorf("unknown mode %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("ok")
}
