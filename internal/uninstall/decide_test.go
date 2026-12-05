package uninstall

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestDecide: the only removal rule, on given paths.
func TestDecide(t *testing.T) {
	cert := keptPath{logical: "/etc/basalith/certs/fullchain.pem", real: "/etc/letsencrypt/live/x/fullchain.pem", exists: true, user: true}
	pg := keptPath{logical: "/var/lib/basalith/postgres/18", real: "/srv/basalith/postgres/18", exists: true}
	gone := keptPath{logical: "/var/lib/basalith/backups", real: "/var/lib/basalith/backups"}
	kept := []keptPath{cert, pg, gone}
	for _, tc := range []struct {
		name, p, loc string
		link         bool
		want         verdict
	}{
		{"unrelated file", "/var/lib/basalith/install-state.json", "/srv/basalith/install-state.json", false, removeIt},
		{"kept path, by its real path", "/var/lib/basalith/postgres/18", "/srv/basalith/postgres/18", false, keepIt},
		{"under a kept path", "/var/lib/basalith/postgres/18/PG_VERSION", "/srv/basalith/postgres/18/PG_VERSION", false, keepIt},
		{"same real location, other name", "/var/log/basalith/postgres/18", "/srv/basalith/postgres/18", false, keepIt},
		{"folder that contains a kept path", "/var/lib/basalith/postgres", "/srv/basalith/postgres", false, descend},
		{"sibling folder with a close name", "/var/lib/basalith/postgres/180", "/srv/basalith/postgres/180", false, removeIt},
		{"kept path given by its name", "/var/lib/basalith/backups/a.dump", "/var/lib/basalith/backups/a.dump", false, keepIt},
		{"link that a kept path goes through", "/etc/basalith/certs", "/etc/basalith/certs", true, keepIt},
		{"link that is the kept path", "/etc/basalith/certs/fullchain.pem", "/etc/basalith/certs/fullchain.pem", true, keepIt},
		{"link to a kept path, without leading to it", "/var/lib/basalith/shortcut", "/srv/basalith/shortcut", true, removeIt},
		{"link under a kept path", "/srv/basalith/postgres/18/link", "/srv/basalith/postgres/18/link", true, keepIt},
		{"link that is an absent kept path", "/var/lib/basalith/backups", "/var/lib/basalith/backups", true, keepIt},
		{"unrelated link", "/var/lib/basalith/logs/journals", "/srv/basalith/logs/journals", true, removeIt},
	} {
		got, _ := decide(tc.p, tc.loc, tc.link, kept)
		assert.Equal(t, tc.want, got, tc.name)
	}

	// A link is not kept by an absent kept path unless it is under it.
	got, _ := decide("/var/lib/basalith", "/var/lib/basalith", true, []keptPath{gone})
	assert.Equal(t, removeIt, got, "absent kept path: nothing to reach through the link")

	// The certificate is given by /opt/c.pem, whose resolution goes through the
	// link /etc/basalith/le: this link stays, and its folder is walked.
	opt := keptPath{logical: "/opt/c.pem", real: "/etc/letsencrypt/live/x/c.pem", exists: true, user: true,
		via: []string{"/opt/c.pem", "/etc/basalith/le"}}
	got, _ = decide("/etc/basalith/le", "/etc/basalith/le", true, []keptPath{opt})
	assert.Equal(t, keepIt, got, "link crossed by the resolution of a kept path")
	got, _ = decide("/etc/basalith", "/etc/basalith", false, []keptPath{opt})
	assert.Equal(t, descend, got, "folder that contains such a link")
	got, _ = decide("/etc/basalith/other", "/etc/basalith/other", true, []keptPath{opt})
	assert.Equal(t, removeIt, got, "other link")

	// A kept path / keeps everything.
	got, _ = decide("/var/lib/basalith", "/var/lib/basalith", false, []keptPath{{logical: "/", real: "/"}})
	assert.Equal(t, keepIt, got)

	// Without a kept path, everything goes.
	got, _ = decide("/etc/basalith", "/etc/basalith", false, nil)
	assert.Equal(t, removeIt, got)
}

// TestDedicated: only a target reserved for Basalith can be walked.
func TestDedicated(t *testing.T) {
	for target, want := range map[string]bool{
		"/":                       false,
		"/srv":                    false,
		"/var/lib":                false,
		"/srv/basalith":           true,
		"/mnt/disk/basalith-data": true,
		"/srv/data":               false,
	} {
		assert.Equal(t, want, dedicated(target), target)
	}
}
