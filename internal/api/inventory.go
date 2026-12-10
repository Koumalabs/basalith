package api

import (
	"errors"
	"io/fs"
	"net/http"
	"time"

	"github.com/basalith/basalith/internal/inventory"
)

const msgNoSnapshot = "No inventory yet"

// inventoryBody is the inventory without the logs (they have their route), plus
// its age.
type inventoryBody struct {
	At         time.Time           `json:"at"`
	Version    string              `json:"version"`
	DurationMs int64               `json:"durationMs"`
	Checks     []inventory.Check   `json:"checks"`
	Modules    []inventory.Module  `json:"modules"`
	Services   []inventory.Service `json:"services"`
	Config     []inventory.Group   `json:"config"`
	Ports      *inventory.Ports    `json:"ports"`
	AgeSeconds int64               `json:"ageSeconds"`
}

// inventoryLogBody is the log of a service of the inventory.
type inventoryLogBody struct {
	ID       string              `json:"id"`
	Lines    []inventory.LogLine `json:"lines"`
	Filtered bool                `json:"filtered"`
	Error    string              `json:"error,omitempty"`
	At       time.Time           `json:"at"`
}

func (s *server) registerInventory(mux *http.ServeMux) {
	if s.d.InventoryPath == "" {
		return
	}
	mux.HandleFunc("GET /api/v1/server/inventory", s.getInventory)
	mux.HandleFunc("GET /api/v1/server/inventory/logs/{id}", s.getInventoryLog)
}

// readInventory reads the inventory and answers itself on failure: 404 if it
// does not exist yet, 500 otherwise (only step and cause in the log, never
// the file's content).
func (s *server) readInventory(w http.ResponseWriter, r *http.Request) (inventory.Snapshot, bool) {
	snap, _, err := inventory.Read(s.d.InventoryPath)
	if err == nil && snap.At.IsZero() {
		// "null" or "{}": an inventory without a date is not one.
		err = errors.New("inventory without a date")
	}
	if err == nil {
		return snap, true
	}
	if errors.Is(err, fs.ErrNotExist) {
		writeError(w, http.StatusNotFound, codeNotFound, msgNoSnapshot)
		return snap, false
	}
	s.log.Error("internal error", "method", r.Method, "path", r.URL.Path,
		"step", "inventory_read", "cause", inventoryCause(err))
	writeError(w, http.StatusInternalServerError, codeInternal, msgInternal)
	return snap, false
}

// inventoryCause names the cause of a read failure without copying its
// text: that of a JSON error can quote the file's content. Only a
// file access error (PathError) gives the system's detail.
func inventoryCause(err error) string {
	if errors.Is(err, inventory.ErrTooBig) {
		return "too big"
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Op + ": " + pe.Err.Error()
	}
	return "unreadable content"
}

func (s *server) getInventory(w http.ResponseWriter, r *http.Request) {
	snap, ok := s.readInventory(w, r)
	if !ok {
		return
	}
	age := int64(time.Since(snap.At) / time.Second)
	if age < 0 {
		age = 0
	}
	writeJSON(w, http.StatusOK, inventoryBody{
		At: snap.At, Version: snap.Version, DurationMs: snap.DurationMs,
		Checks: snap.Checks, Modules: snap.Modules, Services: snap.Services,
		Config: snap.Config, Ports: snap.Ports, AgeSeconds: age,
	})
}

func (s *server) getInventoryLog(w http.ResponseWriter, r *http.Request) {
	snap, ok := s.readInventory(w, r)
	if !ok {
		return
	}
	// The id is only a lookup key in the inventory read.
	id := r.PathValue("id")
	l, found := snap.Logs[id]
	if !found {
		writeError(w, http.StatusNotFound, codeNotFound, "No log for this service.")
		return
	}
	lines := l.Lines
	if lines == nil {
		lines = []inventory.LogLine{}
	}
	writeJSON(w, http.StatusOK, inventoryLogBody{ID: id, Lines: lines, Filtered: l.Filtered, Error: l.Error, At: snap.At})
}
