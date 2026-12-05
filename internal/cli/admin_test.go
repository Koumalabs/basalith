package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/auth"
	"github.com/basalith/basalith/internal/store"
)

type fakeAdmins struct {
	calls []string
	err   error
}

func (f *fakeAdmins) CreateAdmin(_ context.Context, e, p string) error {
	f.calls = append(f.calls, "create "+e+" "+p)
	return f.err
}
func (f *fakeAdmins) SetAdminPassword(_ context.Context, e, p string) error {
	f.calls = append(f.calls, "reset "+e+" "+p)
	return f.err
}

func runAdmin(t *testing.T, f *fakeAdmins, in string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	var out, errb bytes.Buffer
	cmd := NewRootCommand(Deps{Out: &out, Err: &errb, In: strings.NewReader(in),
		Admins: func(context.Context) (AdminService, func(), error) { return f, func() {}, nil }})
	cmd.SetArgs(append([]string{"admin"}, args...))
	err = cmd.Execute()
	return out.String(), errb.String(), err
}

func TestAdminCreate_Stdin(t *testing.T) {
	f := &fakeAdmins{}
	out, _, err := runAdmin(t, f, "solid-password\n", "create", "a@b.c")
	require.NoError(t, err)
	assert.Equal(t, []string{"create a@b.c solid-password"}, f.calls)
	assert.Equal(t, "Account a@b.c created.\n", out)
}

func TestAdminReset_Stdin(t *testing.T) {
	f := &fakeAdmins{}
	out, _, err := runAdmin(t, f, "solid-password\r\n", "reset-password", "a@b.c")
	require.NoError(t, err)
	assert.Equal(t, []string{"reset a@b.c solid-password"}, f.calls)
	assert.Equal(t, "Password of a@b.c changed; their sessions were signed out.\n", out)
}

func TestAdminCreate_ExtraArgs(t *testing.T) {
	f := &fakeAdmins{}
	_, _, err := runAdmin(t, f, "solid-password\n", "create", "a@b.c", "x")
	require.Error(t, err)
	assert.Empty(t, f.calls)
}

func msgOf(t *testing.T, err error) string {
	t.Helper()
	var ee *ExitError
	require.ErrorAs(t, err, &ee)
	assert.Equal(t, 1, ee.Code)
	return ee.Msg
}

func TestAdmin_ErrorsFrench(t *testing.T) {
	long := "solid-password\n"
	f := &fakeAdmins{err: fmt.Errorf("x: %w", store.ErrAdminExists)}
	_, _, err := runAdmin(t, f, long, "create", "a@b.c")
	assert.Equal(t, "Account a@b.c already exists.", msgOf(t, err))

	f = &fakeAdmins{err: store.ErrAdminNotFound}
	_, _, err = runAdmin(t, f, long, "reset-password", "a@b.c")
	assert.Equal(t, "No account a@b.c.", msgOf(t, err))

	f = &fakeAdmins{err: fmt.Errorf("w: %w", auth.ErrPasswordTooShort)}
	_, _, err = runAdmin(t, f, long, "create", "a@b.c")
	assert.Equal(t, "Password too short: 12 characters minimum.", msgOf(t, err))

	// Too short detected locally, without opening the service.
	f = &fakeAdmins{}
	_, _, err = runAdmin(t, f, "court\n", "create", "a@b.c")
	assert.Equal(t, "Password too short: 12 characters minimum.", msgOf(t, err))
	_, _, err = runAdmin(t, f, "", "create", "a@b.c")
	assert.Equal(t, "Password too short: 12 characters minimum.", msgOf(t, err))
	assert.Empty(t, f.calls)

	_, _, err = runAdmin(t, f, long, "create", "not-an-email")
	assert.Equal(t, "Invalid email address: not-an-email.", msgOf(t, err))
	assert.Empty(t, f.calls)
}

func TestAdmin_NoPasswordEcho(t *testing.T) {
	f := &fakeAdmins{err: fmt.Errorf("failure with solid-password inside")}
	out, errs, err := runAdmin(t, f, "solid-password\n", "create", "a@b.c")
	require.Error(t, err)
	msg := msgOf(t, err)
	assert.NotContains(t, out+errs+err.Error()+msg, "solid-password")
	assert.Contains(t, msg, "********")
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("boom") }

func TestAdmin_ReadError(t *testing.T) {
	var errb bytes.Buffer
	cmd := NewRootCommand(Deps{Out: io.Discard, Err: &errb, In: errReader{},
		Admins: func(context.Context) (AdminService, func(), error) { t.Fatal("must not open"); return nil, nil, nil }})
	cmd.SetArgs([]string{"admin", "create", "a@b.c"})
	assert.Equal(t, "Error: could not read the password", msgOf(t, cmd.Execute()))
}

func seq(entries ...string) func() ([]byte, error) {
	i := 0
	return func() ([]byte, error) { i++; return []byte(entries[i-1]), nil }
}

func TestPromptTwice(t *testing.T) {
	var errb bytes.Buffer
	pw, err := promptTwice(context.Background(), &errb, seq("solid-password", "solid-password"), func() {})
	require.NoError(t, err)
	assert.Equal(t, "solid-password", pw)
	assert.Contains(t, errb.String(), "Password (12 characters minimum): ")
	assert.Contains(t, errb.String(), "Once more: ")

	_, err = promptTwice(context.Background(), io.Discard, seq("solid-password", "another-long-one"), func() {})
	assert.Equal(t, "The two passwords do not match.", msgOf(t, err))

	errb.Reset()
	_, err = promptTwice(context.Background(), &errb, seq("court"), func() {})
	assert.Equal(t, "Password too short: 12 characters minimum.", msgOf(t, err))
	assert.NotContains(t, errb.String(), "Once more")
}

func TestPromptTwice_Cancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	block := make(chan struct{})
	defer close(block)
	restored := false
	go func() { time.Sleep(20 * time.Millisecond); cancel() }()
	done := make(chan error, 1)
	go func() {
		_, err := promptTwice(ctx, io.Discard, func() ([]byte, error) { <-block; return nil, nil }, func() { restored = true })
		done <- err
	}()
	select {
	case err := <-done:
		var ee *ExitError
		require.ErrorAs(t, err, &ee)
		assert.Equal(t, 130, ee.Code)
		assert.Equal(t, "Canceled.", ee.Msg)
		assert.True(t, restored)
	case <-time.After(2 * time.Second):
		t.Fatal("the input was not interrupted")
	}
}

func TestVersion_DoesNotOpenAdmins(t *testing.T) {
	var out bytes.Buffer
	cmd := NewRootCommand(Deps{Out: &out, Err: io.Discard,
		Admins: func(context.Context) (AdminService, func(), error) {
			t.Fatal("must not open the accounts")
			return nil, nil, nil
		}})
	cmd.SetArgs([]string{"version"})
	require.NoError(t, cmd.Execute())
}
