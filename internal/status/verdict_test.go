package status

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/store"
)

var t0 = time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)

func fp(v float64) *float64 { return &v }
func ip(v int) *int         { return &v }

func freshSample() *store.Sample {
	return &store.Sample{At: t0.Add(-30 * time.Second), CPUPercent: fp(10), MemPercent: fp(40), DiskPercent: fp(50),
		Connections: 10, MaxConnections: 100}
}

// buckets: n 1-minute slices ending at t0.
func buckets(n int, f func(i int, b *store.Bucket)) []store.Bucket {
	out := make([]store.Bucket, n)
	for i := range out {
		out[i] = store.Bucket{Start: t0.Add(time.Duration(i-n) * time.Minute), CPUPercent: fp(10), QueriesPerSec: fp(10)}
		if f != nil {
			f(i, &out[i])
		}
	}
	return out
}

func only(t *testing.T, v Verdict, code string, lvl Level, msg string) {
	t.Helper()
	require.Len(t, v.Reasons, 1, "%+v", v.Reasons)
	require.Equal(t, Reason{Code: code, Level: lvl, Message: msg}, v.Reasons[0])
	require.Equal(t, lvl, v.Level)
}

func TestJudge_OK(t *testing.T) {
	v := Judge(t0, freshSample(), buckets(15, nil))
	require.Equal(t, LevelOK, v.Level)
	require.NotNil(t, v.Reasons)
	require.Empty(t, v.Reasons)
	require.Equal(t, freshSample().At, *v.SampledAt)
}

func TestJudge_Stale(t *testing.T) {
	v := Judge(t0, nil, nil)
	require.Nil(t, v.SampledAt)
	only(t, v, "stale", LevelAlert, "No measurement yet: the console is not measuring the server yet. Wait a minute; if nothing shows up, check \"basalith doctor\" and the console log.")
}

func TestJudge_StaleDurations(t *testing.T) {
	for age, want := range map[time.Duration]string{4 * time.Minute: "4 min", 125 * time.Minute: "2 h", 3 * time.Hour: "3 h"} {
		s := freshSample()
		s.At = t0.Add(-age)
		v := Judge(t0, s, nil)
		only(t, v, "stale", LevelAlert, fmt.Sprintf("Measurement stopped %s ago: the console is no longer measuring the server. Check \"basalith doctor\" and the console log.", want))
	}
	s := freshSample()
	s.At = t0.Add(-3 * time.Minute) // exactly 3 min: not stale
	require.Equal(t, LevelOK, Judge(t0, s, nil).Level)
}

func TestVerdict_StaleSamples(t *testing.T) {
	s := freshSample()
	s.At = t0.Add(-10 * time.Minute)
	s.MemPercent, s.DiskPercent = fp(99), fp(99)
	s.Connections = 99
	v := Judge(t0, s, buckets(15, func(_ int, b *store.Bucket) { b.CPUPercent = fp(99) }))
	only(t, v, "stale", LevelAlert, "Measurement stopped 10 min ago: the console is no longer measuring the server. Check \"basalith doctor\" and the console log.")
	require.Equal(t, s.At, *v.SampledAt)
}

func TestJudge_CPU(t *testing.T) {
	cpu := func(x float64) []store.Bucket {
		return buckets(15, func(_ int, b *store.Bucket) { b.CPUPercent = fp(x) })
	}
	require.Empty(t, Judge(t0, freshSample(), cpu(79.4)).Reasons)
	only(t, Judge(t0, freshSample(), cpu(80)), "cpu", LevelAttention, "CPU at 80% on average over 15 min. Check the slow queries below.")
	only(t, Judge(t0, freshSample(), cpu(94.4)), "cpu", LevelAttention, "CPU at 94% on average over 15 min. Check the slow queries below.")
	// level decided on the displayed value: "95%" is always an alert
	only(t, Judge(t0, freshSample(), cpu(94.9)), "cpu", LevelAlert, "CPU at 95% on average over 15 min. Check the slow queries below.")
	only(t, Judge(t0, freshSample(), cpu(95)), "cpu", LevelAlert, "CPU at 95% on average over 15 min. Check the slow queries below.")
	// an isolated spike is not enough: it is the average
	spike := buckets(15, func(i int, b *store.Bucket) {
		if i == 0 {
			b.CPUPercent = fp(100)
		}
	})
	require.Empty(t, Judge(t0, freshSample(), spike).Reasons)
}

