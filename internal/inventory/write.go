package inventory

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"time"
)

// MaxFileBytes: cap on the inventory file. Beyond it, the oldest lines
// of each log are removed, in equal shares.
const MaxFileBytes = 1 << 20

// ErrTooBig: the inventory file is over MaxFileBytes, it is not read.
var ErrTooBig = errors.New("inventory bigger than the cap")

// FileWriter writes a file atomically (system.Files fits).
type FileWriter interface {
	Write(path string, data []byte, perm fs.FileMode, owner, group string) error
}

// Write caps the inventory at MaxFileBytes then writes it as 0640
// root:basalith: only the console reads it. s is not modified.
func Write(f FileWriter, path string, s Snapshot) error {
	data, err := capped(s)
	if err != nil {
		return err
	}
	return f.Write(path, append(data, '\n'), 0o640, "root", "basalith")
}

// capped returns the inventory JSON, at most MaxFileBytes (final newline
// included), removing at each round the same number of lines, the oldest,
// from each log.
func capped(s Snapshot) ([]byte, error) {
	logs := make(map[string]Log, len(s.Logs))
	for k, l := range s.Logs {
		logs[k] = l
	}
	s.Logs = logs
	for {
		data, err := json.Marshal(s)
		if err != nil {
			return nil, err
		}
		if len(data)+1 <= MaxFileBytes {
			return data, nil
		}
		longest := 0
		for _, l := range logs {
			longest = max(longest, len(l.Lines))
		}
		if longest == 0 {
			return nil, errors.New("inventory too big, even without logs")
		}
		// In proportion to the excess, at least one line per round.
		drop := max(1, longest*(len(data)+1-MaxFileBytes)/len(data))
		for k, l := range logs {
			n := min(drop, len(l.Lines))
			l.Lines = l.Lines[n:]
			logs[k] = l
		}
	}
}

// Read reads the inventory and also returns its modification date. Date and
// content come from the same open file: a replacement in between never
// makes an old inventory look more recent than it is.
func Read(path string) (Snapshot, time.Time, error) {
	f, err := os.Open(path)
	if err != nil {
		return Snapshot{}, time.Time{}, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return Snapshot{}, time.Time{}, err
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil {
		return Snapshot{}, time.Time{}, err
	}
	if len(data) > MaxFileBytes {
		return Snapshot{}, time.Time{}, ErrTooBig
	}
	var s Snapshot
	if err := json.Unmarshal(data, &s); err != nil {
		return Snapshot{}, time.Time{}, err
	}
	return s, fi.ModTime(), nil
}
