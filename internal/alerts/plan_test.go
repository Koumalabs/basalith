package alerts

import (
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	twoChannels = []string{"telegram", "discord"}
	t0          = time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
)

const testHost = "db.exemple.com"

func diskProblem() Problem {
	return Problem{Key: "disk", Title: "Disk", Detail: "8% free on /var/lib (more than 10% needed)",
		Fix: "Free some space.", Repeat: RemindEvery}
}

// check replays a check: Plan, then Record of everything that went out.
func check(st State, found []Problem, channels []string, now time.Time) (State, []Message) {
	next, msgs := Plan(st, found, channels, testHost, now)
	return Record(next, msgs, now), msgs
}

// perChannel counts the messages of each channel.
func perChannel(msgs []Message) map[string]int {
	out := map[string]int{}
	for _, m := range msgs {
		out[m.Channel]++
	}
	return out
}

func kinds(msgs []Message) []string {
	var out []string
	for _, m := range msgs {
		out = append(out, m.Channel+":"+m.Kind)
	}
	return out
}

func TestPlan_OneHourOneMessage(t *testing.T) {
	st := State{}
	var all []Message
	for i := 0; i < 12; i++ {
		var msgs []Message
		st, msgs = check(st, []Problem{diskProblem()}, twoChannels, t0.Add(time.Duration(i)*5*time.Minute))
		all = append(all, msgs...)
	}
	assert.Equal(t, []string{"telegram:problem", "discord:problem"}, kinds(all))
}

func TestPlan_ReminderAfter24h(t *testing.T) {
	st, msgs := check(State{}, []Problem{diskProblem()}, twoChannels, t0)
	require.Len(t, msgs, 2)
	st, msgs = check(st, []Problem{diskProblem()}, twoChannels, t0.Add(24*time.Hour))
	assert.Equal(t, []string{"telegram:reminder", "discord:reminder"}, kinds(msgs))
	assert.Contains(t, msgs[0].Text, "Reminder (for 24 h): Disk")
	_, msgs = check(st, []Problem{diskProblem()}, twoChannels, t0.Add(24*time.Hour+5*time.Minute))
	assert.Empty(t, msgs)
}

func TestPlan_ResolvedAfterTwoAbsentChecks(t *testing.T) {
	st, _ := check(State{}, []Problem{diskProblem()}, twoChannels, t0)
	st, msgs := check(st, nil, twoChannels, t0.Add(5*time.Minute))
	assert.Empty(t, msgs, "a single check without the problem: we wait")
	require.Contains(t, st.Entries, "disk")

	st, msgs = check(st, nil, twoChannels, t0.Add(10*time.Minute))
	assert.Equal(t, []string{"telegram:resolved", "discord:resolved"}, kinds(msgs))
	assert.Equal(t, "Basalith · db.exemple.com\nResolved: Disk", msgs[0].Text)
	require.Contains(t, st.Entries, "disk", "after Record, the entry is still there")

	st, msgs = check(st, nil, twoChannels, t0.Add(15*time.Minute))
	assert.Empty(t, msgs)
	assert.NotContains(t, st.Entries, "disk")
}

func TestRecord_AllocatesMaps(t *testing.T) {
	st := State{Version: stateVersion, Entries: map[string]*Entry{"disk": {Problem: diskProblem(), Since: t0}}}
	require.NotPanics(t, func() {
		st = Record(st, []Message{
			{Channel: "telegram", Key: "disk", Kind: "resolved"},
			{Channel: "discord", Key: "disk", Kind: "problem"},
			{Channel: "discord", Key: "absent", Kind: "problem"},
		}, t0)
	})
	assert.True(t, st.Entries["disk"].ResolvedSent["telegram"])
	assert.Equal(t, t0, st.Entries["disk"].Sent["discord"])
	assert.NotContains(t, st.Entries, "absent")
}

func TestPlan_FlappingNoBurst(t *testing.T) {
	st := State{}
	var all []Message
	for i := 0; i < 24; i++ { // 2 h, one check every 5 min
		var found []Problem
		if i%2 == 0 {
			found = []Problem{{Key: "service:basalith-pgbouncer", Title: "Containers (basalith-pgbouncer)",
				Detail: "basalith-pgbouncer: restarting in a loop", Fix: "Look at the logs.", Repeat: RemindEvery}}
		}
		var msgs []Message
		st, msgs = check(st, found, twoChannels, t0.Add(time.Duration(i)*5*time.Minute))
		all = append(all, msgs...)
	}
	assert.Equal(t, []string{"telegram:problem", "discord:problem"}, kinds(all))
}