func TestJudge_Memory(t *testing.T) {
	m := func(x float64) *store.Sample { s := freshSample(); s.MemPercent = fp(x); return s }
	require.Empty(t, Judge(t0, m(84.4), nil).Reasons)
	only(t, Judge(t0, m(85), nil), "memory", LevelAttention, "Memory used at 85%. Running out of memory can stop Postgres.")
	only(t, Judge(t0, m(95), nil), "memory", LevelAlert, "Memory used at 95%. Running out of memory can stop Postgres.")
}

func TestJudge_Disk(t *testing.T) {
	d := func(x float64) *store.Sample { s := freshSample(); s.DiskPercent = fp(x); return s }
	require.Empty(t, Judge(t0, d(79.4), nil).Reasons)
	only(t, Judge(t0, d(80), nil), "disk", LevelAttention, "Disk 80% full. Delete old backups or grow the disk before it fills up.")
	only(t, Judge(t0, d(90), nil), "disk", LevelAlert, "Disk 90% full. Delete old backups or grow the disk before it fills up.")
}

func TestJudge_Connections(t *testing.T) {
	c := func(n int) *store.Sample { s := freshSample(); s.Connections = n; return s }
	require.Empty(t, Judge(t0, c(79), nil).Reasons)
	only(t, Judge(t0, c(80), nil), "connections", LevelAttention, "80 connections out of 100: you are getting close to the limit. Route your applications through the pooler.")
	only(t, Judge(t0, c(100), nil), "connections", LevelAttention, "100 connections out of 100: you are getting close to the limit. Route your applications through the pooler.")
}

func TestJudge_Errors(t *testing.T) {
	// 15 slices of 600 successful calls (10/s x 60 s) = 9000 calls; n errors
	// in total. Rate = errors / (errors + successful calls): a failed
	// statement does not enter pg_stat_statements.
	e := func(n int) []store.Bucket {
		return buckets(15, func(i int, b *store.Bucket) {
			if i == 0 {
				b.PgErrors = n
			}
		})
	}
	require.Empty(t, Judge(t0, freshSample(), e(19)).Reasons)
	// 90 / 9090 = 0.99% shows as "1.0%": attention
	only(t, Judge(t0, freshSample(), e(90)), "errors", LevelAttention, "1.0% of queries fail over the last 15 min. Check the recent errors.")
	// 468 / 9468 = 4.94%: attention; 469 / 9469 = 4.95% shows as "5.0%": alert
	only(t, Judge(t0, freshSample(), e(468)), "errors", LevelAttention, "4.9% of queries fail over the last 15 min. Check the recent errors.")
	only(t, Judge(t0, freshSample(), e(469)), "errors", LevelAlert, "5.0% of queries fail over the last 15 min. Check the recent errors.")
	// Switch to an integer: 994 / 9994 = 9.946% "9.9%"; 995 / 9995 = 9.955% "10%"
	only(t, Judge(t0, freshSample(), e(994)), "errors", LevelAlert, "9.9% of queries fail over the last 15 min. Check the recent errors.")
	only(t, Judge(t0, freshSample(), e(995)), "errors", LevelAlert, "10% of queries fail over the last 15 min. Check the recent errors.")
	only(t, Judge(t0, freshSample(), e(2250)), "errors", LevelAlert, "20% of queries fail over the last 15 min. Check the recent errors.")
	// under 1%: nothing, even above 20 errors
	require.Empty(t, Judge(t0, freshSample(), e(85)).Reasons)
	// 19 errors on very few queries: under the floor of 20
	few := buckets(15, func(i int, b *store.Bucket) {
		b.QueriesPerSec = fp(0.01)
		if i == 0 {
			b.PgErrors = 19
		}
	})
	require.Empty(t, Judge(t0, freshSample(), few).Reasons)
}

// Real sample from the VM: 20 errors for 11 successful calls in 15 min. The rate
// never exceeds 100%.
func TestJudge_ErrorRateNeverAbove100(t *testing.T) {
	one := func(errs int, qps *float64) []store.Bucket {
		return buckets(15, func(i int, b *store.Bucket) {
			b.QueriesPerSec = fp(0)
			if i == 14 {
				b.PgErrors, b.QueriesPerSec = errs, qps
			}
		})
	}
	// 20 / 31: under the volume floor, a number and not a rate.
	only(t, Judge(t0, freshSample(), one(20, fp(11.0/60))), "errors", LevelAttention, "20 failed queries in the last 15 min, out of too few queries for a rate. Check the recent errors.")
	// No successful call: 100%, no more.
	only(t, Judge(t0, freshSample(), one(200, fp(0))), "errors", LevelAlert, "100% of queries fail over the last 15 min. Check the recent errors.")
}

