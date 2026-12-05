// Package buildinfo exposes values injected at build time.
package buildinfo

// Version is replaced at build time with
// -ldflags "-X github.com/basalith/basalith/internal/buildinfo.Version=...".
var Version = "dev"
