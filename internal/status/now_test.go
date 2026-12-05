package status

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// actRow: a row of nowActivitySQL.
type actRow struct {
	db       string
	s        Session
	wait     string
	blockers []int32
}

// nowRows returns the rows of one of the two ReadNow queries.
type nowRows struct {
	pgx.Rows
	dbs []string
	act []actRow
	i   int
	n   int
}

func (r *nowRows) Next() bool { r.i++; return r.i <= r.n }
func (r *nowRows) Close()     {}
func (r *nowRows) Err() error { return nil }
func (r *nowRows) CommandTag() pgconn.CommandTag {
	return pgconn.CommandTag{}
}
func (r *nowRows) Scan(d ...any) error {
	if r.dbs != nil {
		*d[0].(*string) = r.dbs[r.i-1]
		return nil
	}
	a := r.act[r.i-1]
	*d[0].(*string) = a.db
	*d[1].(*int32) = a.s.Pid
	*d[2].(*string) = a.s.User
	*d[3].(*string) = a.s.Application
	*d[4].(*string) = a.s.State
	*d[5].(*float64) = a.s.Seconds
	*d[6].(*float64) = a.s.StateSeconds
	*d[7].(*string) = a.s.Query
	*d[8].(*string) = a.wait
	*d[9].(*[]int32) = a.blockers
	return nil
}

// fakeNowPG counts the SQL queries and serves fixed data.
type fakeNowPG struct {
	mu    sync.Mutex
	n     int
	dbs   []string
	act   []actRow
	err   error // error of the next read (consumed)
	delay time.Duration
	block bool // queries wait for their context
}

func (f *fakeNowPG) Query(ctx context.Context, sql string, _ ...any) (pgx.Rows, error) {
	f.mu.Lock()
	f.n++
	if f.block {
		f.mu.Unlock()
		<-ctx.Done() // read that never ends: only the deadline stops it
		return nil, ctx.Err()
	}
	err := f.err
	if err != nil && sql == nowDatabasesSQL {
		f.err = nil
		f.mu.Unlock()
		return nil, err
	}
	f.mu.Unlock()
	if f.delay > 0 {
		time.Sleep(f.delay)
	}
	if sql == nowDatabasesSQL {
		return &nowRows{dbs: append([]string{}, f.dbs...), n: len(f.dbs)}, nil
	}
	return &nowRows{act: f.act, n: len(f.act)}, nil
}

func (f *fakeNowPG) QueryRow(context.Context, string, ...any) pgx.Row { panic("unexpected") }

func (f *fakeNowPG) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.n
}

func TestReadNow_TruncatesQuery(t *testing.T) {
	long := strings.Repeat("é", 1500) // 3000 bytes
	pg := &fakeNowPG{dbs: []string{"project_app"}, act: []actRow{
		{db: "project_app", s: Session{Pid: 5, State: "active", Seconds: 3, Query: long}},
	}}
	got, err := ReadNow(context.Background(), pg, time.Unix(100, 0))
	require.NoError(t, err)
	r := got["project_app"].Running
	require.Len(t, r, 1)
	require.Len(t, r[0].Query, 2000)
	require.True(t, utf8.ValidString(r[0].Query))
}

func TestReadNow_Classifies(t *testing.T) {
	pg := &fakeNowPG{dbs: []string{"a", "b"}, act: []actRow{
		{db: "a", s: Session{Pid: 1, State: "idle in transaction", Seconds: 40}},
		{db: "a", s: Session{Pid: 2, State: "active", Seconds: 30}, wait: "Lock", blockers: []int32{1, 99}},
		{db: "a", s: Session{Pid: 3, State: "active", Seconds: 5}},
		{db: "a", s: Session{Pid: 4, State: "active", Seconds: 0.4}}, // too recent
		{db: "a", s: Session{Pid: 6, State: "idle", Seconds: 50}},
	}}
	got, err := ReadNow(context.Background(), pg, time.Unix(100, 0))
	require.NoError(t, err)
	a := got["a"]
	require.Len(t, a.Running, 1)
	require.EqualValues(t, 3, a.Running[0].Pid)
	require.Len(t, a.Blocked, 2)
	require.EqualValues(t, 1, a.Blocked[0].Blocker.Pid)
	require.Equal(t, "idle in transaction", a.Blocked[0].Blocker.State)
	require.EqualValues(t, 30, a.Blocked[0].WaitSeconds)
	require.Equal(t, Session{Pid: 99}, a.Blocked[1].Blocker, "blocker outside the databases read")
	b := got["b"]
	require.NotNil(t, b.Running)
	require.NotNil(t, b.Blocked)
	require.Empty(t, b.Running)
	require.Empty(t, b.Blocked)
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) set(d time.Duration) {
	c.mu.Lock()
	c.t = time.Unix(1000, 0).Add(d)
	c.mu.Unlock()
}

