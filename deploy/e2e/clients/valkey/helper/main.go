// Command helper serves run.sh: "cert DIR IP" writes cert.pem and key.pem made
// by certself.Generate, "rule NAME PASSWORD" prints the ACL SETUSER arguments
// of cache.ProjectRule, one per line.
package main

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/basalith/basalith/internal/cache"
	"github.com/basalith/basalith/internal/certself"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "helper:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	switch {
	case len(args) == 3 && args[0] == "cert":
		certPEM, keyPEM, err := certself.Generate(net.ParseIP(args[2]), time.Now())
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(args[1], "cert.pem"), certPEM, 0o644); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(args[1], "key.pem"), keyPEM, 0o644)
	case len(args) == 3 && args[0] == "rule":
		for _, a := range cache.ProjectRule(args[1], cache.HashPassword(args[2])) {
			fmt.Println(a)
		}
		return nil
	}
	return fmt.Errorf("usage: helper cert DIR IP | helper rule NAME PASSWORD")
}
