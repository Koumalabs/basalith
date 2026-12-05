package upgrade

import (
	"io"
	"sync"
	"time"
)

// screenBuffer bounds what is waiting to be written to the screen.
const screenBuffer = 256 << 10

// screenDrain is the maximum wait, at the end of the command, for what is left to
// write to the screen (variable for the tests).
var screenDrain = 2 * time.Second

// dropNote is written once to the log when the screen loses output.
const dropNote = "(screen output lost: the terminal is no longer reading; this log stays complete)\n"

// Screen writes to the screen without ever blocking the caller. After an SSH
// cut, a write to the sudo pty may never return (no error, no
// end): writes therefore go through a goroutine and a bounded buffer
// (screenBuffer). Buffer full: the output is dropped. After Stop
// (hangup), nothing is written anymore.
type Screen struct {
	w       io.Writer
	mu      sync.Mutex
	cond    *sync.Cond
	buf     []byte
	busy    bool // the goroutine is writing
	stopped bool
	dropped bool // some output was dropped
	noted   bool // dropNote already returned by takeDropNote
}

// NewScreen starts writing to w.
func NewScreen(w io.Writer) *Screen {
	s := &Screen{w: w}
	s.cond = sync.NewCond(&s.mu)
	go s.loop()
	return s
}

func (s *Screen) loop() {
	s.mu.Lock()
	for {
		for len(s.buf) == 0 && !s.stopped {
			s.cond.Wait()
		}
		if s.stopped {
			s.buf = nil
			s.mu.Unlock()
			return
		}
		chunk := s.buf
		s.buf = nil
		s.busy = true
		s.mu.Unlock()
		_, _ = s.w.Write(chunk) // screen errors ignored
		s.mu.Lock()
		s.busy = false
		s.cond.Broadcast()
	}
}

// Write does not block; it always returns len(p).
func (s *Screen) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.stopped:
	case len(s.buf)+len(p) > screenBuffer:
		s.dropped = true
	default:
		s.buf = append(s.buf, p...)
		s.cond.Broadcast()
	}
	return len(p), nil
}

// Stop stops writing to the screen (terminal hung up); what was waiting is dropped.
func (s *Screen) Stop() {
	s.mu.Lock()
	s.stopped = true
	s.buf = nil
	s.cond.Broadcast()
	s.mu.Unlock()
}

// Close waits, screenDrain at most, for everything to be written, then stops the
// goroutine. A blocked write is abandoned.
func (s *Screen) Close() {
	s.drain(screenDrain)
	s.Stop()
}

// drain waits, d at most, for everything received to be written (or for
// the screen to be stopped). It says whether the screen is empty and idle.
func (s *Screen) drain(d time.Duration) bool {
	done := make(chan struct{})
	go func() {
		s.mu.Lock()
		for (len(s.buf) > 0 || s.busy) && !s.stopped {
			s.cond.Wait()
		}
		s.mu.Unlock()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(d):
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.buf) == 0 && !s.busy
}

// takeDropNote says, only once, that some output was dropped.
func (s *Screen) takeDropNote() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dropped && !s.noted {
		s.noted = true
		return true
	}
	return false
}

// NewTee writes to log (synchronously; its error is returned), then to
// the screen without blocking. log or screen may be nil.
func NewTee(log io.Writer, screen *Screen) io.Writer { return teeWriter{log: log, screen: screen} }

type teeWriter struct {
	log    io.Writer
	screen *Screen
}

func (t teeWriter) Write(p []byte) (int, error) {
	if t.log != nil {
		if n, err := t.log.Write(p); err != nil {
			return n, err
		}
	}
	if t.screen != nil {
		_, _ = t.screen.Write(p)
		if t.log != nil && t.screen.takeDropNote() {
			_, _ = io.WriteString(t.log, dropNote)
		}
	}
	return len(p), nil
}
