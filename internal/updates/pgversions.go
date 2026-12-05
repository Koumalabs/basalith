package updates

// Postgres versions feed: https://www.postgresql.org/versions.json
// (taken on 2026-11-15, example in testdata/versions.json).
//
// It is a JSON list of objects, one per major version, for example:
//
//	{"current": true, "eolDate": "2030-11-14", "firstRelDate": "2025-09-25",
//	 "latestMinor": "7", "major": "18", "relDate": "2026-11-12", "supported": true}
//
// Fields read, all strings:
//   - major: the major ("18"; "9.6" before 10, never compared here);
//   - latestMinor: the last minor number alone ("7" for 18.7);
//   - eolDate: the end of support, YYYY-MM-DD.
//
// The other fields are ignored. The feed is not signed: it only produces
// findings, never an action.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"regexp"
	"strconv"
	"time"
)

// PGVersionsURL is the only postgresql.org address contacted.
const PGVersionsURL = "https://www.postgresql.org/versions.json"

// maxPGVersionsSize bounds the response (4.5 KiB in 2026).
const maxPGVersionsSize = 1 << 20

var (
	majorRe = regexp.MustCompile(`^[1-9]\d{0,3}$`)
	minorRe = regexp.MustCompile(`^\d{1,4}$`)
)

type pgVersion struct {
	Major       string `json:"major"`
	LatestMinor string `json:"latestMinor"`
	EOLDate     string `json:"eolDate"`
}

// ParsePGVersions reads the feed and returns, for major, the latest
// full version ("18.7") and the end-of-support date (midnight UTC). Error
// messages never repeat the content received.
func ParsePGVersions(raw []byte, major int) (latest string, eol time.Time, err error) {
	if major <= 0 {
		return "", time.Time{}, errors.New("Postgres versions: invalid major")
	}
	var list []pgVersion
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&list); err != nil {
		return "", time.Time{}, errors.New("Postgres versions: feed unreadable")
	}
	if _, err := dec.Token(); err != io.EOF {
		return "", time.Time{}, errors.New("Postgres versions: content after the list")
	}
	want := strconv.Itoa(major)
	var found *pgVersion
	for i := range list {
		if list[i].Major != want {
			continue
		}
		if found != nil {
			return "", time.Time{}, fmt.Errorf("Postgres versions: major %d appears twice", major)
		}
		found = &list[i]
	}
	if found == nil {
		return "", time.Time{}, fmt.Errorf("Postgres versions: major %d is missing from the feed", major)
	}
	if !majorRe.MatchString(found.Major) || !minorRe.MatchString(found.LatestMinor) {
		return "", time.Time{}, fmt.Errorf("Postgres versions: latest minor of %d unreadable", major)
	}
	eol, err = time.Parse(time.DateOnly, found.EOLDate)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("Postgres versions: end of support of %d unreadable", major)
	}
	minor, _ := strconv.Atoi(found.LatestMinor)
	return fmt.Sprintf("%d.%d", major, minor), eol, nil
}

// pgClient bounds the reading of the feed: connection and response.
// No proxy taken from the environment, and no redirect to another
// host (postgresql.org answers directly).
var pgClient = &http.Client{Timeout: 30 * time.Second, Transport: pgTransport(), CheckRedirect: sameHostOnly}

func pgTransport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	t.ResponseHeaderTimeout = 20 * time.Second
	return t
}

// sameHostOnly refuses a redirect that changes host or scheme, and
// more than 3 hops.
func sameHostOnly(req *http.Request, via []*http.Request) error {
	first := via[0].URL
	if req.URL.Scheme != first.Scheme || req.URL.Host != first.Host {
		return fmt.Errorf("redirect to another host refused (%s)", req.URL.Host)
	}
	if len(via) > 3 {
		return errors.New("too many redirects")
	}
	return nil
}

// FetchPGVersions reads PGVersionsURL: GET without cookie or parameter,
// "User-Agent: basalith", 1 MiB at most. nil client: default timeouts
// (30 s overall).
func FetchPGVersions(ctx context.Context, client *http.Client) ([]byte, error) {
	return FetchPGVersionsFrom(ctx, client, PGVersionsURL)
}

// FetchPGVersionsFrom is FetchPGVersions toward another address (tests).
// Errors quote the address and the status, never the body received.
func FetchPGVersionsFrom(ctx context.Context, client *http.Client, url string) ([]byte, error) {
	if client == nil {
		client = pgClient
	} else {
		c := *client // the redirect rule also applies to a supplied client
		c.CheckRedirect = sameHostOnly
		client = &c
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("reading %s: invalid address", url)
	}
	req.Header.Set("User-Agent", "basalith")
	resp, err := client.Do(req)
	if err != nil {
		// url.Error already quotes the address; we keep only the cause.
		var ue *neturl.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("reading %s failed: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("reading %s: response %d", url, resp.StatusCode)
	}
	if resp.ContentLength > maxPGVersionsSize {
		return nil, fmt.Errorf("%s is too big (over 1 MiB)", url)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxPGVersionsSize+1))
	if err != nil {
		return nil, fmt.Errorf("reading %s interrupted", url)
	}
	if len(data) > maxPGVersionsSize {
		return nil, fmt.Errorf("%s is too big (over 1 MiB)", url)
	}
	return data, nil
}
