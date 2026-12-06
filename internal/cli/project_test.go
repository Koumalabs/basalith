package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/engine"
)

type fakeService struct {
	calls []string
	creds engine.Credentials
	infos []engine.ProjectInfo
	err   error
}

func (f *fakeService) Create(_ context.Context, n string) (engine.Credentials, error) {
	f.calls = append(f.calls, "create "+n)
	if f.err != nil {
		return engine.Credentials{}, f.err
	}
	return f.creds, nil
}
func (f *fakeService) List(context.Context) ([]engine.ProjectInfo, error) {
	f.calls = append(f.calls, "list")
	return f.infos, f.err
}
func (f *fakeService) ResetPassword(_ context.Context, n string) (engine.Credentials, error) {
	f.calls = append(f.calls, "reset "+n)
	return f.creds, f.err
}
func (f *fakeService) Delete(_ context.Context, n string) error {
	f.calls = append(f.calls, "delete "+n)
	return f.err
}

func (f *fakeService) Replace(_ context.Context, n string, _ func(context.Context, string) error) (engine.AccountsReapplied, error) {
	f.calls = append(f.calls, "replace "+n)
	return engine.AccountsReapplied{}, f.err
}
func (f *fakeService) ConnectionURLs(n string) engine.Credentials {
	return engine.Credentials{DatabaseURL: "url-" + n + "-PASSWORD", DirectURL: "direct-" + n + "-PASSWORD"}
}

type result struct {
	out, err string
	code     int
	cleaned  int
	opened   int
}

func run(t *testing.T, f *fakeService, in string, args ...string) result {
	t.Helper()
	var r result
	var out, errb bytes.Buffer
	root := NewRootCommand(Deps{
		Out: &out, Err: &errb, In: strings.NewReader(in),
		Projects: func(context.Context) (ProjectService, func(), error) {
			r.opened++
			return f, func() { r.cleaned++ }, nil
		},
	})
	root.SetArgs(args)
	r.code = Run(context.Background(), root)
	r.out, r.err = out.String(), errb.String()
	return r
}

var testCreds = engine.Credentials{DatabaseURL: "postgresql://u1", DirectURL: "postgresql://u2"}

const notice = "Password shown only once: copy these two lines into Vercel (Settings → Environment Variables).\n"

func TestProjectCreate_Output(t *testing.T) {
	f := &fakeService{creds: testCreds}
	r := run(t, f, "", "project", "create", "pilot")
	assert.Equal(t, 0, r.code)
	assert.Equal(t, "DATABASE_URL=postgresql://u1\nDIRECT_URL=postgresql://u2\n", r.out)
	assert.Equal(t, notice, r.err)
	assert.Equal(t, []string{"create pilot"}, f.calls)
	assert.Equal(t, 1, r.cleaned)
}

func TestProjectCreate_ExtraArgs(t *testing.T) {
	f := &fakeService{creds: testCreds}
	r := run(t, f, "", "project", "create", "pilot", "command", "-v", "tic")
	assert.NotEqual(t, 0, r.code)
	assert.Empty(t, f.calls)
	assert.Empty(t, r.out)
}

func TestProjectCreate_ErrorPrintsNothingOnStdout(t *testing.T) {
	f := &fakeService{err: errors.New("boom")}
	r := run(t, f, "", "project", "create", "pilot")
	assert.Equal(t, 1, r.code)
	assert.Empty(t, r.out)
	assert.Equal(t, "Error: boom\n", r.err)
}

func TestProjectReset_Output(t *testing.T) {
	f := &fakeService{creds: testCreds}
	r := run(t, f, "", "project", "reset-password", "pilot")
	assert.Equal(t, 0, r.code)
	assert.Equal(t, "DATABASE_URL=postgresql://u1\nDIRECT_URL=postgresql://u2\n", r.out)
	assert.Equal(t, notice, r.err)
}

func TestProjectReset_CredentialsWithError(t *testing.T) {
	f := &fakeService{creds: testCreds, err: errors.New("session cut-off failed")}
	r := run(t, f, "", "project", "reset-password", "pilot")
	assert.Equal(t, 1, r.code)
	assert.Equal(t, "DATABASE_URL=postgresql://u1\nDIRECT_URL=postgresql://u2\n", r.out)
	assert.Equal(t, notice+"Error: session cut-off failed\n", r.err)
}

