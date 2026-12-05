package status

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/basalith/basalith/internal/store"
)

// Thresholds of the database judge (spec § 6.3 and 6.7). topPerTranche and trancheLen
// are in statements.go.
const (
	// slowFactor: the database is slow beyond slowFactor times its baseline...
	slowFactor = 3
	// alertFactor: ...and goes to alert beyond alertFactor times.
	alertFactor = 10
	// slowFloorMs: below this average time, a database is never slow (a database at
	// rest going from 1 to 4 ms is not slow).
	slowFloorMs = 50
	// minWindowCalls: minimum calls of a window to judge its speed.
	minWindowCalls = 100
	// speedWindow: judged window, and size of the baseline windows.
	speedWindow = 15 * time.Minute
	// minHistory: minimum history since the first sample of the database.
	minHistory = 24 * time.Hour
	// minWindows: minimum active enough windows in the baseline.
	minWindows = 20
	// mainShare: beyond this share of the database's time, a query is
	// the most likely cause of a slowdown.
	mainShare = 0.5
	// lockAttentionAfter: a query blocked for longer puts the
	// database in attention.
	lockAttentionAfter = 10 * time.Second
	// baselineTTL: lifetime of the cached baseline.
	baselineTTL = 10 * time.Minute
	// baselineSpan: period of the baseline.
	baselineSpan = 7 * 24 * time.Hour
	// alertRatio: share of the maximum connections from which a database
	// is in alert (rule of the project list, kept as is).
	alertRatio = 0.8
	// backupMaxAge: age of the last backup beyond which the database goes
	// to attention.
	backupMaxAge = 26 * time.Hour
	// minuteGap: a larger gap between two sampled minutes interrupts
	// a slowdown.
	minuteGap = 90 * time.Second
)

// BaseSignals: what the service reads to judge a database.
type BaseSignals struct {
	Window        store.BaseWindow // last 15 minutes
	Baseline      store.Baseline
	HaveBaseline  bool
	SpeedUnknown  bool       // window or baseline unreadable: speed not measured
	Since         *time.Time // start of the slowdown (Slowdown), nil if not slow
	TopShare      *float64   // share of the heaviest query since Since
	TopQuery      string
	TopQueryID    int64  // its queryid
	Errors        int    // Postgres errors of the database, last hour
	TopError      string // their most frequent message
	ErrorsUnknown bool   // error count unreadable
	LocksKnown    bool   // present moment read
	// Blocked: queries waiting for a lock; BlockedOver10s: those
	// waiting for more than lockAttentionAfter; OldestBlockedSeconds: the
	// longest wait.
	Blocked, BlockedOver10s int
	OldestBlockedSeconds    float64
	SampledAt               *time.Time // Window.Last
}

// ServerLoad: server load, shared by all databases.
type ServerLoad struct {
	CPU, Mem, Disk *float64
}

// ServerSignals: the server's part in judging a database.
type ServerSignals struct {
	Reasons       []Reason // cpu, memory, disk codes from Judge; stale if the sample is stopped
	Load          ServerLoad
	PoolerWaiting int
	Unknown       bool       // server sample unreadable
	StaleSince    *time.Time // last sample, if stale
	NoSample      bool       // no sample kept
}

// BaseInput: everything JudgeBase assesses.
type BaseInput struct {
	BaseSignals
	Server                            ServerSignals
	Now                               time.Time
	Connections, MaxConnections       int
	BackupsEnabled, BackupsUnreadable bool
	LastBackup, FirstSeen             *time.Time
}

// Slow: the database is slow since Since.
type Slow struct {
	Since      time.Time `json:"since"`
	MeanMs     float64   `json:"meanMs"`
	BaselineMs float64   `json:"baselineMs"`
}

// Cause: a possible cause of a database's state, with its evidence.
type Cause struct {
	Code     string `json:"code"` // slow, locks, connections, errors, server, backup
	Level    Level  `json:"level"`
	Title    string `json:"title"`
	Evidence string `json:"evidence"`
	Main     bool   `json:"main"`
	Query    string `json:"query,omitempty"`
	// QueryID: queryid of Query, as a string (a bigint exceeds 2^53 in JavaScript).
	QueryID int64    `json:"queryId,string,omitempty"`
	Share   *float64 `json:"share,omitempty"`
}

