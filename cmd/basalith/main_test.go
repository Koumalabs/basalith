package main

import (
	"os"
	"regexp"
	"syscall"
	"testing"
)

// The `backup run` command already prints each failure on stderr: also wiring
// Job.Log to stderr would double every line in the log.
func TestOpenBackups_JobLogNotWiredToStderr(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	if re := regexp.MustCompile(`\bLog:\s`); re.Match(src) {
		t.Errorf("main.go sets Job.Log: %q", re.Find(src))
	}
}

// An SSH disconnect sends SIGHUP: it must stop the commands cleanly,
// like Ctrl-C, and not kill them through the default action.
func TestStopSignals_IncludeHangup(t *testing.T) {
	want := map[os.Signal]bool{os.Interrupt: false, syscall.SIGTERM: false, syscall.SIGHUP: false}
	for _, s := range stopSignals {
		want[s] = true
	}
	for s, seen := range want {
		if !seen {
			t.Errorf("stopSignals does not contain %v", s)
		}
	}
}