func TestProjectDelete_Confirmation(t *testing.T) {
	f := &fakeService{}
	r := run(t, f, "other\n", "project", "delete", "pilot")
	assert.Equal(t, 1, r.code)
	assert.Empty(t, f.calls)
	assert.Contains(t, r.err, "Type the project name to confirm: ")
	assert.Contains(t, r.err, "Canceled: nothing was deleted.\n")
	assert.Empty(t, r.out)

	f = &fakeService{}
	r = run(t, f, "pilot\r\n", "project", "delete", "pilot")
	assert.Equal(t, 0, r.code)
	assert.Equal(t, []string{"delete pilot"}, f.calls)
	assert.Equal(t, 1, r.cleaned)

	f = &fakeService{}
	r = run(t, f, "", "project", "delete", "pilot", "--confirm", "pilot")
	assert.Equal(t, 0, r.code)
	assert.Equal(t, []string{"delete pilot"}, f.calls)
	assert.NotContains(t, r.err, "Type the project")

	f = &fakeService{}
	r = run(t, f, "", "project", "delete", "pilot", "--confirm", "other")
	assert.Equal(t, 1, r.code)
	assert.Empty(t, f.calls)
}

func TestProjectDelete_EOFCancels(t *testing.T) {
	f := &fakeService{}
	r := run(t, f, "", "project", "delete", "pilot")
	assert.Equal(t, 1, r.code)
	assert.Empty(t, f.calls)
	assert.Contains(t, r.err, "Canceled: nothing was deleted.")
}

func TestProjectErrors_French(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{engine.ErrProjectExists, "Project pilot already exists.\n"},
		{engine.ErrProjectNotFound, "No project pilot.\n"},
		{engine.ErrNotAProject, "pilot is not a Basalith project.\n"},
		{fmt.Errorf("delete: %w", engine.ErrProjectNotFound), "No project pilot.\n"},
	} {
		r := run(t, &fakeService{err: tc.err}, "", "project", "create", "pilot")
		assert.Equal(t, 1, r.code)
		assert.Equal(t, tc.want, r.err)
	}
	r := run(t, &fakeService{err: engine.ValidateProjectName("Bad")}, "", "project", "create", "Bad")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "invalid project name")
	assert.NotContains(t, r.err, "Error:")
}

func TestProjectList(t *testing.T) {
	f := &fakeService{infos: []engine.ProjectInfo{
		{Name: "pilot", SizeBytes: 128 << 20, Connections: 3, Tables: 12},
		{Name: "x", SizeBytes: 8600000, Connections: 0, Tables: 1},
	}}
	r := run(t, f, "", "project", "list")
	assert.Equal(t, 0, r.code)
	lines := strings.Split(strings.TrimRight(r.out, "\n"), "\n")
	require.Len(t, lines, 3)
	assert.Equal(t, []string{"NAME", "SIZE", "CONNECTIONS", "TABLES"}, strings.Fields(lines[0]))
	assert.Equal(t, []string{"pilot", "128", "MB", "3", "12"}, strings.Fields(lines[1]))
	assert.Equal(t, []string{"x", "8.2", "MB", "0", "1"}, strings.Fields(lines[2]))
}

func TestProjectList_TablesUnknown(t *testing.T) {
	f := &fakeService{infos: []engine.ProjectInfo{{Name: "x", SizeBytes: 1, TablesUnknown: true}}}
	r := run(t, f, "", "project", "list")
	assert.Equal(t, 0, r.code)
	lines := strings.Split(strings.TrimRight(r.out, "\n"), "\n")
	require.Len(t, lines, 2)
	assert.Equal(t, "?", strings.Fields(lines[1])[len(strings.Fields(lines[1]))-1])
}

func TestProjectList_Empty(t *testing.T) {
	r := run(t, &fakeService{}, "", "project", "list")
	assert.Equal(t, "No projects. Create the first one: basalith project create <name>\n", r.out)
	assert.Equal(t, 0, r.code)
}

func TestVersion_DoesNotOpenService(t *testing.T) {
	r := run(t, &fakeService{}, "", "version")
	assert.Equal(t, 0, r.code)
	assert.Equal(t, 0, r.opened)
}

func TestFactoryError(t *testing.T) {
	var errb bytes.Buffer
	root := NewRootCommand(Deps{Out: &bytes.Buffer{}, Err: &errb, In: strings.NewReader(""),
		Projects: func(context.Context) (ProjectService, func(), error) { return nil, nil, errors.New("missing config") }})
	root.SetArgs([]string{"project", "list"})
	assert.Equal(t, 1, Run(context.Background(), root))
	assert.Equal(t, "Error: missing config\n", errb.String())
}

func TestFormatSize(t *testing.T) {
	for in, want := range map[int64]string{
		0: "0 B", 512: "512 B", 1023: "1023 B", 1024: "1.0 KB", 1536: "1.5 KB",
		10 * 1024: "10 KB", 8600000: "8.2 MB", 128 << 20: "128 MB",
		1023*1024 + 900: "1.0 MB", 5 << 30: "5.0 GB", 3 << 40: "3.0 TB", 2048 << 40: "2048 TB",
	} {
		assert.Equal(t, want, formatSize(in), "%d", in)
	}
}