// BaseVerdict: the assessment of a database.
type BaseVerdict struct {
	Level        Level
	Slow         *Slow
	HistoryShort bool
	Causes       []Cause // ranked, the most likely first
	Likely       string  // continuation of "Most likely cause:", "" if ok
	Reason       string  // one line for the project list, "" if ok
	// ReasonCode: code of the cause that gave Reason (slow, locks,
	// connections, errors, server, backup, backup-unreadable), "" if ok.
	ReasonCode string
}

// causeOrder: order of the causes at equal level (spec § 6.2).
var causeOrder = map[string]int{"slow": 0, "locks": 1, "connections": 2, "errors": 3, "server": 4, "backup": 5, "backup-unreadable": 6}

// reasonOrder: cause that gives the reason of a row of the project
// list, among those at the database's level. Connections, backups, then
// errors: the order of the earlier rules, kept.
var reasonOrder = []string{"slow", "connections", "backup", "backup-unreadable", "errors", "locks", "server"}

// judgedSpeed says whether the database's speed can be judged: known
// baseline, enough history and windows.
func judgedSpeed(sig BaseSignals, now time.Time) bool {
	return sig.HaveBaseline && now.Sub(sig.Baseline.FirstAt) >= minHistory && sig.Baseline.Windows >= minWindows
}

// slowLevel: speed level of the window (ok if it is not slow) and
// its average time. The speed must be judgeable (judgedSpeed).
func slowLevel(w store.BaseWindow, medianMs float64) (Level, float64) {
	if w.Calls <= 0 {
		return LevelOK, 0
	}
	mean := w.ExecMs / float64(w.Calls)
	if w.Calls < minWindowCalls || mean <= slowFloorMs || mean <= slowFactor*medianMs {
		return LevelOK, mean
	}
	if mean > alertFactor*medianMs {
		return LevelAlert, mean
	}
	return LevelAttention, mean
}

