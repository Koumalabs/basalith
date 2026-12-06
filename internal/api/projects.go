package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/status"
)

const (
	// passwordPlaceholder replaces the password in the URLs returned again after creation.
	passwordPlaceholder = "PASSWORD"
	msgConfirmMismatch  = "The retyped name does not match: nothing was deleted."
	msgBackupsKept      = "The database is deleted, but its backups could not be erased: see the console log."
)

type projectBody struct {
	Name        string `json:"name"`
	SizeBytes   int64  `json:"sizeBytes"`
	Connections int    `json:"connections"`
	Tables      int    `json:"tables"`
	// TablesUnknown: number of tables unreadable (tables is then 0);
	// absent otherwise.
	TablesUnknown bool `json:"tablesUnknown,omitempty"`
	// Status: "healthy", "warning" or "alert"; StatusReason says why
	// (empty if healthy).
	Status       string `json:"status"`
	StatusReason string `json:"statusReason"`
	// StatusCause: code of the cause of the state (slow, locks, connections,
	// errors, server, backup); empty if healthy.
	StatusCause string `json:"statusCause"`
	// LastBackupAt: RFC 3339 UTC, or null if there is no backup.
	LastBackupAt *string `json:"lastBackupAt"`
	// Cache: the database has a cache user (always false with the cache
	// module off). CacheUnknown: Valkey did not answer, cache is then false;
	// absent otherwise.
	Cache        bool `json:"cache"`
	CacheUnknown bool `json:"cacheUnknown,omitempty"`
}

type connectionBody struct {
	DatabaseURL   string `json:"databaseUrl"`
	DirectURL     string `json:"directUrl"`
	PasswordShown bool   `json:"passwordShown"`
	Warning       string `json:"warning,omitempty"`
	// Mode: pool mode behind DATABASE_URL (transaction or session); empty:
	// unknown.
	Mode string `json:"mode,omitempty"`
	// Cache: the cache of the database, absent without one (or with the
	// cache module off).
	Cache *cacheConnection `json:"cache,omitempty"`
}

// latestBackup returns the date of the latest backup, or nil if there is
// none; ok is false if the read failed. The failure is logged (step
// and cause, never the error text) and does not break the list.
func (s *server) latestBackup(name string) (last *time.Time, ok bool) {
	if s.d.Backups == nil {
		return nil, true
	}
	t, has, err := s.d.Backups.Latest(name)
	if err != nil {
		s.log.Warn("latest backup unreadable", "project", name, "step", "latest_backup", "cause", causeOf(err))
		return nil, false
	}
	if !has {
		return nil, true
	}
	t = t.UTC()
	return &t, true
}

// levelLabel: level of a database in the interface ("healthy", "warning", "alert").
func levelLabel(l status.Level) string {
	if l == status.LevelOK {
		return "healthy"
	}
	return string(l)
}

// judgement: the verdict of a database and the signals it comes from.
type judgement struct {
	verdict status.BaseVerdict
	signals status.BaseSignals
	server  status.ServerSignals
	last    *time.Time
	// firstSeen: first sample of the database, nil if it has none (or
	// if it is unreadable).
	firstSeen *time.Time
}

// judge judges each database; the project list and /status use it. Without a status service, the signals are empty
// (locks not read, no baseline): connections and
// backups remain. A failed state read is logged (step and cause,
// never the text) and leaves empty signals: it removes the status of
// no database.
func (s *server) judge(ctx context.Context, infos []engine.ProjectInfo, maxConns int) map[string]judgement {
	now := time.Now()
	names := make([]string, len(infos))
	for i, p := range infos {
		names[i] = p.Name
	}
	var (
		sigs      map[string]status.BaseSignals
		srv       status.ServerSignals
		firstSeen map[string]time.Time
	)
	if s.d.Status != nil {
		var err error
		if sigs, srv, err = s.d.Status.BaseSignals(ctx, names); err != nil {
			s.log.Warn("database signals unreadable", append([]any{"step", "base_signals", "cause", causeOf(err)}, sqlstate(err)...)...)
			sigs, srv = nil, status.ServerSignals{}
		}
		if firstSeen, err = s.d.Status.FirstSeen(ctx, names); err != nil {
			s.log.Warn("first sample of projects unreadable", append([]any{"step", "first_seen", "cause", causeOf(err)}, sqlstate(err)...)...)
			firstSeen = nil
		}
	}
	out := make(map[string]judgement, len(infos))
	for _, p := range infos {
		last, readable := s.latestBackup(p.Name)
		in := status.BaseInput{
			BaseSignals: sigs[p.Name], Server: srv, Now: now,
			Connections: p.Connections, MaxConnections: maxConns,
			BackupsEnabled: s.d.BackupsEnabled, BackupsUnreadable: !readable, LastBackup: last,
		}
		if t, ok := firstSeen[p.Name]; ok {
			in.FirstSeen = &t
		}
		out[p.Name] = judgement{verdict: status.JudgeBase(in), signals: in.BaseSignals, server: srv, last: last, firstSeen: in.FirstSeen}
	}
	return out
}