func certProblem(stage string) Problem {
	p := Problem{Key: "cert", Title: "Certificate", Detail: "expires soon", Fix: "Run sudo basalith cert renew --force.", Stage: stage}
	if stage == StageExpired || stage == StageUnreadable {
		p.Repeat = RemindEvery
	}
	return p
}

func TestPlan_CertStages(t *testing.T) {
	day := 24 * time.Hour
	expiredAt := t0.Add(14 * day)
	steps := []struct {
		at    time.Time
		stage string
		want  int
	}{
		{t0, Stage14Days, 1},              // 13 j
		{t0.Add(3 * day), Stage14Days, 0}, // 10 j
		{t0.Add(11 * day), Stage3Days, 1}, // 2 j
		{t0.Add(12 * day), Stage3Days, 0}, // 1 j
		{expiredAt, StageExpired, 1},      // expired
		{expiredAt.Add(23 * time.Hour), StageExpired, 0},
		{expiredAt.Add(24 * time.Hour), StageExpired, 1},
	}
	st := State{}
	for i, s := range steps {
		var msgs []Message
		st, msgs = check(st, []Problem{certProblem(s.stage)}, twoChannels, s.at)
		assert.Equal(t, map[string]int{"telegram": s.want, "discord": s.want}, withZero(perChannel(msgs)), "stage %d (%s)", i, s.stage)
	}
	// The worsening keeps the start of the problem.
	assert.Equal(t, t0, st.Entries["cert"].Since)
}

func withZero(m map[string]int) map[string]int {
	for _, ch := range twoChannels {
		if _, ok := m[ch]; !ok {
			m[ch] = 0
		}
	}
	return m
}

func TestPlan_FailedChannelRetriedNext(t *testing.T) {
	next, msgs := Plan(State{}, []Problem{diskProblem()}, twoChannels, testHost, t0)
	require.Len(t, msgs, 2)
	var delivered []Message
	for _, m := range msgs {
		if m.Channel == "telegram" {
			delivered = append(delivered, m)
		}
	}
	st := Record(next, delivered, t0)
	_, msgs = check(st, []Problem{diskProblem()}, twoChannels, t0.Add(5*time.Minute))
	assert.Equal(t, []string{"discord:problem"}, kinds(msgs))
}

func TestPlan_NewChannelGetsOpenProblems(t *testing.T) {
	st, msgs := check(State{}, []Problem{diskProblem()}, []string{"telegram"}, t0)
	require.Equal(t, []string{"telegram:problem"}, kinds(msgs))
	_, msgs = check(st, []Problem{diskProblem()}, twoChannels, t0.Add(5*time.Minute))
	assert.Equal(t, []string{"discord:problem"}, kinds(msgs))
}

func TestPlan_UpgradeEventOnceNoResolved(t *testing.T) {
	ev := Problem{Key: "upgrade:2026-11-13T09:58:00Z", Title: "Update", Detail: "rolled back", Fix: "Run sudo basalith doctor.", Event: true}
	st := State{}
	var all []Message
	for i := 0; i < 12; i++ {
		var msgs []Message
		st, msgs = check(st, []Problem{ev}, twoChannels, t0.Add(time.Duration(i)*5*time.Minute))
		all = append(all, msgs...)
	}
	assert.Equal(t, []string{"telegram:problem", "discord:problem"}, kinds(all))
	for i := 12; i < 20; i++ {
		var msgs []Message
		st, msgs = check(st, nil, twoChannels, t0.Add(time.Duration(i)*5*time.Minute))
		assert.Empty(t, msgs)
	}
	assert.Empty(t, st.Entries)
}

func TestText_Formats(t *testing.T) {
	e := Entry{Problem: diskProblem(), Since: t0}
	assert.Equal(t, "Basalith · db.exemple.com\nProblem: Disk - 8% free on /var/lib (more than 10% needed)\nWhat to do: Free some space.",
		Text("problem", testHost, e, t0))
	assert.Equal(t, "Basalith · db.exemple.com\nReminder (for 3 days): Disk - 8% free on /var/lib (more than 10% needed)\nWhat to do: Free some space.",
		Text("reminder", testHost, e, t0.Add(72*time.Hour)))
	assert.Equal(t, "Basalith · db.exemple.com\nResolved: Disk", Text("resolved", testHost, e, t0))
}

