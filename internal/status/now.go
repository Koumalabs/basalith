package status

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"time"
)

const (
	// runningAfter: an active query is only "running" beyond this.
	runningAfter = 1.0 // seconds
	// nowCacheTTL: how long a read is shared between callers.
	nowCacheTTL = 2 * time.Second
	// nowReadTimeout: maximum duration of a shared read.
	nowReadTimeout = 2 * time.Second
)

// passwordStmt recognizes a statement that sets a password: Postgres
// shows its literals as sent.
var passwordStmt = regexp.MustCompile(`(?is)\b(CREATE|ALTER)\s+(ROLE|USER)\b.*\bPASSWORD\b`)

const maskedQuery = "(masked: statement that contains a password)"

// Session is a client connection seen in pg_stat_activity.
type Session struct {
	Pid          int32   `json:"pid"`
	User         string  `json:"user"`
	Application  string  `json:"application"`
	State        string  `json:"state"`
	Seconds      float64 `json:"seconds"` // since the start of the query
	StateSeconds float64 `json:"stateSeconds"`
	Query        string  `json:"query"` // cut at maxQueryBytes
}

// BlockedPair: a query waiting for a lock and the one holding it.
// WaitSeconds is the duration of the waiting query; if the blocker is outside
// the databases read, only its Pid is filled in.
type BlockedPair struct {
	Waiting     Session `json:"waiting"`
	Blocker     Session `json:"blocker"`
	WaitSeconds float64 `json:"waitSeconds"`
}

// Now is the present moment of a database.
type Now struct {
	Running []Session     `json:"running"`
	Blocked []BlockedPair `json:"blocked"`
	ReadAt  time.Time     `json:"readAt"`
}

const (
	nowDatabasesSQL = `SELECT d.datname::text FROM pg_database d
		WHERE shobj_description(d.oid, 'pg_database') = 'basalith:project'`
	// pg_blocking_pids only costs for sessions that wait for a lock.
	// left() bounds what Postgres sends; the exact cut in bytes is done afterwards.
	nowActivitySQL = `SELECT datname::text, pid, coalesce(usename, '')::text, coalesce(application_name, '')::text,
		coalesce(state, '')::text,
		coalesce(extract(epoch FROM clock_timestamp() - query_start), 0)::float8,
		coalesce(extract(epoch FROM clock_timestamp() - state_change), 0)::float8,
		left(coalesce(query, ''), 2000), coalesce(wait_event_type, '')::text,
		CASE WHEN wait_event_type = 'Lock' THEN pg_blocking_pids(pid) ELSE '{}'::int4[] END
	FROM pg_stat_activity
	WHERE backend_type = 'client backend' AND pid <> pg_backend_pid() AND datname = ANY($1)`
)

