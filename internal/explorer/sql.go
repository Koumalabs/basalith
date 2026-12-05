package explorer

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	// maxSQLBytes: size of the text sent by the editor.
	maxSQLBytes = 200 * 1024
	// maxResultRows and maxResultBytes bound each result of the editor.
	maxResultRows  = 1000
	maxResultBytes = 5 << 20
	// maxResults and maxTotalBytes bound all the results of one call.
	maxResults    = 100
	maxTotalBytes = 10 << 20
	// cellOverhead: fixed cost per cell, NULL included, so that the caps
	// also bound the memory of rows of small cells.
	cellOverhead = 16
	// defaultEditorTimeout: statement_timeout of the editor.
	defaultEditorTimeout = 30 * time.Second
	// cancelRetry: interval between two cancellation requests; defaultCancelGrace:
	// delay before the forced stop of the session.
	cancelRetry        = 250 * time.Millisecond
	defaultCancelGrace = 5 * time.Second
	// cancelTimeout bounds sending the cancellation to Postgres.
	cancelTimeout = 5 * time.Second

	msgCancelled = "Query stopped."
)

type ResultColumn struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// StatementResult: the result of a statement. Command is the command
// without its counters ("SELECT", "INSERT", "CREATE TABLE").
type StatementResult struct {
	Command      string         `json:"command"`
	RowsAffected int64          `json:"rowsAffected"`
	Columns      []ResultColumn `json:"columns"`
	// Rows: each cell is its Postgres text, or nil for NULL.
	Rows [][]*string `json:"rows"`
	// Truncated: the result exceeds 1,000 rows or 5 MB, the rest is dropped.
	Truncated bool `json:"truncated"`
}

// SQLError is the administrator's error, as Postgres describes it.
// Position, Line and Column are 1-based, in characters; 0 if there is none.
type SQLError struct {
	Message  string `json:"message"`
	Detail   string `json:"detail,omitempty"`
	Hint     string `json:"hint,omitempty"`
	Code     string `json:"code"`
	Position int    `json:"position,omitempty"`
	Line     int    `json:"line,omitempty"`
	Column   int    `json:"column,omitempty"`
}

// RunResult: the results of the executed statements, then the error that
// stopped the batch, if there is one.
type RunResult struct {
	Results   []StatementResult `json:"results"`
	Error     *SQLError         `json:"error"`
	ElapsedMs int64             `json:"elapsedMs"`
	// Truncated: at least one result is cut, or results are
	// dropped (more than 100, or more than 10 MB in all).
	Truncated bool `json:"truncated"`
}

// Run executes the editor's text with the simple protocol, under the
// project's role and its default search_path, on a connection that exists only
// for this call. A SQL error is not a Go error: it is in
// RunResult.Error, with the results that preceded it. The text and its
// values are never logged; the caller logs Error.Code.
//
// The editor's timeout bounds the whole call (connection and all the
// statements); statement_timeout is only a second layer, which the text
// can lift (SET statement_timeout = 0). At the deadline, or when ctx is
// canceled, the cancellation is sent to Postgres again until the end; if the text
// swallows it (EXCEPTION WHEN query_canceled), the session is stopped.
//
// The text can do RESET ROLE: the session then falls back to the explorer's
// connection role, which only has rights on this project (see
// TestRun_CannotReachAnotherProject).
func (x *Explorer) Run(parent context.Context, project, sql string) (RunResult, error) {
	if len(sql) > maxSQLBytes {
		return RunResult{}, badQuery("the text is over %d KB, split it into several runs", maxSQLBytes/1024)
	}
	if strings.TrimSpace(sql) == "" {
		return RunResult{}, badQuery("write a query before running")
	}
	if strings.ContainsRune(sql, 0) {
		return RunResult{}, badQuery("the text contains a null character, remove it")
	}
	// The text can change the structure (CREATE, DROP, ALTER...), even if it
	// fails midway: the project's table count is invalidated
	// in all cases, without trying to read the SQL.
	if x.Invalidate != nil {
		defer x.Invalidate(project)
	}
	timeout := x.editorTimeout
	if timeout == 0 {
		timeout = defaultEditorTimeout
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	if ctx.Err() != nil {
		return RunResult{Error: stopError(parent, ctx, timeout)}, nil
	}
	var out RunResult
	start := time.Now()
	err := x.open(ctx, project, timeout, false, func(c *pgx.Conn) error {
		var oids [][]uint32
		var err error
		out, oids, err = x.execBatch(parent, ctx, project, c, sql, timeout)
		if err == nil {
			resolveTypes(ctx, c, out.Results, oids)
		}
		return err
	})
	out.ElapsedMs = time.Since(start).Milliseconds()
	if err != nil {
		if ctx.Err() != nil { // canceled during the connection
			return RunResult{Error: stopError(parent, ctx, timeout), ElapsedMs: out.ElapsedMs}, nil
		}
		return RunResult{}, err
	}
	return out, nil
}

// stopError says why ctx stopped: the caller (parent) canceled, or
// the editor's timeout has expired.
func stopError(parent, ctx context.Context, timeout time.Duration) *SQLError {
	if parent.Err() != nil || !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return &SQLError{Message: msgCancelled, Code: "57014"}
	}
	return &SQLError{
		Message: fmt.Sprintf("The query ran over %d s and was stopped. Add a LIMIT or an index.", int(timeout.Seconds())),
		Code:    "57014",
	}
}