// JudgeBase assesses a database: speed, locks, connections, errors,
// server and backups, each one a cause; the level is the highest of the
// causes.
func JudgeBase(in BaseInput) BaseVerdict {
	v := BaseVerdict{Level: LevelOK}
	var causes []Cause
	add := func(c Cause) {
		causes = append(causes, c)
		if rank(c.Level) > rank(v.Level) {
			v.Level = c.Level
		}
	}

	// Speed.
	slow := Cause{Code: "slow", Level: LevelOK, Title: "Slow queries"}
	slowNow := false
	switch {
	case in.SpeedUnknown:
		slow.Evidence = "Speed not measured."
	case !judgedSpeed(in.BaseSignals, in.Now):
		v.HistoryShort = true
		slow.Evidence = "History too short to judge the speed."
	default:
		med := in.Baseline.MedianMs
		l, mean := slowLevel(in.Window, med)
		switch {
		case l != LevelOK:
			slowNow = true
			slow.Level = l
			// Unknown start: at least the judged window.
			since := in.Now.Add(-speedWindow)
			if in.Since != nil {
				since = *in.Since
			}
			v.Slow = &Slow{Since: since, MeanMs: mean, BaselineMs: med}
			slow.Evidence = fmt.Sprintf("Average time %s instead of %s.", fmtMs(mean), fmtMs(med))
			if in.TopShare != nil {
				share := *in.TopShare
				slow.Evidence += fmt.Sprintf(" A single query takes %s%% of the time.", pct(share*100))
				slow.Query, slow.QueryID, slow.Share = in.TopQuery, in.TopQueryID, &share
			}
		case in.Window.Calls == 0:
			slow.Evidence = fmt.Sprintf("No query in 15 min, usually %s.", fmtMs(med))
		default:
			slow.Evidence = fmt.Sprintf("Average time %s over 15 min, usually %s.", fmtMs(mean), fmtMs(med))
		}
	}
	add(slow)

	// Locks: only the present moment.
	locks := Cause{Code: "locks", Level: LevelOK, Title: "Locks"}
	switch {
	case !in.LocksKnown:
		locks.Evidence = "Could not be read."
	case in.Blocked == 0:
		locks.Evidence = "No query is waiting for a lock."
	default:
		what := "query blocked"
		if in.Blocked > 1 {
			what = "queries blocked"
		}
		locks.Evidence = fmt.Sprintf("%d %s by a lock, the oldest for %.0f s.", in.Blocked, what, math.Floor(in.OldestBlockedSeconds))
		if in.BlockedOver10s >= 1 {
			locks.Level = LevelAttention
		}
	}
	add(locks)

	// Connections.
	conns := Cause{Code: "connections", Level: LevelOK, Title: "Connections"}
	of := fmt.Sprintf("%d out of %d", in.Connections, in.MaxConnections)
	if in.MaxConnections <= 0 {
		of = fmt.Sprintf("%d connections", in.Connections)
	}
	switch in.Server.PoolerWaiting {
	case 0:
		conns.Evidence = of + ", no client waiting at the pooler."
	case 1:
		conns.Evidence = of + ", 1 client waiting at the pooler."
	default:
		conns.Evidence = fmt.Sprintf("%s, %d clients waiting at the pooler.", of, in.Server.PoolerWaiting)
	}
	connsAlert := in.MaxConnections > 0 && float64(in.Connections) >= alertRatio*float64(in.MaxConnections)
	if connsAlert {
		conns.Level = LevelAlert
	}
	add(conns)

	// Postgres errors of the database over the past hour.
	errs := Cause{Code: "errors", Level: LevelOK, Title: "Errors", Evidence: "None in the past hour."}
	switch {
	case in.ErrorsUnknown:
		errs.Evidence = "Could not be read."
	case in.Errors >= 1:
		errs.Level = LevelAttention
		errs.Evidence = fmt.Sprintf("%d in the past hour.", in.Errors)
		if in.TopError != "" {
			errs.Evidence = fmt.Sprintf("%d in the past hour, mostly \"%s\".", in.Errors, in.TopError)
		}
	}
	add(errs)

	// Server: shared with the other databases. A stopped sample (or no
	// sample kept) only counts for a database that has a history: a
	// brand-new database has never been measured.
	srv := Cause{Code: "server", Level: LevelOK, Title: "Server"}
	history := in.HaveBaseline || in.FirstSeen != nil
	reasons := make([]Reason, 0, len(in.Server.Reasons))
	for _, r := range in.Server.Reasons {
		if r.Code != "stale" || history {
			reasons = append(reasons, r)
		}
	}
	switch {
	case in.Server.Unknown:
		srv.Evidence = "Could not be read."
	case in.Server.NoSample && history:
		srv.Level, srv.Evidence = LevelAttention, "Measurement stopped."
	case len(reasons) > 0:
		msgs := make([]string, 0, len(reasons))
		for _, r := range reasons {
			msgs = append(msgs, r.Message)
			if rank(r.Level) > rank(srv.Level) {
				srv.Level = r.Level
			}
		}
		srv.Evidence = strings.Join(msgs, " ")
	default:
		srv.Evidence = loadEvidence(in.Server.Load)
	}
	add(srv)

	// Backups: shown only when they are a problem.
	if code, msg := backupProblem(in); msg != "" {
		add(Cause{Code: code, Level: LevelAttention, Title: "Backups", Evidence: msg})
	}

	sort.SliceStable(causes, func(i, j int) bool {
		if ri, rj := rank(causes[i].Level), rank(causes[j].Level); ri != rj {
			return ri > rj
		}
		return causeOrder[causes[i].Code] < causeOrder[causes[j].Code]
	})
	dominant := slowNow && in.TopShare != nil && *in.TopShare > mainShare
	if dominant && causes[0].Code != "slow" {
		for i, c := range causes {
			if c.Code == "slow" {
				copy(causes[1:i+1], causes[:i])
				causes[0] = c
				break
			}
		}
	}
	causes[0].Main = causes[0].Level != LevelOK
	v.Causes = causes

	if v.Level == LevelOK {
		return v
	}
	if dominant && causes[0].Code == "slow" {
		v.Likely = fmt.Sprintf("a query that takes %s%% of the database's time.", pct(*in.TopShare*100))
	} else {
		v.Likely = causes[0].Evidence
	}

	byCode := map[string]Cause{}
	for _, c := range causes {
		byCode[c.Code] = c
	}
	for _, code := range reasonOrder {
		c, ok := byCode[code]
		if !ok || c.Level != v.Level {
			continue
		}
		switch code {
		case "slow":
			v.Reason = fmt.Sprintf("Slow for %s: %s instead of %s.",
				staleFor(in.Now.Sub(v.Slow.Since)), fmtMs(v.Slow.MeanMs), fmtMs(v.Slow.BaselineMs))
		case "connections":
			v.Reason = fmt.Sprintf("%d connections out of %d: the database is close to the limit.", in.Connections, in.MaxConnections)
		case "errors":
			if in.Errors == 1 {
				v.Reason = "1 Postgres error in the past hour."
			} else {
				v.Reason = fmt.Sprintf("%d Postgres errors in the past hour.", in.Errors)
			}
		default:
			v.Reason = c.Evidence
		}
		if v.Reason != "" {
			v.ReasonCode = code
		}
		break
	}
	return v
}

