// Package acme obtains a Let's Encrypt certificate by HTTP-01 on port 80,
// also serves as the real test "is port 80 reachable from the Internet", and
// decides on renewal.
package acme

import (
	"context"
	"crypto"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	lacme "github.com/go-acme/lego/v5/acme"
	"github.com/go-acme/lego/v5/certcrypto"
	"github.com/go-acme/lego/v5/certificate"
	"github.com/go-acme/lego/v5/challenge/http01"
	"github.com/go-acme/lego/v5/lego"
	"github.com/go-acme/lego/v5/registration"

	"github.com/basalith/basalith/internal/system"
)

// StagingDirectory is the Let's Encrypt test ACME directory.
const StagingDirectory = lego.DirectoryURLLetsEncryptStaging

// renewBefore: we renew when less than this duration remains.
const renewBefore = 30 * 24 * time.Hour

const accountKeyFile = "account.key"

// Options configures the ACME client.
type Options struct {
	// Directory is Let's Encrypt production if empty.
	Directory string
	// CACertPEM trusts an extra authority: tests (Pebble) only.
	CACertPEM []byte
	Email     string
	// AccountDir contains one subfolder per authority, with the ACME account key (0600).
	AccountDir string
	// Files writes the account key; zero in production, Root in the tests.
	Files system.Files
	// HTTPPort is "80" if empty.
	HTTPPort string
}

type user struct {
	email string
	key   crypto.Signer
	reg   *lacme.ExtendedAccount
}

func (u *user) GetEmail() string                        { return u.email }
func (u *user) GetRegistration() *lacme.ExtendedAccount { return u.reg }
func (u *user) GetPrivateKey() crypto.Signer            { return u.key }

var _ registration.User = (*user)(nil)

// keyDir gives the account key folder: one subfolder per authority
// (host[:port] of the directory), to never share a key between staging
// and production.
func keyDir(accountDir, directory string) (string, error) {
	if accountDir == "" {
		return "", errors.New("ACME account folder not specified")
	}
	u, err := url.Parse(directory)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("invalid ACME directory: %q", directory)
	}
	name := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-':
			return r
		}
		return '_'
	}, u.Host)
	return filepath.Join(accountDir, name), nil
}

// loadOrCreateKey rereads the account key, or creates it. Folder 0700 and
// file 0600 root:root, written atomically by system.Files.
func loadOrCreateKey(f system.Files, dir string) (crypto.Signer, error) {
	path := filepath.Join(dir, accountKeyFile)
	if data, err := f.Read(path); err == nil {
		key, err := certcrypto.ParsePEMPrivateKey(data)
		if err != nil {
			return nil, fmt.Errorf("ACME account key unreadable (%s): %w", path, err)
		}
		return key, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	if err := f.MkdirAll(dir, 0o700, "root", "root"); err != nil {
		return nil, err
	}
	key, err := certcrypto.GeneratePrivateKey(certcrypto.EC256)
	if err != nil {
		return nil, err
	}
	if err := f.Write(path, certcrypto.PEMEncode(key), 0o600, "root", "root"); err != nil {
		return nil, err
	}
	return key, nil
}

func (o Options) directory() string {
	if o.Directory == "" {
		return lego.DirectoryURLLetsEncrypt
	}
	return o.Directory
}

func (o Options) port() string {
	if o.HTTPPort == "" {
		return "80"
	}
	return o.HTTPPort
}

// Obtain obtains a certificate for domain. The HTTP-01 server listens on
// :HTTPPort only for the duration of the call; ctx interrupts it.
func Obtain(ctx context.Context, o Options, domain string) (certPEM, keyPEM []byte, notAfter time.Time, err error) {
	if domain == "" {
		return nil, nil, time.Time{}, errors.New("empty domain name")
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, time.Time{}, err
	}
	kd, err := keyDir(o.AccountDir, o.directory())
	if err != nil {
		return nil, nil, time.Time{}, err
	}
	key, err := loadOrCreateKey(o.Files, kd)
	if err != nil {
		return nil, nil, time.Time{}, err
	}
	u := &user{email: o.Email, key: key}

	cfg := lego.NewConfig(u)
	cfg.CADirURL = o.directory()
	if len(o.CACertPEM) > 0 {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(o.CACertPEM) {
			return nil, nil, time.Time{}, errors.New("invalid authority certificate (CACertPEM)")
		}
		tr, ok := cfg.HTTPClient.Transport.(*http.Transport)
		if !ok || tr.TLSClientConfig == nil {
			return nil, nil, time.Time{}, errors.New("unexpected HTTP transport")
		}
		tr.TLSClientConfig.RootCAs = pool
	}
	// NewClient reads the directory without ctx: it is bounded by the HTTP client timeout.
	// Its errors all come from reading the directory.
	client, err := lego.NewClient(cfg)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, time.Time{}, ctx.Err()
		}
		return nil, nil, time.Time{}, &UnreachableError{Directory: o.directory(), Err: err}
	}
	if err = client.Challenge.SetHTTP01Provider(http01.NewProviderServer("", o.port())); err != nil {
		return nil, nil, time.Time{}, err
	}
	// An account already known to the authority is simply found again by its key.
	reg, err := client.Registration.Register(ctx, registration.RegisterOptions{TermsOfServiceAgreed: true})
	if err != nil {
		return nil, nil, time.Time{}, classifyReach(ctx, o.directory(), err)
	}
	u.reg = reg

	res, err := client.Certificate.Obtain(ctx, certificate.ObtainRequest{
		Domains: []string{domain},
		Bundle:  true,
		KeyType: certcrypto.EC256,
	})
	if err != nil {
		return nil, nil, time.Time{}, classifyReach(ctx, o.directory(), err)
	}
	if res == nil || len(res.Certificate) == 0 {
		return nil, nil, time.Time{}, errors.New("Let's Encrypt returned no certificate")
	}
	certs, err := certcrypto.ParsePEMBundle(res.Certificate)
	if err != nil || len(certs) == 0 {
		return nil, nil, time.Time{}, fmt.Errorf("received certificate unreadable: %w", err)
	}
	return res.Certificate, res.PrivateKey, certs[0].NotAfter, nil
}

