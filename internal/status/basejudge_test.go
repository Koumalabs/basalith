package status

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/store"
)

var (
	bjNow  = time.Date(2026, 11, 14, 15, 0, 0, 0, time.UTC)
	bjHist = store.Baseline{MedianMs: 40, Windows: 600, FirstAt: bjNow.Add(-72 * time.Hour)}
)

// win: a window of n calls of ms each.
func win(n int64, ms float64) store.BaseWindow {
	return store.BaseWindow{Calls: n, ExecMs: float64(n) * ms, Last: bjNow}
}

// baseIn: a healthy database, measured for 3 days, locks read.
func baseIn(w store.BaseWindow, h store.Baseline) BaseInput {
	return BaseInput{
		BaseSignals: BaseSignals{Window: w, Baseline: h, HaveBaseline: true, LocksKnown: true},
		Now:         bjNow, Connections: 5, MaxConnections: 100,
	}
}

func codes(v BaseVerdict) []string {
	out := make([]string, len(v.Causes))
	for i, c := range v.Causes {
		out[i] = c.Code
	}
	return out
}

func causeOf(t *testing.T, v BaseVerdict, code string) Cause {
	t.Helper()
	for _, c := range v.Causes {
		if c.Code == code {
			return c
		}
	}
	t.Fatalf("no cause %s in %v", code, codes(v))
	return Cause{}
}

func TestJudgeBase_Slow(t *testing.T) {
	v := JudgeBase(baseIn(win(300, 310), bjHist))
	require.Equal(t, LevelAttention, v.Level)
	require.NotNil(t, v.Slow)
	require.InDelta(t, 310, v.Slow.MeanMs, 1e-9)
	require.Equal(t, 40.0, v.Slow.BaselineMs)
	require.Equal(t, bjNow.Add(-15*time.Minute), v.Slow.Since, "without a known start: the start of the window")
	require.Equal(t, "Slow for 15 min: 310 ms instead of 40 ms.", v.Reason)
	require.Equal(t, "slow", v.Causes[0].Code)
	require.True(t, v.Causes[0].Main)
	require.Equal(t, "Average time 310 ms instead of 40 ms.", v.Causes[0].Evidence)
	require.Equal(t, "Average time 310 ms instead of 40 ms.", v.Likely)

	h := bjHist
	h.MedianMs = 4
	in := baseIn(win(300, 310), h)
	since := bjNow.Add(-25 * time.Minute)
	in.Since = &since
	v = JudgeBase(in)
	require.Equal(t, LevelAlert, v.Level)
	require.Equal(t, since, v.Slow.Since)
	require.Equal(t, "Slow for 25 min: 310 ms instead of 4 ms.", v.Reason)

	since = bjNow.Add(-3*time.Hour - 10*time.Minute)
	v = JudgeBase(in)
	require.Equal(t, "Slow for 3 h: 310 ms instead of 4 ms.", v.Reason)
}

func TestJudgeBase_Unknown(t *testing.T) {
	in := baseIn(win(300, 900), bjHist)
	in.SpeedUnknown = true
	in.ErrorsUnknown, in.Errors = true, 0
	in.Server.Unknown = true
	v := JudgeBase(in)
	require.Equal(t, LevelOK, v.Level)
	require.Nil(t, v.Slow)
	require.False(t, v.HistoryShort)
	require.Equal(t, "Speed not measured.", causeOf(t, v, "slow").Evidence)
	require.Equal(t, "Could not be read.", causeOf(t, v, "errors").Evidence)
	require.Equal(t, "Could not be read.", causeOf(t, v, "server").Evidence)
}

func TestJudgeBase_FloorAndMinCalls(t *testing.T) {
	h := bjHist
	h.MedianMs = 4
	v := JudgeBase(baseIn(win(300, 40), h))
	require.Equal(t, LevelOK, v.Level, "10 × the baseline but under the floor")
	require.Nil(t, v.Slow)
	require.Equal(t, "Average time 40 ms over 15 min, usually 4 ms.", causeOf(t, v, "slow").Evidence)
	require.Empty(t, v.Reason)
	require.Empty(t, v.Likely)
	require.False(t, v.Causes[0].Main)

	v = JudgeBase(baseIn(win(99, 500), h))
	require.Equal(t, LevelOK, v.Level, "99 calls: too few to judge")
	require.Nil(t, v.Slow)
}

