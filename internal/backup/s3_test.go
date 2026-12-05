package backup_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/backup"
	"github.com/basalith/basalith/internal/config"
)

func TestS3Key(t *testing.T) {
	b := backup.Backup{DB: "a", Path: "/var/lib/basalith/backups/a/a-20261102T150405Z.dump"}
	assert.Equal(t, "a/a-20261102T150405Z.dump", backup.S3Key("", b))
	assert.Equal(t, "night/a/a-20261102T150405Z.dump", backup.S3Key("night", b))
	assert.Equal(t, "night/x/a/a-20261102T150405Z.dump", backup.S3Key("/night/x/", b))
}

func TestParseEndpoint(t *testing.T) {
	cases := []struct {
		in     string
		host   string
		secure bool
		bad    bool
	}{
		{"s3.fr-par.scw.cloud", "s3.fr-par.scw.cloud", true, false},
		{"s3.example.com:9000", "s3.example.com:9000", true, false},
		{"https://s3.example.com", "s3.example.com", true, false},
		{"https://s3.example.com/", "s3.example.com", true, false},
		{"http://127.0.0.1:9000", "127.0.0.1:9000", false, false},
		{"HTTP://minio:9000", "minio:9000", false, false},
		{"ftp://x", "", false, true},
		{"https://x/path", "", false, true},
		{"https://", "", false, true},
	}
	for _, c := range cases {
		host, secure, err := backup.ParseEndpoint(c.in)
		if c.bad {
			assert.Error(t, err, c.in)
			continue
		}
		require.NoError(t, err, c.in)
		assert.Equal(t, c.host, host, c.in)
		assert.Equal(t, c.secure, secure, c.in)
	}
}

func TestNewS3_RequiresConfig(t *testing.T) {
	_, err := backup.NewS3(config.Config{})
	assert.Error(t, err)
}

func writeDump(t *testing.T, content string) backup.Backup {
	t.Helper()
	p := filepath.Join(t.TempDir(), "a", "a-20261102T150405Z.dump")
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(content), 0o640))
	return backup.Backup{DB: "a", Path: p, Size: int64(len(content))}
}

// Minimal S3 server: records the PUT request.
func TestS3_UploadRequest(t *testing.T) {
	var mu sync.Mutex
	var gotPath, gotType, gotBody string
	var gotLen int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodPut && strings.Count(r.URL.Path, "/") > 1 {
			b, _ := io.ReadAll(r.Body)
			gotPath, gotType, gotBody, gotLen = r.URL.Path, r.Header.Get("Content-Type"), string(b), mustInt(r.Header.Get("X-Amz-Decoded-Content-Length"))
			w.Header().Set("ETag", `"abc"`)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	u, err := backup.NewS3(config.Config{S3: config.S3Config{
		Endpoint: srv.URL, Bucket: "bkt", AccessKey: "AKIATESTACCESS", SecretKey: "sekret-value", Prefix: "night", Region: "us-east-1",
	}})
	require.NoError(t, err)
	b := writeDump(t, "PGDMP-content")
	require.NoError(t, u.Upload(context.Background(), b, strings.NewReader("PGDMP-content"), 13))
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, "/bkt/night/a/a-20261102T150405Z.dump", gotPath)
	assert.Equal(t, "application/octet-stream", gotType)
	assert.Contains(t, gotBody, "PGDMP-content") // over plain HTTP, the body is signed in chunks
	assert.Equal(t, int64(len("PGDMP-content")), gotLen)
}

func mustInt(s string) int64 {
	n, _ := strconv.ParseInt(s, 10, 64)
	return n
}

func TestS3_ErrorsNeverContainCredentials(t *testing.T) {
	const access, secret = "AKIATESTACCESS", "sekret-value"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		// A server that returns the credentials in its message.
		_, _ = io.WriteString(w, `<Error><Code>AccessDenied</Code><Message>key `+access+` and `+secret+` refused</Message></Error>`)
	}))
	defer srv.Close()
	u, err := backup.NewS3(config.Config{S3: config.S3Config{
		Endpoint: srv.URL, Bucket: "bkt", AccessKey: access, SecretKey: secret, Region: "us-east-1",
	}})
	require.NoError(t, err)
	err = u.Upload(context.Background(), writeDump(t, "x"), strings.NewReader("x"), 1)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), secret)
	assert.NotContains(t, err.Error(), access)
	assert.Contains(t, err.Error(), "refused")

	// Missing file: the error does not contain the credentials either.
	err = u.Upload(context.Background(), backup.Backup{DB: "a", Path: "/nul/part/a-20261102T150405Z.dump"}, nil, 0)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), secret)
}

func TestS3_UploadRejectsBadDB(t *testing.T) {
	u, err := backup.NewS3(config.Config{S3: config.S3Config{Endpoint: "x.example", Bucket: "b", AccessKey: "a", SecretKey: "s"}})
	require.NoError(t, err)
	assert.Error(t, u.Upload(context.Background(), backup.Backup{DB: "../x", Path: "/x"}, strings.NewReader("x"), 1))
}

func TestS3_ErrorKeepsChain(t *testing.T) {
	const access, secret = "AKIATESTACCESS", "sekret-value"
	u, err := backup.NewS3(config.Config{S3: config.S3Config{
		Endpoint: "http://127.0.0.1:1", Bucket: "bkt", AccessKey: access, SecretKey: secret, Region: "us-east-1",
	}})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = u.Upload(ctx, writeDump(t, "x"), strings.NewReader("x"), 1)
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
	assert.NotContains(t, err.Error(), secret)
	assert.NotContains(t, err.Error(), access)
}