func (s *server) toProjectBodies(ctx context.Context, infos []engine.ProjectInfo, maxConns int) []projectBody {
	j := s.judge(ctx, infos, maxConns)
	out := make([]projectBody, 0, len(infos))
	for _, p := range infos {
		x := j[p.Name]
		b := projectBody{
			Name: p.Name, SizeBytes: p.SizeBytes, Connections: p.Connections,
			Tables: p.Tables, TablesUnknown: p.TablesUnknown,
			Cache: p.Cache, CacheUnknown: p.CacheUnknown,
			Status: levelLabel(x.verdict.Level), StatusReason: x.verdict.Reason, StatusCause: x.verdict.ReasonCode,
		}
		if x.last != nil {
			v := x.last.Format(time.RFC3339)
			b.LastBackupAt = &v
		}
		out = append(out, b)
	}
	return out
}

// listBodies returns the projects with their status; only non-empty: only
// that project (empty list if it does not exist), the only one judged.
func (s *server) listBodies(ctx context.Context, only string) ([]projectBody, error) {
	infos, err := s.d.Projects.List(ctx)
	if err != nil {
		return nil, err
	}
	if only != "" {
		var one []engine.ProjectInfo
		for _, p := range infos {
			if p.Name == only {
				one = append(one, p)
			}
		}
		infos = one
	}
	info, err := s.d.Server.Server(ctx)
	if err != nil {
		return nil, err
	}
	return s.toProjectBodies(ctx, infos, info.MaxConnections), nil
}

func findProject(list []projectBody, name string) (projectBody, bool) {
	for _, p := range list {
		if p.Name == name {
			return p, true
		}
	}
	return projectBody{}, false
}

// writeEngineError translates an engine error; unknown errors become a 500.
func (s *server) writeEngineError(w http.ResponseWriter, r *http.Request, err error, name string) {
	switch {
	case errors.Is(err, engine.ErrCacheNameReserved): // also ErrInvalidName: first
		writeError(w, http.StatusUnprocessableEntity, codeCacheNameReserved, fmt.Sprintf(msgCacheNameReserved, name))
	case errors.Is(err, engine.ErrCacheOff):
		writeError(w, http.StatusConflict, codeCacheOff, msgCacheOff)
	case errors.Is(err, engine.ErrCacheExists):
		writeError(w, http.StatusConflict, codeCacheExists, fmt.Sprintf("Database %s already has a cache.", name))
	case errors.Is(err, engine.ErrCacheNotFound):
		writeError(w, http.StatusNotFound, codeCacheNotFound, fmt.Sprintf("Database %s has no cache.", name))
	case errors.Is(err, engine.ErrCacheUnavailable):
		// Not Valkey's text: the step is enough.
		s.log.Warn("cache unavailable", "method", r.Method, "path", r.URL.Path, "step", "cache")
		writeError(w, http.StatusServiceUnavailable, codeCacheUnavailable, msgCacheUnavailable)
	case errors.Is(err, engine.ErrInvalidName):
		writeError(w, http.StatusBadRequest, codeInvalidName, err.Error())
	case errors.Is(err, engine.ErrProjectExists):
		writeError(w, http.StatusConflict, codeProjectExists, fmt.Sprintf("Project %s already exists.", name))
	case errors.Is(err, engine.ErrProjectNotFound):
		writeError(w, http.StatusNotFound, codeProjectNotFound, fmt.Sprintf("No project %s.", name))
	case errors.Is(err, engine.ErrNotAProject):
		writeError(w, http.StatusForbidden, codeNotAProject, fmt.Sprintf("%s is not a Basalith project.", name))
	case errors.Is(err, engine.ErrPoolerUnreachable):
		// No error text in the log (it can cite the host and port):
		// the step and the reason are enough.
		s.log.Warn("PgBouncer console unreachable", "method", r.Method, "path", r.URL.Path, "step", "pooler_admin")
		writeError(w, http.StatusServiceUnavailable, codePoolerDown, msgPoolerChanging)
	default:
		writeInternal(w, r, s.log, "engine", err)
	}
}

