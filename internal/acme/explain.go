package acme

import (
	"context"
	"errors"
	"net/url"
	"strings"

	lacme "github.com/go-acme/lego/v5/acme"
)

const (
	fixPort80  = "Open 80/tcp in your hosting provider's firewall, then press Enter."
	fixDNS     = "Check at your registrar that the domain name has an A record pointing to this server's IP, wait for propagation, then press Enter."
	fixCAA     = "Allow letsencrypt.org in your domain's CAA record (or delete it), then press Enter."
	fixRate    = "Wait about an hour, then press Enter."
	fixTimeout = "Wait a moment, then run the command again; if it keeps happening, run sudo basalith doctor."
	fixOther   = "Run sudo basalith doctor and look at /var/log/basalith/install.log."

	detailUnreachable = "port 80 of this server is unreachable from the Internet"
	detailDNS         = "the domain name does not point to this server (domain not found or wrong IP address)"
	detailCAA         = "a CAA record forbids Let's Encrypt"
	detailRate        = "Let's Encrypt limits requests: try again in an hour"
	detailOther       = "Let's Encrypt refused the request"
)

// Explain translates an ACME error into a cause and an action, in English. The message
// never repeats the raw text of the error: no key can leak into it.
func Explain(err error) (detail, fix string) {
	if err == nil {
		return "", ""
	}
	if errors.Is(err, context.Canceled) {
		return "Certificate request canceled.", ""
	}
	// Before the exceeded timeout: a request to the authority that expires
	// is first of all an unreachable authority.
	var ue *UnreachableError
	if errors.As(err, &ue) {
		return explainUnreachable(ue.Directory)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "The certificate request took too long", fixTimeout
	}
	var pd *lacme.ProblemDetails
	if errors.As(err, &pd) && pd != nil {
		if d, f, ok := classifyProblem(pd); ok {
			return d, f
		}
	}
	if d, f, ok := classifyText(err.Error()); ok {
		return d, f
	}
	return detailOther, fixOther
}

// explainUnreachable: this server does not reach the authority. Neither port 80 nor
// the domain's DNS is to blame.
func explainUnreachable(directory string) (string, string) {
	host, name := directory, "the certificate authority"
	if u, err := url.Parse(directory); err == nil && u.Hostname() != "" {
		host = u.Hostname()
	}
	if h := strings.ToLower(host); h == "letsencrypt.org" || strings.HasSuffix(h, ".letsencrypt.org") {
		name = "Let's Encrypt"
	}
	detail := "this server cannot reach " + name + " (" + host + "): outgoing HTTPS connection blocked, this server's DNS down, or " + name + " unavailable"
	return detail, "Check this server's outgoing access: curl -sI " + directory + ", then press Enter."
}

func classifyProblem(pd *lacme.ProblemDetails) (string, string, bool) {
	switch pd.Type {
	case lacme.ConnectionErrorType:
		return detailUnreachable, fixPort80, true
	case lacme.DNSErrorType:
		return detailDNS, fixDNS, true
	case lacme.CaaErrorType:
		return detailCAA, fixCAA, true
	case lacme.RateLimitedErrorType:
		return detailRate, fixRate, true
	case lacme.UnauthorizedErrorType, lacme.IncorrectResponseErrorType:
		// Unexpected answer: the domain leads to another server or port
		// 80 does not reach the installer.
		low := strings.ToLower(pd.Detail)
		if strings.Contains(low, "invalid response") || strings.Contains(low, "incorrect") ||
			strings.Contains(low, "unexpected") || pd.Type == lacme.IncorrectResponseErrorType {
			return detailUnreachable, fixPort80, true
		}
	}
	return classifyText(pd.Type + " " + pd.Detail)
}

func classifyText(msg string) (string, string, bool) {
	low := strings.ToLower(msg)
	has := func(subs ...string) bool {
		for _, s := range subs {
			if strings.Contains(low, s) {
				return true
			}
		}
		return false
	}
	switch {
	case has("ratelimited", "too many", "rate limit"):
		return detailRate, fixRate, true
	case has("error:caa", "caa record"):
		return detailCAA, fixCAA, true
	case has("nxdomain", "no such host", "error:dns", "dns problem", "no valid a records", "no valid ip addresses"):
		return detailDNS, fixDNS, true
	case has("error:connection", "connection refused", "timeout during connect", "i/o timeout",
		"connection timed out", "no route to host", "network is unreachable", "deadline exceeded"):
		return detailUnreachable, fixPort80, true
	}
	return "", "", false
}