func TestText_NoSecretNoURL(t *testing.T) {
	const token = "123456:ABC-secret"
	e := Entry{Problem: Problem{Key: "x", Title: "Containers",
		Detail: "connection to postgres://basalith:hunter2@127.0.0.1:5432/basalith refused",
		Fix:    "Check postgresql://admin:pw@localhost/db then try again."}, Since: t0}
	for _, kind := range []string{"problem", "reminder", "resolved"} {
		txt := Text(kind, testHost, e, t0.Add(time.Hour))
		assert.NotContains(t, txt, "postgres://", kind)
		assert.NotContains(t, txt, "postgresql://", kind)
		assert.NotContains(t, txt, "hunter2", kind)
		assert.NotContains(t, txt, token, kind)
	}
	// Detect's problems never carry the token: only the
	// channels' configuration knows it.
	for _, p := range []Problem{diskProblem(), certProblem(Stage3Days), memoryProblem(95)} {
		assert.False(t, strings.Contains(Text("problem", testHost, Entry{Problem: p}, t0), token))
	}
}

func svcProblem() Problem {
	return Problem{Key: "service:basalith-pgbouncer", Title: "Containers (basalith-pgbouncer)",
		Detail: "basalith-pgbouncer: restarting in a loop", Fix: "Look at the logs.", Repeat: RemindEvery}
}

// A service that goes down one check in three for 24 h: it comes back
// less than an hour after its "resolved", it is reopened without a message.
func TestPlan_FlappingPeriod3Over24h(t *testing.T) {
	st := State{}
	var all []Message
	for i := 0; i < 24*12; i++ {
		var found []Problem
		if i%3 == 0 {
			found = []Problem{svcProblem()}
		}
		var msgs []Message
		st, msgs = check(st, found, twoChannels, t0.Add(time.Duration(i)*5*time.Minute))
		all = append(all, msgs...)
	}
	for ch, n := range perChannel(all) {
		assert.LessOrEqual(t, n, 3, "channel %s: %v", ch, kinds(all))
	}
	assert.Equal(t, []string{"telegram:problem", "discord:problem", "telegram:resolved", "discord:resolved"}, kinds(all)[:4])
}

// A service reopened while it flaps stays intermittent for 24 h: it
// takes 12 clean checks, and at most one "resolved" per 24 h.
// (Fix round 2: the second "resolved" waits 24 h after the first.)
func TestPlan_FlappingNeedsOneCleanHour(t *testing.T) {
	at := func(i int) time.Time { return t0.Add(time.Duration(i) * 5 * time.Minute) }
	st, _ := check(State{}, []Problem{svcProblem()}, twoChannels, at(0))
	st, _ = check(st, nil, twoChannels, at(1))
	st, msgs := check(st, nil, twoChannels, at(2))
	require.Equal(t, []string{"telegram:resolved", "discord:resolved"}, kinds(msgs))
	st, msgs = check(st, []Problem{svcProblem()}, twoChannels, at(3))
	assert.Empty(t, msgs, "came back less than an hour later: reopened without a message")
	var all []Message
	i := 4
	for ; at(i).Before(at(2).Add(FlapFor)); i++ {
		st, msgs = check(st, nil, twoChannels, at(i))
		all = append(all, msgs...)
	}
	assert.Empty(t, all, "a single \"resolved\" per 24 h as long as it is intermittent")
	_, msgs = check(st, nil, twoChannels, at(i))
	assert.Equal(t, []string{"telegram:resolved", "discord:resolved"}, kinds(msgs))
}

// With no return for 24 h, the intermittence stops: 12 clean checks are enough.
func TestPlan_FlappingCleanHourWithoutRecentResolved(t *testing.T) {
	at := func(i int) time.Time { return t0.Add(time.Duration(i) * 5 * time.Minute) }
	st, _ := check(State{}, []Problem{svcProblem()}, twoChannels, at(0))
	st, _ = check(st, nil, twoChannels, at(1))
	st, _ = check(st, nil, twoChannels, at(2))                     // resolved
	st, _ = check(st, []Problem{svcProblem()}, twoChannels, at(3)) // reopened, intermittent
	// It stays there 25 h: neither message (reminder counted from the first send: 1).
	var all []Message
	i := 4
	for ; i < 4+25*12; i++ {
		var msgs []Message
		st, msgs = check(st, []Problem{svcProblem()}, twoChannels, at(i))
		all = append(all, msgs...)
	}
	assert.Equal(t, []string{"telegram:reminder", "discord:reminder"}, kinds(all))
	// Then it disappears: intermittent until at(3)+24 h, already past, so 2 checks.
	st, msgs := check(st, nil, twoChannels, at(i))
	assert.Empty(t, msgs)
	_, msgs = check(st, nil, twoChannels, at(i+1))
	assert.Equal(t, []string{"telegram:resolved", "discord:resolved"}, kinds(msgs))
}