// pathName reads {name} and validates it; otherwise it answers 400 and returns false.
func (s *server) pathName(w http.ResponseWriter, r *http.Request) (string, bool) {
	name := r.PathValue("name")
	if err := engine.ValidateProjectName(name); err != nil {
		s.writeEngineError(w, r, err, name)
		return "", false
	}
	return name, true
}

func (s *server) credsBody(ctx context.Context, c engine.Credentials) connectionBody {
	b := connectionBody{DatabaseURL: c.DatabaseURL, DirectURL: c.DirectURL, PasswordShown: true, Warning: c.Warning}
	if s.d.PoolMode != nil {
		b.Mode = s.d.PoolMode()
	}
	if c.Cache != nil {
		cc := s.cacheBody(ctx, *c.Cache, true)
		b.Cache = &cc
	}
	return b
}

func (s *server) listProjects(w http.ResponseWriter, r *http.Request) {
	list, err := s.listBodies(r.Context(), "")
	if err != nil {
		writeInternal(w, r, s.log, "list_projects", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"projects": list})
}

func (s *server) createProject(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name  string `json:"name"`
		Cache bool   `json:"cache"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, codeBadRequest, "Invalid request.")
		return
	}
	if err := engine.ValidateProjectName(in.Name); err != nil {
		s.writeEngineError(w, r, err, in.Name)
		return
	}
	if in.Cache && s.d.Cache == nil {
		writeError(w, http.StatusConflict, codeCacheOff, msgCacheOff)
		return
	}
	creds, err := s.d.Projects.Create(r.Context(), in.Name, engine.CreateOptions{Cache: in.Cache})
	if err != nil {
		s.writeEngineError(w, r, err, in.Name)
		return
	}
	// The project exists: the password is only shown here, so we never
	// return an error from this point on.
	p := projectBody{Name: in.Name, Status: "healthy"}
	if list, err := s.listBodies(r.Context(), in.Name); err != nil {
		s.log.Warn("created project details unavailable", append([]any{"project", in.Name, "step", "list_projects"}, sqlstate(err)...)...)
	} else if found, ok := findProject(list, in.Name); ok {
		p = found
	}
	if creds.Warning != "" {
		s.log.Warn("database created without its cache", "project", in.Name, "step", "create_cache")
	}
	writeJSON(w, http.StatusCreated, map[string]any{"project": p, "connection": s.credsBody(r.Context(), creds)})
}

func (s *server) getProject(w http.ResponseWriter, r *http.Request) {
	name, ok := s.pathName(w, r)
	if !ok {
		return
	}
	list, err := s.listBodies(r.Context(), name)
	if err != nil {
		writeInternal(w, r, s.log, "list_projects", err)
		return
	}
	p, found := findProject(list, name)
	if !found {
		s.writeEngineError(w, r, engine.ErrProjectNotFound, name)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"project": p})
}

func (s *server) projectConnection(w http.ResponseWriter, r *http.Request) {
	name, ok := s.pathName(w, r)
	if !ok {
		return
	}
	infos, err := s.d.Projects.List(r.Context())
	if err != nil {
		writeInternal(w, r, s.log, "list_projects", err)
		return
	}
	i := slices.IndexFunc(infos, func(p engine.ProjectInfo) bool { return p.Name == name })
	if i < 0 {
		s.writeEngineError(w, r, engine.ErrProjectNotFound, name)
		return
	}
	c2 := s.credsBody(r.Context(), engine.BuildCredentials(s.d.Server.Settings(), name, passwordPlaceholder))
	c2.PasswordShown = false
	// Valkey unreachable (CacheUnknown): no cache shown, the database URLs stay.
	if infos[i].Cache && s.d.Cache != nil {
		cc := s.cacheBody(r.Context(), engine.BuildCacheCredentials(s.cacheSettings(), name, passwordPlaceholder), false)
		c2.Cache = &cc
	}
	writeJSON(w, http.StatusOK, c2)
}

func (s *server) resetPassword(w http.ResponseWriter, r *http.Request) {
	name, ok := s.pathName(w, r)
	if !ok {
		return
	}
	creds, err := s.d.Projects.ResetPassword(r.Context(), name)
	if creds.DatabaseURL != "" {
		// The password changed: the valid credentials are always returned.
		body := s.credsBody(r.Context(), creds)
		if err != nil {
			body.Warning = redact(err.Error())
			s.log.Warn("partial regeneration", "project", name, "err", body.Warning)
		}
		writeJSON(w, http.StatusOK, body)
		return
	}
	if err != nil {
		s.writeEngineError(w, r, err, name)
		return
	}
	writeInternal(w, r, s.log, "reset_password", errors.New("regeneration without credentials or error"))
}

func (s *server) deleteProject(w http.ResponseWriter, r *http.Request) {
	name, ok := s.pathName(w, r)
	if !ok {
		return
	}
	var in struct {
		Confirm     string `json:"confirm"`
		KeepBackups *bool  `json:"keepBackups"` // absent: we keep them
	}
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, codeBadRequest, "Invalid request.")
		return
	}
	if in.Confirm != name {
		writeError(w, http.StatusBadRequest, codeConfirmMismatch, msgConfirmMismatch)
		return
	}
	var warnings []string
	if err := s.d.Projects.Delete(r.Context(), name); err != nil {
		if !errors.Is(err, engine.ErrCacheDeletePending) {
			s.writeEngineError(w, r, err, name)
			return
		}
		// The database is deleted; its cache follows when Valkey answers.
		s.log.Warn("database deleted, cache removal pending", "project", name, "step", "delete_cache")
		warnings = append(warnings, msgCacheDeletePending)
	}
	// Backups are only touched after a successful deletion.
	if in.KeepBackups != nil && !*in.KeepBackups && s.d.Backups != nil {
		if err := s.d.Backups.RemoveAll(name); err != nil {
			s.log.Warn("backups not deleted", "project", name, "err", redact(err.Error()))
			warnings = append(warnings, msgBackupsKept)
		}
	} else if s.d.Backups != nil {
		if err := s.d.Backups.MarkDeleted(name); err != nil {
			// The backups stay, as asked; only their later cleanup is lost.
			s.log.Warn("backups not marked for the rotation", "project", name, "err", redact(err.Error()))
		}
	}
	if len(warnings) > 0 {
		writeJSON(w, http.StatusOK, map[string]string{"warning": strings.Join(warnings, " ")})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type backupBody struct {
	File      string `json:"file"` // file name only, never the path
	At        string `json:"at"`   // RFC 3339 UTC
	SizeBytes int64  `json:"sizeBytes"`
}

// projectBackups lists the backups of a project, from the most recent to the
// oldest. Without a backup service, the list is empty.
func (s *server) projectBackups(w http.ResponseWriter, r *http.Request) {
	name, ok := s.pathName(w, r)
	if !ok {
		return
	}
	infos, err := s.d.Projects.List(r.Context())
	if err != nil {
		writeInternal(w, r, s.log, "list_projects", err)
		return
	}
	if !slices.ContainsFunc(infos, func(p engine.ProjectInfo) bool { return p.Name == name }) {
		s.writeEngineError(w, r, engine.ErrProjectNotFound, name)
		return
	}
	out := []backupBody{}
	if s.d.Backups != nil {
		list, err := s.d.Backups.List(name)
		if err != nil {
			// writeInternal does not log the error text, which
			// cites the folder path.
			writeInternal(w, r, s.log, "list_backups", err)
			return
		}
		for _, b := range list {
			out = append(out, backupBody{File: filepath.Base(b.Path), At: b.Time.UTC().Format(time.RFC3339), SizeBytes: b.Size})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"backups": out, "retentionDays": s.d.BackupRetentionDays, "enabled": s.d.BackupsEnabled,
	})
}
