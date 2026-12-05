package release

import (
	"cmp"
	"context"
	"crypto/sha256"
	_ "embed"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

//go:embed cosign.pub
var publicKeyPEM []byte

// DefaultBaseURL is the address of the published versions.
const DefaultBaseURL = "https://github.com/Koumalabs/basalith/releases"

const (
	maxBinarySize = 200 << 20 // 200 MiB
	maxTextSize   = 1 << 20   // sums and signature: 1 MiB
)

// Fetcher downloads a version and verifies it.
type Fetcher struct {
	BaseURL string       // DefaultBaseURL if empty
	Client  *http.Client // defaultClient if nil
	PubPEM  []byte       // PublicKey if empty
}

// defaultClient bounds each download: a connection that no longer answers
// would otherwise keep the update lock until Ctrl-C. 10 min
// let the binary through (200 MiB at most) at 350 KiB/s; the headers
// must arrive within 1 min.
var defaultClient = &http.Client{Timeout: 10 * time.Minute, Transport: defaultTransport()}

func defaultTransport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = time.Minute
	return t
}

// Release is a verified version: its number ("vX.Y.Z") and its binary.
type Release struct {
	Version string
	Binary  []byte
}

var semverRe = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)$`)

// normalizeVersion validates an X.Y.Z number (no prerelease) and returns it as "vX.Y.Z".
func normalizeVersion(v string) (string, error) {
	if !semverRe.MatchString(v) {
		return "", fmt.Errorf("invalid version number: %q (expected X.Y.Z)", v)
	}
	return "v" + strings.TrimPrefix(v, "v"), nil
}

// FirstIPModeVersion is the first release that knows IP mode (a server with
// no domain, self-signed certificate on its IP). Older binaries would ask
// Let's Encrypt for an IP or reject the configuration, so upgrade refuses to
// install one on such a server. It MUST equal the first release that ships IP
// mode: no version is published yet, so this is the first one. Change it with
// the release if the number differs.
const FirstIPModeVersion = "v0.1.0"

// CompareVersions compares two X.Y.Z numbers: -1 if a < b, 0 if equal, 1 if a > b.
func CompareVersions(a, b string) (int, error) {
	pa, err := parseVersion(a)
	if err != nil {
		return 0, err
	}
	pb, err := parseVersion(b)
	if err != nil {
		return 0, err
	}
	for i := range pa {
		if c := cmp.Compare(pa[i], pb[i]); c != 0 {
			return c, nil
		}
	}
	return 0, nil
}

func parseVersion(v string) ([3]int, error) {
	var out [3]int
	m := semverRe.FindStringSubmatch(v)
	if m == nil {
		return out, fmt.Errorf("invalid version number: %q (expected X.Y.Z)", v)
	}
	for i := range out {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return out, fmt.Errorf("invalid version number: %q", v)
		}
		out[i] = n
	}
	return out, nil
}

// Fetch verifies checksums.txt, its signature and version.txt (see verified),
// then downloads the binary of goarch, and only returns the version
// once everything is verified. An empty version means the latest. The signed
// number protects against going back to an old version: the caller compares it
// with the installed version using CompareVersions.
func (f Fetcher) Fetch(ctx context.Context, version, goarch string) (Release, error) {
	var zero Release
	name, err := AssetName(goarch)
	if err != nil {
		return zero, err
	}
	if version != "" {
		if version, err = normalizeVersion(version); err != nil {
			return zero, err
		}
	}
	sums, served, err := f.verified(ctx, version)
	if err != nil {
		return zero, err
	}
	want, err := ChecksumFor(sums, name)
	if err != nil {
		return zero, err
	}
	bin, err := f.get(ctx, version, name, maxBinarySize)
	if err != nil {
		return zero, err
	}
	if sha256.Sum256(bin) != want {
		return zero, fmt.Errorf("incorrect checksum for %s: the downloaded binary does not match the signed version", name)
	}
	return Release{Version: served, Binary: bin}, nil
}

// verified downloads checksums.txt and its signature, verifies them, then reads
// version.txt (covered by the signature) and returns the sums and the served
// version. Fetch and Latest share this path: nothing else is read before.
func (f Fetcher) verified(ctx context.Context, version string) (sums []byte, served string, err error) {
	pub := f.PubPEM
	if len(pub) == 0 {
		pub = PublicKey
	}
	sums, err = f.get(ctx, version, "checksums.txt", maxTextSize)
	if err != nil {
		return nil, "", err
	}
	sig, err := f.get(ctx, version, "checksums.txt.sig", maxTextSize)
	if err != nil {
		return nil, "", err
	}
	if err := VerifySignature(sums, sig, pub); err != nil {
		return nil, "", err
	}
	vraw, err := f.getSigned(ctx, version, "version.txt", sums)
	if err != nil {
		return nil, "", err
	}
	served, err = normalizeVersion(strings.TrimSpace(string(vraw)))
	if err != nil {
		return nil, "", fmt.Errorf("version.txt unreadable: %w", err)
	}
	if version != "" && served != version {
		return nil, "", fmt.Errorf("the served version (%s) does not match the requested version (%s)", served, version)
	}
	return sums, served, nil
}

// getSigned reads a small file of the version and verifies its sum in
// sums (checksums.txt already authenticated).
func (f Fetcher) getSigned(ctx context.Context, version, name string, sums []byte) ([]byte, error) {
	want, err := ChecksumFor(sums, name)
	if err != nil {
		return nil, err
	}
	raw, err := f.get(ctx, version, name, maxTextSize)
	if err != nil {
		return nil, err
	}
	if sha256.Sum256(raw) != want {
		return nil, fmt.Errorf("incorrect checksum for %s: the file does not match the signed version", name)
	}
	return raw, nil
}

func (f Fetcher) url(version, name string) string {
	base := strings.TrimRight(f.BaseURL, "/")
	if base == "" {
		base = DefaultBaseURL
	}
	if version == "" {
		return base + "/latest/download/" + name
	}
	return base + "/download/v" + strings.TrimPrefix(version, "v") + "/" + name
}

// get reads a resource, refusing to read more than limit bytes. The
// errors quote the URL and the status, never the headers.
func (f Fetcher) get(ctx context.Context, version, name string, limit int64) ([]byte, error) {
	u := f.url(version, name)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("download of %s: invalid address", u)
	}
	req.Header.Set("User-Agent", "basalith")
	client := f.Client
	if client == nil {
		client = defaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		// url.Error already quotes the URL; we only keep the cause.
		return nil, fmt.Errorf("download of %s failed: %w", u, unwrapURLError(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download of %s: response %d", u, resp.StatusCode)
	}
	if resp.ContentLength > limit {
		return nil, fmt.Errorf("%s is too big (more than %d MiB)", u, limit>>20)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("reading %s was interrupted: %w", u, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s is too big (more than %d MiB)", u, limit>>20)
	}
	return data, nil
}

func unwrapURLError(err error) error {
	if ue, ok := err.(*url.Error); ok {
		return ue.Err
	}
	return err
}