func TestJudgeBase_HistoryShort(t *testing.T) {
	for name, h := range map[string]store.Baseline{
		"23 h":       {MedianMs: 40, Windows: 600, FirstAt: bjNow.Add(-23 * time.Hour)},
		"19 windows": {MedianMs: 40, Windows: 19, FirstAt: bjNow.Add(-72 * time.Hour)},
	} {
		t.Run(name, func(t *testing.T) {
			v := JudgeBase(baseIn(win(300, 900), h))
			require.Nil(t, v.Slow)
			require.True(t, v.HistoryShort)
			require.Equal(t, LevelOK, v.Level)
			c := causeOf(t, v, "slow")
			require.Equal(t, LevelOK, c.Level)
			require.Equal(t, "History too short to judge the speed.", c.Evidence)
		})
	}
	in := baseIn(win(300, 900), bjHist)
	in.HaveBaseline = false
	require.True(t, JudgeBase(in).HistoryShort)
}

func TestSlowdown(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 11, 14, h, m, 0, 0, time.UTC) }
	row := func(m int, calls int64, ms float64) store.BaseTime {
		return store.BaseTime{At: at(14, m), Project: "app", Calls: calls, ExecMs: float64(calls) * ms}
	}
	rows := []store.BaseTime{row(17, 100, 5), row(18, 100, 300), row(19, 0, 0), row(20, 100, 310), row(21, 100, 320)}
	since, ok := Slowdown(rows, 4)
	require.True(t, ok)
	require.Equal(t, at(14, 17), since, "start of the 14:18 slice")

	gap := []store.BaseTime{row(17, 100, 5), row(18, 100, 300), row(20, 100, 310), row(21, 100, 320)}
	since, ok = Slowdown(gap, 4)
	require.True(t, ok)
	require.Equal(t, at(14, 19), since, "the gap from 14:18 to 14:20 stops it")

	calm := append(append([]store.BaseTime{}, rows...), row(22, 100, 20))
	_, ok = Slowdown(calm, 4)
	require.False(t, ok)

	idle := append(append([]store.BaseTime{}, rows...), row(22, 0, 0))
	since, ok = Slowdown(idle, 4)
	require.True(t, ok, "a last minute with no call is skipped")
	require.Equal(t, at(14, 17), since)

	_, ok = Slowdown(nil, 4)
	require.False(t, ok)
}

func TestJudgeBase_Ranking(t *testing.T) {
	in := baseIn(win(300, 310), bjHist)
	in.Connections = 85
	in.Errors = 2
	v := JudgeBase(in)
	require.Equal(t, LevelAlert, v.Level)
	require.Equal(t, []string{"connections", "slow", "errors", "locks", "server"}, codes(v))
	require.True(t, v.Causes[0].Main)
	require.False(t, v.Causes[1].Main)
	require.Equal(t, "85 out of 100, no client waiting at the pooler.", v.Likely)
	require.Equal(t, "85 connections out of 100: the database is close to the limit.", v.Reason)

	v = JudgeBase(baseIn(win(300, 40), bjHist))
	require.Equal(t, []string{"slow", "locks", "connections", "errors", "server"}, codes(v))
	require.False(t, v.Causes[0].Main)
}

func TestJudgeBase_MainQuery(t *testing.T) {
	in := baseIn(win(300, 310), bjHist)
	in.Connections = 85
	share := 0.82
	in.TopShare, in.TopQuery = &share, "SELECT * FROM orders"
	v := JudgeBase(in)
	require.Equal(t, LevelAlert, v.Level)
	c := v.Causes[0]
	require.Equal(t, "slow", c.Code)
	require.True(t, c.Main)
	require.Equal(t, LevelAttention, c.Level)
	require.Equal(t, 0.82, *c.Share)
	require.Equal(t, "SELECT * FROM orders", c.Query)
	require.Equal(t, "Average time 310 ms instead of 40 ms. A single query takes 82% of the time.", c.Evidence)
	require.Equal(t, "a query that takes 82% of the database's time.", v.Likely)
	require.Equal(t, "connections", v.Causes[1].Code)
	require.False(t, v.Causes[1].Main)

	// A share under 50% is not the most likely cause.
	share = 0.3
	v = JudgeBase(in)
	require.Equal(t, "connections", v.Causes[0].Code)
}

func TestJudgeBase_ServerRaisesLevel(t *testing.T) {
	msg := "Disk 92% full. Delete old backups or grow the disk before it fills up."
	in := baseIn(win(300, 40), bjHist)
	in.Server.Reasons = []Reason{{Code: "disk", Level: LevelAlert, Message: msg}}
	v := JudgeBase(in)
	require.Equal(t, LevelAlert, v.Level)
	c := v.Causes[0]
	require.Equal(t, "server", c.Code)
	require.Equal(t, LevelAlert, c.Level)
	require.Equal(t, msg, c.Evidence)
	require.Equal(t, msg, v.Reason)

	in.Server.Reasons = nil
	in.Server.Load = ServerLoad{CPU: fp(12.4), Disk: fp(50)}
	require.Equal(t, "CPU 12%, disk 50%.", causeOf(t, JudgeBase(in), "server").Evidence)
}

