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
	calls     []string
	creds     engine.Credentials
	infos     []engine.ProjectInfo
	err       error
	cacheCred engine.CacheCredentials
}

func (f *fakeService) Create(_ context.Context, n string, opts engine.CreateOptions) (engine.Credentials, error) {
	if opts.Cache {
		f.calls = append(f.calls, "create "+n+" with cache")
	} else {
		f.calls = append(f.calls, "create "+n)
	}
	if f.err != nil {
		return engine.Credentials{}, f.err
	}
	return f.creds, nil
}
func (f *fakeService) AddCache(_ context.Context, n string) (engine.CacheCredentials, error) {
	f.calls = append(f.calls, "add-cache "+n)
	return f.cacheCred, f.err
}
func (f *fakeService) RemoveCache(_ context.Context, n string) error {
	f.calls = append(f.calls, "remove-cache "+n)
	return f.err
}
func (f *fakeService) ResetCachePassword(_ context.Context, n string) (engine.CacheCredentials, error) {
	f.calls = append(f.calls, "reset-cache "+n)
	return f.cacheCred, f.err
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

var testCacheCreds = engine.CacheCredentials{User: "pilot", Password: "C4chePw", URL: "rediss://pilot:C4chePw@vps-prod.exemple.fr:6380", KeyPrefix: "pilot:"}

const cacheNoticeLine = "Password shown only once: copy these lines into Vercel (Settings → Environment Variables). Every key must start with REDIS_KEY_PREFIX.\n"

func TestProjectCreate_WithCache(t *testing.T) {
	c := testCreds
	c.Cache = &testCacheCreds
	f := &fakeService{creds: c}
	r := run(t, f, "", "project", "create", "pilot", "--cache")
	assert.Equal(t, 0, r.code, r.err)
	assert.Equal(t, "DATABASE_URL=postgresql://u1\nDIRECT_URL=postgresql://u2\nREDIS_URL=rediss://pilot:C4chePw@vps-prod.exemple.fr:6380\nREDIS_KEY_PREFIX=pilot:\n", r.out)
	assert.Equal(t, cacheNoticeLine, r.err)
	assert.Equal(t, []string{"create pilot with cache"}, f.calls)
}

// The cache could not be added: the database credentials, the warning, and
// exit code 0 (the database exists).
func TestProjectCreate_CacheWarning(t *testing.T) {
	c := testCreds
	c.Warning = "The database is created, but its cache could not be added (Valkey did not answer). Add it from the console, or with sudo basalith project cache add pilot."
	f := &fakeService{creds: c}
	r := run(t, f, "", "project", "create", "pilot", "--cache")
	assert.Equal(t, 0, r.code)
	assert.Equal(t, "DATABASE_URL=postgresql://u1\nDIRECT_URL=postgresql://u2\n", r.out)
	assert.Equal(t, notice+"Warning: "+c.Warning+"\n", r.err)
}

func TestProjectCreate_CacheModuleOff(t *testing.T) {
	f := &fakeService{err: engine.ErrCacheOff}
	r := run(t, f, "", "project", "create", "pilot", "--cache")
	assert.Equal(t, 1, r.code)
	assert.Empty(t, r.out)
	assert.Equal(t, "The cache module is off. Turn it on first: sudo basalith module enable cache\n", r.err)
}

func TestProjectCacheAdd(t *testing.T) {
	f := &fakeService{cacheCred: testCacheCreds}
	r := run(t, f, "", "project", "cache", "add", "pilot")
	assert.Equal(t, 0, r.code, r.err)
	assert.Equal(t, "REDIS_URL=rediss://pilot:C4chePw@vps-prod.exemple.fr:6380\nREDIS_KEY_PREFIX=pilot:\n", r.out)
	assert.Equal(t, cacheNoticeLine, r.err)
	assert.Equal(t, []string{"add-cache pilot"}, f.calls)

	f = &fakeService{err: fmt.Errorf("add: %w", engine.ErrCacheExists)}
	r = run(t, f, "", "project", "cache", "add", "pilot")
	assert.Equal(t, 1, r.code)
	assert.Empty(t, r.out)
	assert.Equal(t, "Database pilot already has a cache. To change its password: sudo basalith project cache reset-password pilot\n", r.err)

	f = &fakeService{err: engine.ValidateCacheName("default")}
	r = run(t, f, "", "project", "cache", "add", "default")
	assert.Equal(t, 1, r.code)
	assert.Equal(t, "default cannot have a cache: the name default and the names starting with basalith are reserved for Valkey.\n", r.err)
}

func TestProjectCacheResetPassword(t *testing.T) {
	f := &fakeService{cacheCred: testCacheCreds}
	r := run(t, f, "", "project", "cache", "reset-password", "pilot")
	assert.Equal(t, 0, r.code, r.err)
	assert.Equal(t, "REDIS_URL=rediss://pilot:C4chePw@vps-prod.exemple.fr:6380\nREDIS_KEY_PREFIX=pilot:\n", r.out)
	assert.Equal(t, []string{"reset-cache pilot"}, f.calls)

	f = &fakeService{err: fmt.Errorf("x: %w", engine.ErrCacheNotFound)}
	r = run(t, f, "", "project", "cache", "reset-password", "pilot")
	assert.Equal(t, 1, r.code)
	assert.Equal(t, "Database pilot has no cache. To add one: sudo basalith project cache add pilot\n", r.err)
}

// A partial reset: the new URL is printed, and the warning with it.
func TestProjectCacheResetPassword_Partial(t *testing.T) {
	c := testCacheCreds
	c.Warning = "The new cache password works, but a follow-up step failed."
	f := &fakeService{cacheCred: c}
	r := run(t, f, "", "project", "cache", "reset-password", "pilot")
	assert.Equal(t, 0, r.code, r.err)
	assert.Equal(t, "REDIS_URL=rediss://pilot:C4chePw@vps-prod.exemple.fr:6380\nREDIS_KEY_PREFIX=pilot:\n", r.out)
	assert.Equal(t, "Warning: "+c.Warning+"\n"+cacheNoticeLine, r.err)
}

func TestRemoveCache_NeedsConfirm(t *testing.T) {
	f := &fakeService{}
	r := run(t, f, "other\n", "project", "cache", "remove", "pilot")
	assert.Equal(t, 1, r.code)
	assert.Equal(t, "Type the database name to remove its cache and its keys: Canceled: nothing was removed.\n", r.err)
	assert.Empty(t, f.calls)
	assert.Zero(t, r.opened, "the engine is not opened before the confirmation")

	r = run(t, f, "", "project", "cache", "remove", "pilot") // EOF
	assert.Equal(t, 1, r.code)
	assert.Empty(t, f.calls)

	r = run(t, f, "pilot\n", "project", "cache", "remove", "pilot")
	assert.Equal(t, 0, r.code, r.err)
	assert.Equal(t, "Type the database name to remove its cache and its keys: Cache of pilot removed.\n", r.err)
	assert.Equal(t, []string{"remove-cache pilot"}, f.calls)

	f = &fakeService{}
	r = run(t, f, "", "project", "cache", "remove", "pilot", "--confirm", "pilot")
	assert.Equal(t, 0, r.code)
	assert.Equal(t, []string{"remove-cache pilot"}, f.calls)
}

// The database is deleted, its cache will follow: exit 0 with a warning.
func TestProjectDelete_CachePending(t *testing.T) {
	f := &fakeService{err: fmt.Errorf("delete project pilot: %w (Valkey did not answer): Basalith removes its cache user and keys as soon as Valkey answers again", engine.ErrCacheDeletePending)}
	r := run(t, f, "", "project", "delete", "pilot", "--confirm", "pilot")
	assert.Equal(t, 0, r.code)
	assert.Contains(t, r.err, "Warning: ")
	assert.Contains(t, r.err, "as soon as Valkey answers again")
}

func TestProjectList_CacheColumn(t *testing.T) {
	f := &fakeService{infos: []engine.ProjectInfo{
		{Name: "a", Cache: true}, {Name: "b"}, {Name: "c", CacheUnknown: true},
	}}
	r := run(t, f, "", "project", "list")
	assert.Equal(t, 0, r.code)
	lines := strings.Split(strings.TrimRight(r.out, "\n"), "\n")
	require.Len(t, lines, 4)
	assert.Equal(t, []string{"NAME", "SIZE", "CONNECTIONS", "TABLES", "CACHE"}, strings.Fields(lines[0]))
	for i, want := range []string{"yes", "no", "?"} {
		fields := strings.Fields(lines[i+1])
		assert.Equal(t, want, fields[len(fields)-1])
	}
}
