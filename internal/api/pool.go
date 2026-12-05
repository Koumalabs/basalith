package api

import (
	"context"
	"net/http"

	"github.com/basalith/basalith/internal/engine"
)

// PoolService: a database's connection pool, read-only
// (internal/console: pgbouncer.ini settings, then engine.Pool).
type PoolService interface {
	Pool(ctx context.Context, name string) (engine.PoolReport, error)
}

func (s *server) registerPool(mux *http.ServeMux) {
	if s.d.Pool == nil {
		return
	}
	mux.HandleFunc("GET /api/v1/projects/{name}/pool", s.getPool)
}

// getPool: the name is validated here, the project checked by the engine before
// any read. Pooler unreachable: 200, pooler.reachable false.
func (s *server) getPool(w http.ResponseWriter, r *http.Request) {
	name, ok := s.pathName(w, r)
	if !ok {
		return
	}
	rep, err := s.d.Pool.Pool(r.Context(), name)
	if err != nil {
		s.writeEngineError(w, r, err, name)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}