// The certificate that goes from 14d to unreadable and back, one check in
// two: a single "problem", unreadable never lowers the reference.
func TestPlan_CertUnreadableSwingNoBurst(t *testing.T) {
	st := State{}
	var all []Message
	for i := 0; i < 3*288; i++ {
		stage := Stage14Days
		if i%2 == 1 {
			stage = StageUnreadable
		}
		var msgs []Message
		st, msgs = check(st, []Problem{certProblem(stage)}, twoChannels, t0.Add(time.Duration(i)*5*time.Minute))
		all = append(all, msgs...)
	}
	// A "problem", then the daily reminder of unreadable (3 days: 2 reminders).
	assert.Equal(t, []string{"telegram:problem", "discord:problem", "telegram:reminder", "discord:reminder", "telegram:reminder", "discord:reminder"}, kinds(all))

	// 14d then 3d: the worsening still goes out.
	st, msgs := check(st, []Problem{certProblem(Stage3Days)}, twoChannels, t0.Add(3*24*time.Hour))
	assert.Equal(t, []string{"telegram:problem", "discord:problem"}, kinds(msgs))
	// Back to unreadable then 3d: nothing.
	st, msgs = check(st, []Problem{certProblem(StageUnreadable)}, twoChannels, t0.Add(3*24*time.Hour+5*time.Minute))
	assert.Empty(t, msgs)
	_, msgs = check(st, []Problem{certProblem(Stage3Days)}, twoChannels, t0.Add(3*24*time.Hour+10*time.Minute))
	assert.Empty(t, msgs)
}

// Cap: at most MaxPerDay messages per key and per channel over 24 h
// sliding; the surplus is held and listed in Held.
func TestPlan_CapPerKeyPerDay(t *testing.T) {
	st := State{}
	var all, held []Message
	// Comes back every 70 min: each return is a new problem.
	for i := 0; i < 288; i++ {
		var found []Problem
		if i%14 == 0 {
			found = []Problem{diskProblem()}
		}
		next, msgs := Plan(st, found, twoChannels, testHost, t0.Add(time.Duration(i)*5*time.Minute))
		held = append(held, next.Held...)
		st = Record(next, msgs, t0.Add(time.Duration(i)*5*time.Minute))
		all = append(all, msgs...)
	}
	assert.Equal(t, map[string]int{"telegram": MaxPerDay, "discord": MaxPerDay}, perChannel(all))
	assert.NotEmpty(t, held)
	for _, m := range held {
		assert.Equal(t, "disk", m.Key)
	}
}
func TestPlan_RecurrenceAfterOneHourIsNew(t *testing.T) {
	st, _ := check(State{}, []Problem{diskProblem()}, twoChannels, t0)
	st, _ = check(st, nil, twoChannels, t0.Add(5*time.Minute))
	st, msgs := check(st, nil, twoChannels, t0.Add(10*time.Minute))
	require.Len(t, msgs, 2)
	for i := 3; i < 16; i++ { // more than an hour without it
		st, msgs = check(st, nil, twoChannels, t0.Add(time.Duration(i)*5*time.Minute))
		require.Empty(t, msgs)
	}
	_, msgs = check(st, []Problem{diskProblem()}, twoChannels, t0.Add(80*time.Minute))
	assert.Equal(t, []string{"telegram:problem", "discord:problem"}, kinds(msgs))
}

// A transient error reading the update state does not resend
// the event.
func TestPlan_EventSurvivesOneAbsence(t *testing.T) {
	ev := Problem{Key: "upgrade:2026-11-13T09:58:00Z", Title: "Update", Detail: "rolled back", Fix: "x", Event: true}
	st, msgs := check(State{}, []Problem{ev}, twoChannels, t0)
	require.Len(t, msgs, 2)
	st, msgs = check(st, nil, twoChannels, t0.Add(5*time.Minute))
	assert.Empty(t, msgs)
	_, msgs = check(st, []Problem{ev}, twoChannels, t0.Add(10*time.Minute))
	assert.Empty(t, msgs, "no second send")
}

