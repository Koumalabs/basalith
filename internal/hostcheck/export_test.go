package hostcheck

import "time"

// SetTimeouts shortens the timeouts for the tests; the returned function restores them.
func SetTimeouts(cmd, dns time.Duration) (restore func()) {
	oc, od := cmdTimeout, dnsTimeout
	cmdTimeout, dnsTimeout = cmd, dns
	return func() { cmdTimeout, dnsTimeout = oc, od }
}