// UnreachableError: this server could not reach the ACME authority itself
// (server DNS, outgoing connection, authority down). This is not a
// failure of the domain validation, which the authority reports differently.
type UnreachableError struct {
	Directory string // URL of the ACME directory
	Err       error
}

func (e *UnreachableError) Error() string {
	return "ACME authority unreachable (" + e.Directory + "): " + e.Err.Error()
}

func (e *UnreachableError) Unwrap() error { return e.Err }

// classifyReach returns ctx.Err() if ctx is done, and wraps in an
// *UnreachableError a transport error towards the directory host: in
// HTTP-01, this client only talks to the authority; validation failures
// come, for their part, as an answer from the authority (ProblemDetails).
func classifyReach(ctx context.Context, directory string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		got, perr := url.Parse(ue.URL)
		want, derr := url.Parse(directory)
		if perr == nil && derr == nil && got.Hostname() != "" && strings.EqualFold(got.Hostname(), want.Hostname()) {
			return &UnreachableError{Directory: directory, Err: err}
		}
	}
	return err
}

// CheckReachable obtains a test certificate (staging directory, unless
// o.Directory is provided): this is the real test of port 80 from the Internet.
// The certificate is thrown away.
func CheckReachable(ctx context.Context, o Options, domain string) error {
	if o.Directory == "" {
		o.Directory = StagingDirectory
	}
	_, _, _, err := Obtain(ctx, o, domain)
	return err
}

// Install writes fullchain.pem (0644 root:root) and privkey.pem
// (0640 root:basalith-pgbouncer) in dir (0750 root:basalith-pgbouncer), atomically.
func Install(f system.Files, dir string, certPEM, keyPEM []byte) error {
	if err := f.MkdirAll(dir, 0o750, "root", "basalith-pgbouncer"); err != nil {
		return err
	}
	if err := f.Write(filepath.Join(dir, "privkey.pem"), keyPEM, 0o640, "root", "basalith-pgbouncer"); err != nil {
		return err
	}
	return f.Write(filepath.Join(dir, "fullchain.pem"), certPEM, 0o644, "root", "root")
}

// NeedsRenewal says whether less than 30 days remain on the certificate, and gives its end of validity.
func NeedsRenewal(certPEM []byte, now time.Time) (bool, time.Time, error) {
	certs, err := certcrypto.ParsePEMBundle(certPEM)
	if err != nil || len(certs) == 0 {
		return false, time.Time{}, fmt.Errorf("certificate unreadable: %w", err)
	}
	notAfter := certs[0].NotAfter
	return notAfter.Sub(now) < renewBefore, notAfter, nil
}