// A certificate stage that goes down (14d → unreadable) takes the pace of the new
// one: the daily reminder applies.
func TestPlan_CertStageDownTakesRepeat(t *testing.T) {
	st, msgs := check(State{}, []Problem{certProblem(Stage14Days)}, twoChannels, t0)
	require.Len(t, msgs, 2)
	st, msgs = check(st, []Problem{certProblem(StageUnreadable)}, twoChannels, t0.Add(time.Hour))
	assert.Empty(t, msgs)
	assert.Equal(t, StageUnreadable, st.Entries["cert"].Stage)
	assert.Equal(t, RemindEvery, st.Entries["cert"].Repeat)
	_, msgs = check(st, []Problem{certProblem(StageUnreadable)}, twoChannels, t0.Add(24*time.Hour))
	assert.Equal(t, []string{"telegram:reminder", "discord:reminder"}, kinds(msgs))
}

func TestPlan_MasksConnURLInState(t *testing.T) {
	p := diskProblem()
	p.Detail = "connection to postgres://basalith:hunter2@127.0.0.1/basalith refused"
	p.Fix = "Check postgresql://a:b@h/db."
	st, _ := Plan(State{}, []Problem{p}, twoChannels, testHost, t0)
	e := st.Entries["disk"]
	assert.NotContains(t, e.Detail+e.Fix, "hunter2")
	assert.NotContains(t, e.Detail+e.Fix, "postgres")
}

// simEvent: a message received during the simulation.
type simEvent struct {
	at  time.Time
	msg Message
}

// countWithin counts the messages of key on ch in (at-24 h, at].
func countWithin(evs []simEvent, key, ch string, at time.Time) int {
	n := 0
	for _, e := range evs {
		if e.msg.Key == key && e.msg.Channel == ch && e.at.After(at.Add(-24*time.Hour)) && !e.at.After(at) {
			n++
		}
	}
	return n
}

// presence draws a pattern: periodic (period 1 to 30, present 10 to 90%)
// or random (10 to 90%).
func presence(rng *rand.Rand) func(i int) bool {
	frac := 0.1 + 0.8*rng.Float64()
	if rng.IntN(2) == 0 {
		period := 1 + rng.IntN(30)
		on := max(1, int(frac*float64(period)+0.5))
		phase := rng.IntN(period)
		return func(i int) bool { return (i+phase)%period < on }
	}
	return func(int) bool { return rng.Float64() < frac }
}

var stages = []string{Stage14Days, Stage3Days, StageExpired, StageUnreadable}

// TestPlan_Property_BoundedPerDay: random patterns over 3 days, two
// channels, sends sometimes failing: never more than MaxPerDay messages per
// key and per channel over 24 h sliding.
func TestPlan_Property_BoundedPerDay(t *testing.T) {
	for seed := uint64(1); seed <= 300; seed++ {
		rng := rand.New(rand.NewPCG(seed, 7))
		svc, cert := presence(rng), presence(rng)
		failRate := []float64{0, 0.2}[rng.IntN(2)]
		stage := stages[rng.IntN(len(stages))]
		st := State{}
		var evs []simEvent
		for i := 0; i < 3*288; i++ {
			now := t0.Add(time.Duration(i) * 5 * time.Minute)
			var found []Problem
			if svc(i) {
				found = append(found, svcProblem())
			}
			if rng.Float64() < 0.2 {
				stage = stages[rng.IntN(len(stages))]
			}
			if cert(i) {
				found = append(found, certProblem(stage))
			}
			next, msgs := Plan(st, found, twoChannels, testHost, now)
			var delivered []Message
			for _, m := range msgs {
				if rng.Float64() >= failRate {
					delivered = append(delivered, m)
					evs = append(evs, simEvent{now, m})
				}
			}
			st = Record(next, delivered, now)
		}
		for _, e := range evs {
			if n := countWithin(evs, e.msg.Key, e.msg.Channel, e.at); n > MaxPerDay {
				t.Fatalf("seed %d: %d messages %s on %s in 24 h", seed, n, e.msg.Key, e.msg.Channel)
			}
		}
	}
}