func TestJudgeBase_Locks(t *testing.T) {
	in := baseIn(win(300, 40), bjHist)
	require.Equal(t, "No query is waiting for a lock.", causeOf(t, JudgeBase(in), "locks").Evidence)

	in.Blocked, in.OldestBlockedSeconds = 1, 4
	v := JudgeBase(in)
	require.Equal(t, LevelOK, v.Level, "blocked for less than 10 s")
	require.Equal(t, "1 query blocked by a lock, the oldest for 4 s.", causeOf(t, v, "locks").Evidence)

	in.Blocked, in.BlockedOver10s, in.OldestBlockedSeconds = 2, 1, 12.7
	v = JudgeBase(in)
	require.Equal(t, LevelAttention, v.Level)
	c := v.Causes[0]
	require.Equal(t, "locks", c.Code)
	require.Equal(t, "2 queries blocked by a lock, the oldest for 12 s.", c.Evidence)

	in.LocksKnown = false
	v = JudgeBase(in)
	require.Equal(t, LevelOK, v.Level)
	require.Equal(t, "Could not be read.", causeOf(t, v, "locks").Evidence)
}

func TestJudgeBase_Copy(t *testing.T) {
	in := baseIn(win(300, 40), bjHist)
	in.Server.PoolerWaiting = 3
	in.Errors, in.TopError = 4, `relation "x" does not exist`
	v := JudgeBase(in)
	require.Equal(t, "5 out of 100, 3 clients waiting at the pooler.", causeOf(t, v, "connections").Evidence)
	require.Equal(t, `4 in the past hour, mostly "relation "x" does not exist".`, causeOf(t, v, "errors").Evidence)
	require.Equal(t, "4 Postgres errors in the past hour.", v.Reason)
	require.Equal(t, `4 in the past hour, mostly "relation "x" does not exist".`, v.Likely)

	for ms, want := range map[float64]string{4: "4 ms", 310: "310 ms", 1200: "1.2 s", 999.7: "1.0 s", 0.4: "0.4 ms"} {
		require.Equal(t, want, fmtMs(ms))
	}
}

// The earlier project-list rules, with no change of level or
// of reason (healthy ↔ ok).
func TestJudgeBase_TodayRules(t *testing.T) {
	now := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) *time.Time { v := now.Add(-d); return &v }
	const backupMsg = "No backup for more than 26 h."
	type in struct {
		Connections, MaxConnections       int
		BackupsEnabled, BackupsUnreadable bool
		LastBackup, FirstSeen             *time.Time
		RecentErrors                      int
	}
	cases := []struct {
		name       string
		in         in
		wantLevel  Level
		wantReason string
	}{
		{"healthy", in{Connections: 5, MaxConnections: 100}, LevelOK, ""},
		{"unknown max", in{Connections: 5}, LevelOK, ""},
		{"alert at 80%", in{Connections: 80, MaxConnections: 100}, LevelAlert,
			"80 connections out of 100: the database is close to the limit."},
		{"79 out of 100: healthy", in{Connections: 79, MaxConnections: 100}, LevelOK, ""},
		{"backup too old", in{MaxConnections: 100, BackupsEnabled: true, LastBackup: ago(27 * time.Hour)}, LevelAttention, backupMsg},
		{"recent backup", in{MaxConnections: 100, BackupsEnabled: true, LastBackup: ago(2 * time.Hour)}, LevelOK, ""},
		{"no backup, database seen for 30 h", in{MaxConnections: 100, BackupsEnabled: true, FirstSeen: ago(30 * time.Hour)}, LevelAttention, backupMsg},
		{"no backup, database seen for 2 h", in{MaxConnections: 100, BackupsEnabled: true, FirstSeen: ago(2 * time.Hour)}, LevelOK, ""},
		{"no backup, unknown age", in{MaxConnections: 100, BackupsEnabled: true}, LevelOK, ""},
		{"unreadable backups", in{MaxConnections: 100, BackupsEnabled: true, BackupsUnreadable: true, FirstSeen: ago(100 * time.Hour), RecentErrors: 2}, LevelAttention, "Backups unreadable."},
		{"unreadable backups, alert wins", in{Connections: 90, MaxConnections: 100, BackupsEnabled: true, BackupsUnreadable: true}, LevelAlert,
			"90 connections out of 100: the database is close to the limit."},
		{"backups disabled", in{MaxConnections: 100, LastBackup: ago(100 * time.Hour), FirstSeen: ago(100 * time.Hour)}, LevelOK, ""},
		{"one error", in{MaxConnections: 100, RecentErrors: 1}, LevelAttention, "1 Postgres error in the past hour."},
		{"three errors", in{MaxConnections: 100, RecentErrors: 3}, LevelAttention, "3 Postgres errors in the past hour."},
		{"alert wins", in{Connections: 90, MaxConnections: 100, BackupsEnabled: true, RecentErrors: 2}, LevelAlert,
			"90 connections out of 100: the database is close to the limit."},
		{"backup wins over errors", in{MaxConnections: 100, BackupsEnabled: true, LastBackup: ago(40 * time.Hour), RecentErrors: 2}, LevelAttention, backupMsg},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := JudgeBase(BaseInput{
				BaseSignals:    BaseSignals{Errors: c.in.RecentErrors},
				Now:            now,
				Connections:    c.in.Connections,
				MaxConnections: c.in.MaxConnections,
				BackupsEnabled: c.in.BackupsEnabled, BackupsUnreadable: c.in.BackupsUnreadable,
				LastBackup: c.in.LastBackup, FirstSeen: c.in.FirstSeen,
			})
			assert.Equal(t, c.wantLevel, v.Level)
			assert.Equal(t, c.wantReason, v.Reason)
		})
	}
}

