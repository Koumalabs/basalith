package status

import (
	"fmt"
	"math"
	"time"

	"github.com/basalith/basalith/internal/store"
)

// Level: severity of a verdict.
type Level string

const (
	LevelOK        Level = "ok"
	LevelAttention Level = "warning"
	LevelAlert     Level = "alert"
)

// Reason is a reason for the verdict.
type Reason struct {
	Code    string `json:"code"`
	Level   Level  `json:"level"`
	Message string `json:"message"`
}

// Verdict is the overall assessment of the server state.
type Verdict struct {
	Level     Level      `json:"level"`
	Reasons   []Reason   `json:"reasons"`
	SampledAt *time.Time `json:"sampledAt"`
}

const (
	staleAfter    = 3 * time.Minute
	minErrorCount = 20
	// minRateTotal: below this volume (errors + successful calls in 15 min), a
	// rate means nothing; only the number of errors is given.
	minRateTotal = 200
	waitingRun   = 5
)

func rank(l Level) int {
	switch l {
	case LevelAlert:
		return 2
	case LevelAttention:
		return 1
	}
	return 0
}

func pct(v float64) string { return fmt.Sprintf("%.0f", math.Round(v)) }

// staleFor: time elapsed in minutes, then in hours beyond 120 min.
func staleFor(d time.Duration) string {
	if d > 120*time.Minute {
		return fmt.Sprintf("%d h", int(d.Hours()))
	}
	return fmt.Sprintf("%d min", int(d.Minutes()))
}

// Judge assesses the state: last is the last sample (nil: none), recent the
// 1-minute slices of the last 15 minutes. A stale sample alone gives an
// alert: the other values no longer say anything about the current state.
func Judge(now time.Time, last *store.Sample, recent []store.Bucket) Verdict {
	v := Verdict{Level: LevelOK, Reasons: []Reason{}}
	add := func(code string, l Level, msg string) {
		v.Reasons = append(v.Reasons, Reason{Code: code, Level: l, Message: msg})
		if rank(l) > rank(v.Level) {
			v.Level = l
		}
	}
	if last == nil {
		add("stale", LevelAlert, "No measurement yet: the console is not measuring the server yet. Wait a minute; if nothing shows up, check \"basalith doctor\" and the console log.")
		return v
	}
	at := last.At
	v.SampledAt = &at
	if age := now.Sub(last.At); age > staleAfter {
		add("stale", LevelAlert, fmt.Sprintf("Measurement stopped %s ago: the console is no longer measuring the server. Check \"basalith doctor\" and the console log.", staleFor(age)))
		return v
	}

	var sum float64
	var n int
	for _, b := range recent {
		if b.CPUPercent != nil {
			sum += *b.CPUPercent
			n++
		}
	}
	if n > 0 {
		avg := math.Round(sum / float64(n)) // the level follows the displayed value
		if l := level(avg, 80, 95); l != LevelOK {
			add("cpu", l, fmt.Sprintf("CPU at %s%% on average over 15 min. Check the slow queries below.", pct(avg)))
		}
	}
	if last.MemPercent != nil {
		if l := level(math.Round(*last.MemPercent), 85, 95); l != LevelOK {
			add("memory", l, fmt.Sprintf("Memory used at %s%%. Running out of memory can stop Postgres.", pct(*last.MemPercent)))
		}
	}
	if last.DiskPercent != nil {
		if l := level(math.Round(*last.DiskPercent), 80, 90); l != LevelOK {
			add("disk", l, fmt.Sprintf("Disk %s%% full. Delete old backups or grow the disk before it fills up.", pct(*last.DiskPercent)))
		}
	}
	if last.MaxConnections > 0 && last.Connections*100 >= last.MaxConnections*80 {
		add("connections", LevelAttention, fmt.Sprintf("%d connections out of %d: you are getting close to the limit. Route your applications through the pooler.", last.Connections, last.MaxConnections))
	}

	// Only Postgres errors count: pooler ones are mostly
	// refused connections, not failed queries. A failed statement
	// does not enter pg_stat_statements: rate = errors ÷ (errors + successful
	// calls), never more than 100%. A slice with no measured throughput (first
	// sample, counter reset) counts on neither side.
	var errs int
	var ok float64
	for _, b := range recent {
		if b.QueriesPerSec == nil {
			continue
		}
		errs += b.PgErrors
		ok += *b.QueriesPerSec * bucketSeconds
	}
	total := float64(errs) + ok
	switch {
	case errs < minErrorCount:
	case total < minRateTotal:
		add("errors", LevelAttention, fmt.Sprintf("%d failed queries in the last 15 min, out of too few queries for a rate. Check the recent errors.", errs))
	default:
		rate := float64(errs) / total * 100
		if rate < 10 {
			rate = math.Round(rate*10) / 10 // one decimal below 10%
		} else {
			rate = math.Round(rate)
		}
		if l := level(rate, 1, 5); l != LevelOK {
			s := pct(rate)
			if rate < 10 {
				s = fmt.Sprintf("%.1f", rate)
			}
			add("errors", l, fmt.Sprintf("%s%% of queries fail over the last 15 min. Check the recent errors.", s))
		}
	}

	// An eviction removes queries from pg_stat_statements: what they
	// cost is no longer counted in the throughput or in the slow queries.
	var evicted int64
	for _, b := range recent {
		evicted += b.StatementsEvicted
	}
	if evicted > 0 {
		add("evicted", LevelAlert, "Queries were removed from pg_stat_statements: throughput and slow queries are underestimated.")
	}

	if len(recent) >= waitingRun {
		tail := recent[len(recent)-waitingRun:]
		run := true
		for i, b := range tail {
			if b.PoolerWaiting == nil || *b.PoolerWaiting <= 0 {
				run = false
			}
			if i > 0 && b.Start.Sub(tail[i-1].Start) > 90*time.Second {
				run = false // a gap in the samples: no run
			}
		}
		if run {
			add("waiting", LevelAttention, "Clients have been waiting for a pooler connection for 5 min: the pool size is too small for the load.")
		}
	}
	return v
}

// level: attention from warn, alert from alert.
func level(v, warn, alert float64) Level {
	switch {
	case v >= alert:
		return LevelAlert
	case v >= warn:
		return LevelAttention
	}
	return LevelOK
}

const bucketSeconds = 60.0
