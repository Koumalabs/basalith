package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"path/filepath"
	"strings"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/system"
)

// Uploader sends a local backup to remote storage.
type Uploader interface {
	// Upload sends size bytes read from r (the descriptor written by Run, never
	// the file path). b is only used to name the object.
	Upload(ctx context.Context, b Backup, r io.Reader, size int64) error
}

type s3Uploader struct {
	client  *minio.Client
	bucket  string
	prefix  string
	secrets []string
}

// ParseEndpoint splits the host (with optional port) and the TLS. The endpoint can
// be "host[:port]" (TLS on) or "http(s)://host[:port]": the scheme
// decides, and "http://" turns TLS off. A path is refused.
func ParseEndpoint(endpoint string) (host string, secure bool, err error) {
	endpoint = strings.TrimSpace(endpoint)
	if !strings.Contains(endpoint, "://") {
		if endpoint == "" || strings.ContainsAny(endpoint, "/?#@") {
			return "", false, errors.New("invalid S3 endpoint: expected host[:port] or https://host[:port]")
		}
		return endpoint, true, nil
	}
	u, perr := url.Parse(endpoint)
	if perr != nil {
		return "", false, errors.New("S3 endpoint unreadable")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		secure = true
	case "http":
	default:
		return "", false, fmt.Errorf("S3 endpoint: scheme %q not supported (http or https)", u.Scheme)
	}
	if u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.User != nil {
		return "", false, errors.New("invalid S3 endpoint: expected host[:port] or https://host[:port], without a path")
	}
	return u.Host, secure, nil
}

// S3Key is the object key: <prefix>/<database>/<file>, without a leading "/".
func S3Key(prefix string, b Backup) string {
	return strings.TrimPrefix(path.Join(strings.Trim(prefix, "/"), b.DB, filepath.Base(b.Path)), "/")
}

// NewS3 prepares the upload to the S3 storage of the configuration. The endpoint
// can carry its scheme ("http://…" turns TLS off); without a scheme, TLS
// is on. The region is optional (empty: detected by the client).
func NewS3(c config.Config) (Uploader, error) {
	s := c.S3
	if !s.Enabled() {
		return nil, errors.New("S3 storage not configured")
	}
	host, secure, err := ParseEndpoint(s.Endpoint)
	if err != nil {
		return nil, err
	}
	cl, err := minio.New(host, &minio.Options{
		Creds:  credentials.NewStaticV4(s.AccessKey, s.SecretKey, ""),
		Secure: secure,
		Region: s.Region,
	})
	if err != nil {
		return nil, errors.New(system.Redact(err.Error(), []string{s.SecretKey, s.AccessKey}))
	}
	return &s3Uploader{client: cl, bucket: s.Bucket, prefix: s.Prefix, secrets: []string{s.SecretKey, s.AccessKey}}, nil
}

// redactedError masks the credentials in its text and keeps the chain:
// errors.Is(err, context.Canceled) stays true.
type redactedError struct {
	msg string
	err error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.err }

func (u *s3Uploader) redact(err error) error {
	return &redactedError{msg: system.Redact(err.Error(), u.secrets), err: err}
}

func (u *s3Uploader) Upload(ctx context.Context, b Backup, r io.Reader, size int64) error {
	if err := checkDB(b.DB); err != nil {
		return err
	}
	if r == nil {
		return errors.New("no data to upload")
	}
	_, err := u.client.PutObject(ctx, u.bucket, S3Key(u.prefix, b), r, size, minio.PutObjectOptions{
		ContentType: "application/octet-stream",
	})
	if err != nil {
		return u.redact(err)
	}
	return nil
}