// ReadNow reads, in two queries, the present moment of all the project
// databases: the list of marked databases, then their sessions. Running: active
// for more than runningAfter, excluding those waiting for a lock. Blocked:
// one pair per (waiter, blocker). A database without a session has empty lists.
func ReadNow(ctx context.Context, q pgxQuerier, now time.Time) (map[string]Now, error) {
	dbRows, err := q.Query(ctx, nowDatabasesSQL)
	if err != nil {
		return nil, fmt.Errorf("reading project databases: %w", err)
	}
	out := map[string]Now{}
	var names []string
	for dbRows.Next() {
		var name string
		if err := dbRows.Scan(&name); err != nil {
			dbRows.Close()
			return nil, fmt.Errorf("reading project databases: %w", err)
		}
		names = append(names, name)
		out[name] = Now{Running: []Session{}, Blocked: []BlockedPair{}, ReadAt: now}
	}
	dbRows.Close()
	if err := dbRows.Err(); err != nil {
		return nil, fmt.Errorf("reading project databases: %w", err)
	}
	if len(names) == 0 {
		return out, nil
	}

	rows, err := q.Query(ctx, nowActivitySQL, names)
	if err != nil {
		return nil, fmt.Errorf("reading activity: %w", err)
	}
	defer rows.Close()
	type waiter struct {
		db       string
		sess     Session
		blockers []int32
	}
	byPid := map[int32]Session{}
	var waiters []waiter
	for rows.Next() {
		var (
			db, wait string
			s        Session
			blockers []int32
		)
		if err := rows.Scan(&db, &s.Pid, &s.User, &s.Application, &s.State, &s.Seconds, &s.StateSeconds, &s.Query, &wait, &blockers); err != nil {
			return nil, fmt.Errorf("reading activity: %w", err)
		}
		if passwordStmt.MatchString(s.Query) {
			s.Query = maskedQuery
		}
		s.Query = truncUTF8(s.Query, maxQueryBytes)
		byPid[s.Pid] = s
		n := out[db]
		switch {
		case len(blockers) > 0:
			waiters = append(waiters, waiter{db, s, blockers})
		case s.State == "active" && wait != "Lock" && s.Seconds > runningAfter:
			n.Running = append(n.Running, s)
			out[db] = n
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading activity: %w", err)
	}
	for _, w := range waiters {
		n := out[w.db]
		for _, bp := range w.blockers {
			b, ok := byPid[bp]
			if !ok {
				b = Session{Pid: bp}
			}
			n.Blocked = append(n.Blocked, BlockedPair{Waiting: w.sess, Blocker: b, WaitSeconds: w.sess.Seconds})
		}
		out[w.db] = n
	}
	for db, n := range out {
		sort.SliceStable(n.Running, func(i, j int) bool {
			if n.Running[i].Seconds != n.Running[j].Seconds {
				return n.Running[i].Seconds > n.Running[j].Seconds
			}
			return n.Running[i].Pid < n.Running[j].Pid
		})
		sort.SliceStable(n.Blocked, func(i, j int) bool {
			if n.Blocked[i].WaitSeconds != n.Blocked[j].WaitSeconds {
				return n.Blocked[i].WaitSeconds > n.Blocked[j].WaitSeconds
			}
			if n.Blocked[i].Waiting.Pid != n.Blocked[j].Waiting.Pid {
				return n.Blocked[i].Waiting.Pid < n.Blocked[j].Waiting.Pid
			}
			return n.Blocked[i].Blocker.Pid < n.Blocked[j].Blocker.Pid
		})
		out[db] = n
	}
	return out, nil
}

// nowFlight: a read in progress, shared by the callers that arrive
// while it lasts.
type nowFlight struct {
	done chan struct{}
	by   map[string]Now
	err  error
}

// Now returns the present moment of database (found false: not a project
// database). The read is shared during nowCacheTTL: only one read at
// a time, the other callers wait for its result, and each can
// give up through its own context. The read is bounded by nowReadTimeout
// and is not canceled with the first caller. An error is not kept.
func (s *Service) Now(ctx context.Context, database string) (Now, bool, error) {
	by, err := s.nowAll(ctx)
	if err != nil {
		return Now{}, false, err
	}
	n, ok := by[database]
	return cloneNow(n), ok, nil
}

// nowAll returns the present moment of all the project databases, through the
// shared cache (see Now). The returned map must not be modified.
func (s *Service) nowAll(ctx context.Context) (map[string]Now, error) {
	s.nowMu.Lock()
	now := s.now()
	if s.nowBy != nil && !now.Before(s.nowAt) && now.Sub(s.nowAt) < nowCacheTTL {
		by := s.nowBy
		s.nowMu.Unlock()
		return by, nil
	}
	f := s.nowFlight
	if f == nil {
		f = &nowFlight{done: make(chan struct{})}
		s.nowFlight = f
		go func() {
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), nowReadTimeout)
			defer cancel()
			by, err := ReadNow(rctx, s.pg, now)
			s.nowMu.Lock()
			if err == nil {
				s.nowBy, s.nowAt = by, now
			} else {
				s.nowBy = nil
			}
			s.nowFlight = nil
			f.by, f.err = by, err
			s.nowMu.Unlock()
			close(f.done)
		}()
	}
	s.nowMu.Unlock()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-f.done:
	}
	if f.err != nil {
		return nil, f.err
	}
	return f.by, nil
}

// cloneNow copies the lists: the cache shares no array with the callers.
func cloneNow(n Now) Now {
	n.Running = append([]Session{}, n.Running...)
	n.Blocked = append([]BlockedPair{}, n.Blocked...)
	return n
}
