package install

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// An expiry date is written in UTC, whatever the zone of the value:
// Feb 1, 23:30 UTC is Feb 2 in Kiritimati (UTC+14) and stays Feb 1 at
// UTC-12, but Basalith always writes "Feb 1".
func TestFormatDate_UTC(t *testing.T) {
	at := time.Date(2027, 2, 1, 23, 30, 0, 0, time.UTC)
	for _, loc := range []*time.Location{time.UTC, time.FixedZone("UTC+14", 14*3600), time.FixedZone("UTC-12", -12*3600), time.Local} {
		assert.Equal(t, "Feb 1, 2027", FormatDate(at.In(loc)), loc.String())
		assert.Equal(t, "Feb 1", englishDate(at.In(loc)), loc.String())
	}
	// Dec 31, 23:30 UTC is already the next year at UTC+14, but the date is written in UTC: the year stays 2026.
	nye := time.Date(2026, 12, 31, 23, 30, 0, 0, time.UTC).In(time.FixedZone("UTC+14", 14*3600))
	assert.Equal(t, "Dec 31, 2026", FormatDate(nye))
}

func TestFormatDays(t *testing.T) {
	for n, want := range map[int]string{-1: "less than a day", 0: "less than a day", 1: "1 day", 2: "2 days", 14: "14 days"} {
		assert.Equal(t, want, FormatDays(n), "%d", n)
	}
}