func newNowService(pg pgxQuerier) (*Service, *clock) {
	c := &clock{}
	c.set(0)
	return &Service{pg: pg, now: c.now}, c
}

func TestServiceNow_SharedCache(t *testing.T) {
	pg := &fakeNowPG{dbs: []string{"project_app"}}
	s, c := newNowService(pg)
	ctx := context.Background()
	n, found, err := s.Now(ctx, "project_app")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, []Session{}, n.Running)
	c.set(1900 * time.Millisecond)
	_, _, err = s.Now(ctx, "project_app")
	require.NoError(t, err)
	require.Equal(t, 2, pg.count(), "a single read (two SQL queries)")
	c.set(2100 * time.Millisecond)
	_, _, err = s.Now(ctx, "project_app")
	require.NoError(t, err)
	require.Equal(t, 4, pg.count())

	// simultaneous calls make only one read
	pg2 := &fakeNowPG{dbs: []string{"project_app"}, delay: 50 * time.Millisecond}
	s2, _ := newNowService(pg2)
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, ok, err := s2.Now(ctx, "project_app")
			assert.NoError(t, err)
			assert.True(t, ok)
		}()
	}
	wg.Wait()
	require.Equal(t, 2, pg2.count())
}

func TestServiceNow_ErrorNotCached(t *testing.T) {
	pg := &fakeNowPG{dbs: []string{"project_app"}, err: errors.New("boom")}
	s, _ := newNowService(pg)
	_, _, err := s.Now(context.Background(), "project_app")
	require.Error(t, err)
	_, found, err := s.Now(context.Background(), "project_app")
	require.NoError(t, err)
	require.True(t, found)
}

func TestServiceNow_NotProject(t *testing.T) {
	pg := &fakeNowPG{dbs: []string{"project_app"}}
	s, _ := newNowService(pg)
	_, found, err := s.Now(context.Background(), "postgres")
	require.NoError(t, err)
	require.False(t, found)
}

func TestReadNow_MasksPassword(t *testing.T) {
	pg := &fakeNowPG{dbs: []string{"a"}, act: []actRow{
		{db: "a", s: Session{Pid: 1, State: "idle in transaction", Seconds: 40, Query: "alter role app\n PASSWORD 'secret'"}},
		{db: "a", s: Session{Pid: 2, State: "active", Seconds: 30, Query: "SELECT 1"}, wait: "Lock", blockers: []int32{1}},
	}}
	got, err := ReadNow(context.Background(), pg, time.Unix(100, 0))
	require.NoError(t, err)
	require.Equal(t, maskedQuery, got["a"].Blocked[0].Blocker.Query)
	require.Equal(t, "SELECT 1", got["a"].Blocked[0].Waiting.Query)
	require.NotContains(t, fmt.Sprintf("%+v", got), "secret")
}

func TestServiceNow_CallerCancelDoesNotStopRead(t *testing.T) {
	pg := &fakeNowPG{dbs: []string{"a"}, block: true}
	s, _ := newNowService(pg)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(50 * time.Millisecond); cancel() }()
	start := time.Now()
	_, _, err := s.Now(ctx, "a")
	require.ErrorIs(t, err, context.Canceled)
	require.Less(t, time.Since(start), time.Second)
	// the shared read continues: another caller joins it, without a new query
	s.nowMu.Lock()
	require.NotNil(t, s.nowFlight)
	s.nowMu.Unlock()
	require.Equal(t, 1, pg.count())
}

func TestServiceNow_ReadTimeout(t *testing.T) {
	pg := &fakeNowPG{dbs: []string{"a"}, block: true}
	s, _ := newNowService(pg)
	start := time.Now()
	_, _, err := s.Now(context.Background(), "a")
	require.Error(t, err)
	require.Less(t, time.Since(start), nowReadTimeout+2*time.Second)
	pg.mu.Lock()
	pg.block = false
	pg.mu.Unlock()
	_, found, err := s.Now(context.Background(), "a")
	require.NoError(t, err)
	require.True(t, found, "the failure is not kept: new read")
}

func TestServiceNow_ReturnsCopies(t *testing.T) {
	pg := &fakeNowPG{dbs: []string{"a"}, act: []actRow{{db: "a", s: Session{Pid: 3, State: "active", Seconds: 5}}}}
	s, _ := newNowService(pg)
	n, _, err := s.Now(context.Background(), "a")
	require.NoError(t, err)
	n.Running[0].Pid = 999
	n2, _, err := s.Now(context.Background(), "a")
	require.NoError(t, err)
	require.EqualValues(t, 3, n2.Running[0].Pid)
}