// backupProblem returns the cause code and text of the backup problem, ""
// if there is none: "backup-unreadable" when backups cannot be read,
// "backup" when the last one is too old. Without a backup, the age of the
// database comes from its first sample.
func backupProblem(in BaseInput) (code, msg string) {
	if !in.BackupsEnabled {
		return "", ""
	}
	if in.BackupsUnreadable {
		return "backup-unreadable", "Backups unreadable."
	}
	stale := false
	switch {
	case in.LastBackup != nil:
		stale = in.Now.Sub(*in.LastBackup) > backupMaxAge
	case in.FirstSeen != nil:
		stale = in.Now.Sub(*in.FirstSeen) > backupMaxAge
	}
	if stale {
		return "backup", "No backup for more than 26 h."
	}
	return "", ""
}

// loadEvidence: "CPU a%, memory b%, disk c%.", missing values omitted.
func loadEvidence(l ServerLoad) string {
	var parts []string
	if l.CPU != nil {
		parts = append(parts, fmt.Sprintf("CPU %s%%", pct(*l.CPU)))
	}
	if l.Mem != nil {
		parts = append(parts, fmt.Sprintf("memory %s%%", pct(*l.Mem)))
	}
	if l.Disk != nil {
		parts = append(parts, fmt.Sprintf("disk %s%%", pct(*l.Disk)))
	}
	if len(parts) == 0 {
		return "No recent measurement."
	}
	return strings.Join(parts, ", ") + "."
}

// fmtMs: "4 ms", "310 ms", "1.2 s"; one decimal below 1 ms ("0.4 ms").
func fmtMs(ms float64) string {
	switch {
	case ms < 0.95:
		return fmt.Sprintf("%.1f ms", ms)
	case math.Round(ms) < 1000:
		return fmt.Sprintf("%.0f ms", math.Round(ms))
	}
	return fmt.Sprintf("%.1f s", ms/1000)
}

// Slowdown walks up the minutes (from the oldest to the most recent) from
// the most recent: a minute with calls and an average time above
// max(slowFactor × baselineMs, slowFloorMs) extends the run; a minute
// with no calls is skipped; a minute with calls below the threshold, or a gap of
// more than 90 s between two rows, stops it. ok is false if the most recent
// minute with calls is below the threshold (or if there are none). since is the
// start of the slice of the last kept minute (At − 1 min).
func Slowdown(minutes []store.BaseTime, baselineMs float64) (since time.Time, ok bool) {
	limit := math.Max(slowFactor*baselineMs, slowFloorMs)
	for i := len(minutes) - 1; i >= 0; i-- {
		m := minutes[i]
		if i < len(minutes)-1 && minutes[i+1].At.Sub(m.At) > minuteGap {
			break
		}
		if m.Calls <= 0 {
			continue
		}
		if m.ExecMs/float64(m.Calls) <= limit {
			break
		}
		since, ok = m.At.Add(-time.Minute), true
	}
	return since, ok
}