// TestPlan_Property_AppearAndResolve: after a random pattern, the problem
// disappears for good (26 h) then comes back and stays. Each channel told
// receives "resolved" within 25 h; on return, "problem" goes out from the
// first check, unless the cap is already reached.
func TestPlan_Property_AppearAndResolve(t *testing.T) {
	for seed := uint64(1); seed <= 300; seed++ {
		rng := rand.New(rand.NewPCG(seed, 11))
		pat := presence(rng)
		prefix := rng.IntN(2 * 288)
		st := State{}
		var evs []simEvent
		open := map[string]bool{}
		var lastSeen time.Time
		step := func(i int, present bool) []Message {
			now := t0.Add(time.Duration(i) * 5 * time.Minute)
			var found []Problem
			if present {
				found = []Problem{svcProblem()}
				lastSeen = now
			}
			next, msgs := Plan(st, found, twoChannels, testHost, now)
			st = Record(next, msgs, now)
			for _, m := range msgs {
				evs = append(evs, simEvent{now, m})
				open[m.Channel] = m.Kind != "resolved"
			}
			return msgs
		}
		i := 0
		for ; i < prefix; i++ {
			step(i, pat(i))
		}
		end := i + 26*12
		for ; i < end; i++ {
			step(i, false)
		}
		for _, ch := range twoChannels {
			if open[ch] {
				t.Fatalf("seed %d: %s never resolved (last seen %s)", seed, ch, lastSeen)
			}
		}
		for _, e := range evs {
			if e.msg.Kind == "resolved" && e.at.Sub(lastSeen) > 25*time.Hour {
				t.Fatalf("seed %d: resolved %s after the last pass", seed, e.at.Sub(lastSeen))
			}
		}
		now := t0.Add(time.Duration(i) * 5 * time.Minute)
		before := map[string]int{}
		for _, ch := range twoChannels {
			before[ch] = countWithin(evs, svcProblem().Key, ch, now.Add(-time.Nanosecond))
		}
		got := map[string]bool{}
		for _, m := range step(i, true) {
			if m.Kind == "problem" {
				got[m.Channel] = true
			}
		}
		for _, ch := range twoChannels {
			if !got[ch] && before[ch] < MaxPerDay {
				t.Fatalf("seed %d: no \"problem\" on %s on return (%d sends in 24 h)", seed, ch, before[ch])
			}
		}
	}
}

func diskStage(stage string) Problem {
	p := Problem{Key: "disk", Title: "Disk", Detail: "15% free on /var/lib: the disk is filling up",
		Fix: "Free some space.", Stage: stage}
	if stage == StageDiskFull {
		p.Detail, p.Repeat = "8% free on /var/lib (more than 10% needed)", RemindEvery
	}
	return p
}

// 80 % -> 90 % -> 80 % -> below 80 %: one message at 80, a new one at
// 90, reminders while at 90, none back at 80, resolved below 80.
func TestPlan_DiskLevels(t *testing.T) {
	st, msgs := check(State{}, []Problem{diskStage(StageDiskFilling)}, twoChannels, t0)
	assert.Equal(t, []string{"telegram:problem", "discord:problem"}, kinds(msgs))
	assert.Contains(t, msgs[0].Text, "filling up")

	at := t0.Add(25 * time.Hour)
	st, msgs = check(st, []Problem{diskStage(StageDiskFilling)}, twoChannels, at)
	assert.Empty(t, msgs, "80 %: never reminded")

	at = at.Add(time.Hour)
	st, msgs = check(st, []Problem{diskStage(StageDiskFull)}, twoChannels, at)
	assert.Equal(t, []string{"telegram:problem", "discord:problem"}, kinds(msgs), "80 -> 90: a new problem")
	assert.Contains(t, msgs[0].Text, "more than 10% needed")

	at = at.Add(time.Hour)
	st, msgs = check(st, []Problem{diskStage(StageDiskFull)}, twoChannels, at)
	assert.Empty(t, msgs)

	at = at.Add(24 * time.Hour)
	st, msgs = check(st, []Problem{diskStage(StageDiskFull)}, twoChannels, at)
	assert.Equal(t, []string{"telegram:reminder", "discord:reminder"}, kinds(msgs), "90 %: reminded daily")

	for i := 1; i <= 30; i++ { // back to 80 %, for more than a day
		st, msgs = check(st, []Problem{diskStage(StageDiskFilling)}, twoChannels, at.Add(time.Duration(i)*time.Hour))
		assert.Empty(t, msgs, "back to 80 %%: nothing (hour %d)", i)
	}
	at = at.Add(30 * time.Hour)
	assert.Equal(t, t0, st.Entries["disk"].Since, "same episode from the start")

	var all []Message
	for i := 1; i <= ResolveAfter; i++ {
		st, msgs = check(st, nil, twoChannels, at.Add(time.Duration(i)*5*time.Minute))
		all = append(all, msgs...)
	}
	assert.Equal(t, []string{"telegram:resolved", "discord:resolved"}, kinds(all), "below 80 %: resolved")
}