// watchCancel sends the cancellation to Postgres every 250 ms as soon as ctx
// is done, then, after the grace delay, stops the session and closes the
// socket. The caller calls the returned function at the end of the run.
func (x *Explorer) watchCancel(ctx context.Context, project string, pc *pgconn.PgConn) (stop func()) {
	grace := x.cancelGrace
	if grace == 0 {
		grace = defaultCancelGrace
	}
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		select {
		case <-ctx.Done():
		case <-done:
			return
		}
		send := func() {
			cctx, cancel := context.WithTimeout(context.Background(), cancelRetry)
			defer cancel()
			_ = pc.CancelRequest(cctx)
		}
		send()
		tick := time.NewTicker(cancelRetry)
		defer tick.Stop()
		force := time.NewTimer(grace)
		defer force.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				send()
			case <-force.C:
				if x.Terminate != nil {
					tctx, cancel := context.WithTimeout(context.Background(), cancelTimeout)
					_ = x.Terminate(tctx, project, int(pc.PID()))
					cancel()
				}
				_ = pc.Conn().Close()
				return
			}
		}
	}()
	return func() { close(done); <-stopped }
}

func (x *Explorer) execBatch(parent, ctx context.Context, project string, c *pgx.Conn, sql string, timeout time.Duration) (RunResult, [][]uint32, error) {
	pc := c.PgConn()
	// Exec runs on a context that is never canceled: the stop goes through
	// watchCancel, which leaves the connection healthy as long as Postgres answers.
	stop := x.watchCancel(ctx, project, pc)
	defer stop()

	mrr := pc.Exec(context.WithoutCancel(ctx), sql)
	var out RunResult
	var typeOIDs [][]uint32
	totalBytes := 0
	for mrr.NextResult() {
		rr := mrr.ResultReader()
		if len(out.Results) >= maxResults {
			out.Truncated = true
			for rr.NextRow() {
			}
			if _, err := rr.Close(); err != nil {
				break
			}
			continue
		}
		fds := rr.FieldDescriptions()
		res := StatementResult{Columns: make([]ResultColumn, len(fds)), Rows: [][]*string{}}
		ids := make([]uint32, len(fds))
		for i, fd := range fds {
			res.Columns[i] = ResultColumn{Name: fd.Name}
			ids[i] = fd.DataTypeOID
		}
		size := 0
		for rr.NextRow() {
			if res.Truncated {
				continue // drain the rest without keeping it: the following statements must run
			}
			vals := rr.Values()
			rowSize := 0
			for _, v := range vals {
				rowSize += len(v) + cellOverhead
			}
			if len(res.Rows) >= maxResultRows || size+rowSize > maxResultBytes || totalBytes+rowSize > maxTotalBytes {
				res.Truncated = true
				out.Truncated = true
				continue
			}
			size += rowSize
			totalBytes += rowSize
			row := make([]*string, len(vals))
			for i, v := range vals {
				if v != nil {
					s := string(v)
					row[i] = &s
				}
			}
			res.Rows = append(res.Rows, row)
		}
		tag, err := rr.Close()
		if err != nil {
			break // mrr.Close returns the same error
		}
		res.Command = commandName(tag)
		res.RowsAffected = tag.RowsAffected()
		out.Results = append(out.Results, res)
		typeOIDs = append(typeOIDs, ids)
	}
	err := mrr.Close()
	if err == nil {
		return out, typeOIDs, nil
	}
	var pe *pgconn.PgError
	if !errors.As(err, &pe) {
		if ctx.Err() != nil { // session stopped by force
			out.Error = stopError(parent, ctx, timeout)
			return out, typeOIDs, nil
		}
		return RunResult{}, nil, fmt.Errorf("running the text: connection lost, try again: %w", err)
	}
	se := &SQLError{Message: pe.Message, Detail: pe.Detail, Hint: pe.Hint, Code: pe.Code}
	// 57P01: the session stopped by force had time to answer before the
	// socket closed.
	if pe.Code == "57P01" && ctx.Err() != nil {
		se = stopError(parent, ctx, timeout)
	}
	if pe.Code == "57014" {
		if ctx.Err() != nil {
			se = stopError(parent, ctx, timeout)
		} else {
			// Not our deadline: a statement_timeout that the text set, or
			// a cancellation from elsewhere.
			se.Message = "Postgres stopped the query (statement_timeout set in the text, or external cancellation)."
			se.Detail, se.Hint = "", ""
		}
	}
	if pe.Position > 0 {
		se.Position = int(pe.Position)
		se.Line, se.Column = lineColumn(sql, se.Position)
	}
	out.Error = se
	return out, typeOIDs, nil
}

