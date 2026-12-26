package system_test

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
)

func TestExecRunner_RedactsSecrets(t *testing.T) {
	var log bytes.Buffer
	r := system.NewExecRunner(&log)
	_, err := r.Run(context.Background(), system.Cmd{
		Name:    "sh",
		Args:    []string{"-c", "echo s3cr3t >&2; exit 3"},
		Env:     []string{"TOKEN=s3cr3t", "OTHER=visible"},
		Secrets: []string{"s3cr3t", ""},
	})
	var ee *system.ExitError
	if !errors.As(err, &ee) {
		t.Fatalf("ExitError expected, got %v", err)
	}
	if ee.Code != 3 {
		t.Errorf("code = %d, want 3", ee.Code)
	}
	for name, s := range map[string]string{"log": log.String(), "Stderr": ee.Stderr, "Cmd": ee.Cmd, "Error": ee.Error()} {
		if strings.Contains(s, "s3cr3t") {
			t.Errorf("%s contains the secret: %q", name, s)
		}
	}
	if !strings.Contains(log.String(), "••••") || !strings.Contains(ee.Stderr, "••••") {
		t.Errorf("mask missing: log=%q stderr=%q", log.String(), ee.Stderr)
	}
	if !strings.Contains(log.String(), "OTHER=visible") || !strings.Contains(log.String(), "TOKEN=••••") {
		t.Errorf("env logged wrong: %q", log.String())
	}
}

func TestRedact_LongestFirst(t *testing.T) {
	got := system.Redact("abc abcdef", []string{"abc", "abcdef"})
	if got != "•••• ••••" {
		t.Errorf("got %q", got)
	}
}

func TestExecRunner_Stdin(t *testing.T) {
	r := system.NewExecRunner(nil)
	res, err := r.Run(context.Background(), system.Cmd{Name: "cat", Stdin: strings.NewReader("hello")})
	if err != nil {
		t.Fatal(err)
	}
	if string(res.Stdout) != "hello" {
		t.Errorf("stdout = %q", res.Stdout)
	}
}

func TestExecRunner_EnvAppendsToProcessEnv(t *testing.T) {
	t.Setenv("BASALITH_TEST_INHERITED", "yes")
	r := system.NewExecRunner(nil)
	res, err := r.Run(context.Background(), system.Cmd{
		Name: "sh", Args: []string{"-c", "echo $BASALITH_TEST_INHERITED $X"}, Env: []string{"X=1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(res.Stdout)) != "yes 1" {
		t.Errorf("stdout = %q", res.Stdout)
	}
}

func TestFake_UnknownCommandFails(t *testing.T) {
	inner := &testing.T{}
	f := systemtest.New(inner)
	_, err := f.Run(context.Background(), system.Cmd{Name: "docker", Args: []string{"ps"}})
	if err == nil {
		t.Error("error expected")
	}
	if !inner.Failed() {
		t.Error("the calling test should fail")
	}
}

func TestFake_RulesAndRecording(t *testing.T) {
	f := systemtest.New(t)
	f.On("docker", system.Result{Stdout: []byte("general")}, nil)
	f.On("docker ps", system.Result{Stdout: []byte("precise")}, nil)
	res, _ := f.Run(context.Background(), system.Cmd{Name: "docker", Args: []string{"ps", "-a"}, Stdin: strings.NewReader("in")})
	if string(res.Stdout) != "precise" {
		t.Errorf("the last rule must win: %q", res.Stdout)
	}
	res, _ = f.Run(context.Background(), system.Cmd{Name: "docker", Args: []string{"info"}})
	if string(res.Stdout) != "general" {
		t.Errorf("stdout = %q", res.Stdout)
	}
	calls := f.Calls()
	if len(calls) != 2 || calls[0].StdinData != "in" || calls[0].Line != "docker ps -a" {
		t.Errorf("calls = %+v", calls)
	}
}

func TestExecRunner_LaunchErrorUnwraps(t *testing.T) {
	r := system.NewExecRunner(nil)
	_, err := r.Run(context.Background(), system.Cmd{Name: "basalith-no-such-command", Args: []string{"x"}})
	if !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("errors.Is(err, exec.ErrNotFound) expected, got %v", err)
	}
	if !strings.Contains(err.Error(), "could not run") {
		t.Errorf("unexpected text: %v", err)
	}
}

func TestExecRunner_StdoutStreamed(t *testing.T) {
	var log, out bytes.Buffer
	r := system.NewExecRunner(&log)
	res, err := r.Run(context.Background(), system.Cmd{
		Name: "sh", Args: []string{"-c", "echo content-of-$(echo dump); echo error >&2"}, Stdout: &out,
	})
	if err != nil {
		t.Fatal(err)
	}
	if out.String() != "content-of-dump\n" {
		t.Errorf("Stdout = %q", out.String())
	}
	if len(res.Stdout) != 0 {
		t.Errorf("Result.Stdout must stay empty, got %q", res.Stdout)
	}
	if strings.Contains(log.String(), "content-of-dump") {
		t.Errorf("the standard output must never be logged: %q", log.String())
	}
}

func TestExecRunner_StdoutStreamedOnFailure(t *testing.T) {
	var out bytes.Buffer
	r := system.NewExecRunner(nil)
	_, err := r.Run(context.Background(), system.Cmd{
		Name: "sh", Args: []string{"-c", "echo start; echo cause >&2; exit 1"}, Stdout: &out,
	})
	var ee *system.ExitError
	if !errors.As(err, &ee) || ee.Code != 1 || !strings.Contains(ee.Stderr, "cause") {
		t.Fatalf("ExitError expected, got %v", err)
	}
	if out.String() != "start\n" {
		t.Errorf("Stdout = %q", out.String())
	}
}

func TestFake_HonoursStdout(t *testing.T) {
	f := systemtest.New(t)
	f.On("pg_dump", system.Result{Stdout: []byte("PGDMP")}, &system.ExitError{Code: 1})
	var out bytes.Buffer
	res, err := f.Run(context.Background(), system.Cmd{Name: "pg_dump", Stdout: &out})
	if err == nil {
		t.Fatal("error expected")
	}
	if out.String() != "PGDMP" || len(res.Stdout) != 0 {
		t.Errorf("out = %q, Result.Stdout = %q", out.String(), res.Stdout)
	}
}

// A Ctrl-C reaches the whole foreground group: a command that must finish has
// its commands in a group of their own.
func TestGroupRunner_OwnProcessGroup(t *testing.T) {
	group := func(r system.Runner) string {
		t.Helper()
		res, err := r.Run(context.Background(), system.Cmd{Name: "sh", Args: []string{"-c", "ps -o pgid= -p $$"}})
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(res.Stdout))
	}
	own := strconv.Itoa(syscall.Getpgrp())
	if got := group(system.NewExecRunner(nil)); got != own {
		t.Errorf("NewExecRunner: group %s, want %s", got, own)
	}
	if got := group(system.NewGroupRunner(nil)); got == own || got == "" {
		t.Errorf("NewGroupRunner: group %q, the one of the caller", got)
	}
}
