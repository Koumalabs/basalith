package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

// pendingRequest is a request that was read and already removed from the directory. id and at
// are read without strict checks (each service's ParseRequest will do that):
// enough to sort, to discard a stale request and to return a refusal to its author.
type pendingRequest struct {
	raw []byte
	id  string
	at  time.Time
}

// spoolReader reads a directory of console requests (alerts or pool),
// through its descriptors, never through its path.
type spoolReader struct {
	// spool: the opened and verified directories (units.OpenSpoolAt).
	spool *units.Spool
	// owner: the uid of basalith, the only accepted submitter.
	owner uint32
	// maxSize: the largest size of a request, in bytes.
	maxSize int64
	// maxAge: the age beyond which an abandoned temporary file is
	// removed from spool.Temp.
	maxAge time.Duration
	now    func() time.Time
	log    io.Writer
}

// openSpool opens the requests directory p (units.OpenSpoolAt, with the
// tmpfiles owners). A directory that is not the tmpfiles one
// (link, other owner, other permissions): the reason goes to the log and nil
// is returned; nothing is read or removed, the command exits with code 0;
// doctor reports it, and step 1 of the install replaces it.
func openSpool(f system.Files, p units.SpoolPaths, log io.Writer) *units.Spool {
	ids, err := units.SpoolOwners(f)
	var spool *units.Spool
	if err == nil {
		spool, err = units.OpenSpoolAt(f, ids, p)
	}
	if err != nil {
		var se *units.SpoolError
		reason := "basalith group not found"
		if errors.As(err, &se) {
			reason = se.Reason
		}
		fmt.Fprintln(log, "Requests directory refused, nothing is done: "+reason+"; \"sudo basalith doctor\" reports it")
		return nil
	}
	return spool
}

// drain handles first, then reads the directory again through live until it finds it
// empty, requestMaxPasses passes at most: called under the common lock, it
// takes without waiting a request left during the work. One that
// arrives just after the last read restarts the service (DirectoryNotEmpty
// is judged again at the end of each pass); beyond the passes, what is left
// also restarts the service, bounded by its StartLimitBurst. handle receives
// each request in the order of its date, and judges its own staleness.
func (s spoolReader) drain(first []pendingRequest, live func() []pendingRequest, handle func(pendingRequest)) {
	pending := first
	for pass := 1; len(pending) > 0; pass++ {
		for _, p := range pending {
			handle(p)
		}
		if pass == requestMaxPasses {
			// The remaining requests are not read: the next
			// trigger will take them.
			if s.waiting() {
				fmt.Fprintf(s.log, "Stopped after %d passes: requests keep arriving; the next trigger will take the following ones\n", requestMaxPasses)
			}
			return
		}
		pending = live()
	}
}

// collect reads and removes each request of the directory, sorted by date. Everything
// in the requests directory leaves it, request or not: the
// .path unit (DirectoryNotEmpty) would otherwise restart the service endlessly. What
// is not an accepted request (name starting with ".", link, directory, owner
// other than basalith, more than maxSize bytes) is removed without being
// read. The console's temporary files are in spool.Temp, which is not
// watched: those older than maxAge (an abandoned write) are
// removed there.
func (s spoolReader) collect() []pendingRequest {
	s.sweepTemp()
	dir := s.spool.Requests
	names, err := dir.Names()
	if err != nil {
		fmt.Fprintln(s.log, "Error: could not read the requests directory")
		return nil
	}
	var out []pendingRequest
	for _, name := range names {
		if strings.HasPrefix(name, ".") {
			if err := dir.RemoveAll(name); err != nil {
				fmt.Fprintln(s.log, "Unexpected file in the requests directory: could not remove it")
			} else {
				fmt.Fprintln(s.log, "Request ignored: temporary file name, removed without being read")
			}
			continue
		}
		raw, mtime, refused := s.read(name)
		if err := dir.RemoveAll(name); err != nil {
			// Left in place, it would be replayed on the next pass.
			fmt.Fprintln(s.log, "Request ignored: could not remove it, nothing is done")
			continue
		}
		if refused != "" {
			fmt.Fprintln(s.log, "Request ignored: "+refused)
			continue
		}
		p := pendingRequest{raw: raw, at: mtime}
		var peek struct {
			ID string    `json:"id"`
			At time.Time `json:"at"`
		}
		_ = json.Unmarshal(raw, &peek)
		if isRequestID(peek.ID) {
			p.id = peek.ID
		}
		if !peek.At.IsZero() {
			p.at = peek.At
		}
		out = append(out, p)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].at.Before(out[j].at) })
	return out
}

// waiting says whether anything is left in the requests directory, without
// reading it.
func (s spoolReader) waiting() bool {
	names, _ := s.spool.Requests.Names()
	return len(names) > 0
}

// sweepTemp removes from spool.Temp the "." temporary files older
// than maxAge; the requests directory and any other name are left alone.
func (s spoolReader) sweepTemp() {
	dir := s.spool.Temp
	names, err := dir.Names()
	if err != nil {
		return
	}
	for _, name := range names {
		if !strings.HasPrefix(name, ".") {
			continue
		}
		if mt, err := dir.ModTime(name); err == nil && s.now().Sub(mt) > s.maxAge {
			_ = dir.RemoveAll(name)
		}
	}
}

// read reads a request through the directory descriptor, without following a link,
// after checking the open descriptor: regular file, owned by basalith,
// maxSize bytes at most (read bounded to maxSize+1). refused: the reason
// for the refusal (nothing is read).
func (s spoolReader) read(name string) (raw []byte, mtime time.Time, refused string) {
	tooBig := fmt.Sprintf("request too large (more than %d KiB)", s.maxSize/1024)
	file, err := s.spool.Requests.Open(name)
	if err != nil {
		return nil, time.Time{}, "symbolic link or unreadable file"
	}
	defer file.Close()
	st, err := file.Stat()
	if err != nil {
		return nil, time.Time{}, "unreadable file"
	}
	if !st.Mode().IsRegular() {
		return nil, time.Time{}, "not a regular file"
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); !ok || sys.Uid != s.owner {
		return nil, time.Time{}, "the file does not belong to basalith"
	}
	if st.Size() > s.maxSize {
		return nil, time.Time{}, tooBig
	}
	raw, err = io.ReadAll(io.LimitReader(file, s.maxSize+1))
	if err != nil {
		return nil, time.Time{}, "unreadable file"
	}
	if int64(len(raw)) > s.maxSize {
		return nil, time.Time{}, tooBig
	}
	return raw, st.ModTime(), ""
}