// commandName removes the counters from the tag: "INSERT 0 3" becomes "INSERT".
func commandName(tag pgconn.CommandTag) string {
	words := strings.Fields(tag.String())
	for len(words) > 1 {
		last := words[len(words)-1]
		if strings.Trim(last, "0123456789") != "" {
			break
		}
		words = words[:len(words)-1]
	}
	return strings.Join(words, " ")
}

// lineColumn converts a 1-based position in characters into line and column.
func lineColumn(sql string, pos int) (line, col int) {
	line, col = 1, 1
	n := 1
	for _, r := range sql {
		if n >= pos {
			break
		}
		if r == '\n' {
			line++
			col = 1
		} else {
			col++
		}
		n++
	}
	return line, col
}

// resolveTypes gives each column the name of its type, as format_type
// writes it. The query is qualified by pg_catalog: the session's
// search_path, which the administrator may have changed, plays no role. It can
// fail (text transaction left in error): the types then stay
// "oid N", without failing the run.
func resolveTypes(ctx context.Context, c *pgx.Conn, results []StatementResult, oids [][]uint32) {
	names := map[uint32]string{}
	var want []int64
	for _, ids := range oids {
		for _, id := range ids {
			if _, ok := names[id]; !ok {
				names[id] = ""
				want = append(want, int64(id))
			}
		}
	}
	if len(want) > 0 {
		qctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cancelTimeout)
		defer cancel()
		rows, err := c.Query(qctx, `SELECT t::pg_catalog.oid::pg_catalog.int8, pg_catalog.format_type(t, NULL)
FROM pg_catalog.unnest($1::pg_catalog.oid[]) AS t`, want)
		if err == nil {
			for rows.Next() {
				var id int64
				var name string
				if rows.Scan(&id, &name) == nil {
					names[uint32(id)] = name
				}
			}
			rows.Close()
		}
	}
	for i, ids := range oids {
		for j, id := range ids {
			n := names[id]
			if n == "" {
				n = fmt.Sprintf("oid %d", id)
			}
			results[i].Columns[j].Type = n
		}
	}
}
