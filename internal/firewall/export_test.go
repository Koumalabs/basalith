package firewall

import (
	"testing"
	"time"
)

// SetDiscoverTimeout shortens the discovery timeout for the duration of the test.
func SetDiscoverTimeout(t *testing.T, d time.Duration) {
	old := discoverTimeout
	discoverTimeout = d
	t.Cleanup(func() { discoverTimeout = old })
}