// The slowness cause carries its query's identifier, as a string.
func TestJudgeBase_QueryID(t *testing.T) {
	in := baseIn(win(300, 310), bjHist)
	share := 0.8
	in.TopShare, in.TopQuery, in.TopQueryID = &share, "SELECT 1", -9223372036854775807
	c := causeOf(t, JudgeBase(in), "slow")
	require.EqualValues(t, -9223372036854775807, c.QueryID)
	b, err := json.Marshal(c)
	require.NoError(t, err)
	require.Contains(t, string(b), `"queryId":"-9223372036854775807"`)

	b, err = json.Marshal(causeOf(t, JudgeBase(baseIn(win(300, 40), bjHist)), "slow"))
	require.NoError(t, err)
	require.NotContains(t, string(b), "queryId")
}

// Measurement stopped: the server cause goes to attention for a database that has a
// history, not to alert.
func TestJudgeBase_StaleSample(t *testing.T) {
	at := bjNow.Add(-40 * time.Minute)
	stale := ServerSignals{Reasons: []Reason{{Code: "stale", Level: LevelAttention, Message: "Measurement stopped 40 min ago."}}, StaleSince: &at}

	in := baseIn(store.BaseWindow{}, bjHist)
	in.Server = stale
	v := JudgeBase(in)
	require.Equal(t, LevelAttention, v.Level)
	srv := causeOf(t, v, "server")
	require.Equal(t, LevelAttention, srv.Level)
	require.Equal(t, "Measurement stopped 40 min ago.", srv.Evidence)

	// Without a history: nothing to report on this point.
	in = baseIn(store.BaseWindow{}, store.Baseline{})
	in.HaveBaseline = false
	in.Server = stale
	v = JudgeBase(in)
	require.Equal(t, LevelOK, causeOf(t, v, "server").Level)

	// No sample kept, known database: attention too.
	in = baseIn(store.BaseWindow{}, bjHist)
	in.Server = ServerSignals{Reasons: []Reason{}, NoSample: true}
	v = JudgeBase(in)
	srv = causeOf(t, v, "server")
	require.Equal(t, LevelAttention, srv.Level)
	require.Equal(t, "Measurement stopped.", srv.Evidence)
}

// ReasonCode: the code of the cause that gave Reason, for each possible
// code; empty if the database is healthy.
func TestJudgeBase_ReasonCode(t *testing.T) {
	old := bjNow.Add(-27 * time.Hour)
	cases := []struct {
		name string
		mod  func(in *BaseInput)
		want string
	}{
		{"healthy", func(in *BaseInput) {}, ""},
		{"slow", func(in *BaseInput) { *in = baseIn(win(300, 310), bjHist) }, "slow"},
		{"locks", func(in *BaseInput) { in.Blocked, in.BlockedOver10s, in.OldestBlockedSeconds = 2, 1, 12.7 }, "locks"},
		{"connections", func(in *BaseInput) { in.Connections = 85 }, "connections"},
		{"errors", func(in *BaseInput) { in.Errors, in.TopError = 4, "x" }, "errors"},
		{"server", func(in *BaseInput) {
			in.Server.Reasons = []Reason{{Code: "disk", Level: LevelAlert, Message: "Disk 92% full."}}
		}, "server"},
		{"backup", func(in *BaseInput) { in.BackupsEnabled, in.LastBackup = true, &old }, "backup"},
		{"backup-unreadable", func(in *BaseInput) { in.BackupsEnabled, in.BackupsUnreadable = true, true }, "backup-unreadable"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := baseIn(win(300, 40), bjHist)
			c.mod(&in)
			v := JudgeBase(in)
			require.Equal(t, c.want, v.ReasonCode)
			if c.want == "" {
				require.Empty(t, v.Reason)
			} else {
				require.NotEmpty(t, v.Reason)
			}
		})
	}
}