// Under 200 queries (errors + successful calls) in 15 min, a rate means
// nothing: 21 failed statements in the SQL editor of a server at rest are
// not "78% of queries".
func TestJudge_ErrorRateNeedsVolume(t *testing.T) {
	one := func(errs int, okCalls float64) []store.Bucket {
		return buckets(15, func(i int, b *store.Bucket) {
			b.QueriesPerSec = fp(0)
			if i == 14 {
				b.PgErrors, b.QueriesPerSec = errs, fp(okCalls/60)
			}
		})
	}
	// 21 errors, 6 successful: attention, with a number, without "%".
	v := Judge(t0, freshSample(), one(21, 6))
	only(t, v, "errors", LevelAttention, "21 failed queries in the last 15 min, out of too few queries for a rate. Check the recent errors.")
	require.NotContains(t, v.Reasons[0].Message, "%")
	// 21 errors, 2000 successful: 21 / 2021 = 1.04%, the rate rule.
	only(t, Judge(t0, freshSample(), one(21, 2000)), "errors", LevelAttention, "1.0% of queries fail over the last 15 min. Check the recent errors.")
	// 300 errors, 100 successful: 75%, alert.
	only(t, Judge(t0, freshSample(), one(300, 100)), "errors", LevelAlert, "75% of queries fail over the last 15 min. Check the recent errors.")
	// 199 in total (20 + 179): still under the floor.
	only(t, Judge(t0, freshSample(), one(20, 179)), "errors", LevelAttention, "20 failed queries in the last 15 min, out of too few queries for a rate. Check the recent errors.")
	// 19 errors under the floor: nothing.
	require.Empty(t, Judge(t0, freshSample(), one(19, 6)).Reasons)
}

// A slice with no measured throughput (counter reset, first sample) counts
// in neither the numerator nor the denominator.
func TestJudge_ErrorsOfUnratedBucketsIgnored(t *testing.T) {
	v := Judge(t0, freshSample(), buckets(15, func(i int, b *store.Bucket) {
		b.QueriesPerSec = fp(1) // 60 calls per slice, 900 in total
		if i == 0 {
			b.PgErrors, b.QueriesPerSec = 500, nil
		}
		if i == 1 {
			b.PgErrors = 20
		}
	}))
	// 20 / (20 + 840) = 2.3% (and not 520 / ...)
	only(t, v, "errors", LevelAttention, "2.3% of queries fail over the last 15 min. Check the recent errors.")
}

func TestJudge_Waiting(t *testing.T) {
	w := func(vals ...int) []store.Bucket {
		return buckets(len(vals), func(i int, b *store.Bucket) { b.PoolerWaiting = ip(vals[i]) })
	}
	msg := "Clients have been waiting for a pooler connection for 5 min: the pool size is too small for the load."
	only(t, Judge(t0, freshSample(), w(0, 0, 1, 1, 1, 1, 1)), "waiting", LevelAttention, msg)
	require.Empty(t, Judge(t0, freshSample(), w(1, 1, 1, 1, 0)).Reasons)
	require.Empty(t, Judge(t0, freshSample(), w(1, 1, 1, 1)).Reasons)
	require.Empty(t, Judge(t0, freshSample(), w(1, 1, 0, 1, 1)).Reasons)
}

func TestJudge_WorstLevelAndOrder(t *testing.T) {
	s := freshSample()
	s.MemPercent, s.DiskPercent = fp(90), fp(95) // warning, alert
	v := Judge(t0, s, nil)
	require.Equal(t, LevelAlert, v.Level)
	require.Equal(t, []string{"memory", "disk"}, []string{v.Reasons[0].Code, v.Reasons[1].Code})
}

func TestVerdict_EvictionWarns(t *testing.T) {
	recent := buckets(15, func(i int, b *store.Bucket) {
		if i == 7 {
			b.StatementsEvicted = 3
		}
	})
	v := Judge(t0, freshSample(), recent)
	only(t, v, "evicted", LevelAlert, "Queries were removed from pg_stat_statements: throughput and slow queries are underestimated.")
	require.Empty(t, Judge(t0, freshSample(), buckets(15, nil)).Reasons)
}

// English levels of the spec ("API and console / root exchanges").
func TestLevels_English(t *testing.T) {
	require.Equal(t, Level("ok"), LevelOK)
	require.Equal(t, Level("warning"), LevelAttention)
	require.Equal(t, Level("alert"), LevelAlert)
}
