package engine

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var verifierRe = regexp.MustCompile(`^[A-Za-z0-9+/=$:-]+$`)

// scramLiteral returns the SCRAM verifier of the password as an
// SQL string literal, ready for "PASSWORD ...". The password itself
// never appears in it.
func scramLiteral(password string) (string, error) {
	verifier, err := scramVerifier(password)
	if err != nil {
		return "", err
	}
	// A verifier contains only these characters: any other is an anomaly.
	if !verifierRe.MatchString(verifier) {
		return "", errors.New("unexpected SCRAM verifier")
	}
	return "'" + verifier + "'", nil
}

// ScramLiteral is scramLiteral for a command that talks to Postgres itself
// (install.RotatePasswords).
func ScramLiteral(password string) (string, error) { return scramLiteral(password) }

const scramIterations = 4096

// scramVerifier computes client-side the SCRAM-SHA-256 verifier of a
// password (RFC 5802 / 7677, Postgres format). Role passwords are
// never sent to Postgres in clear: they must not reach its logs.
func scramVerifier(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("SCRAM salt: %w", err)
	}
	return scramVerifierWithSalt(password, salt)
}

func scramVerifierWithSalt(password string, salt []byte) (string, error) {
	stored, server, err := scramKeys(password, salt, scramIterations)
	if err != nil {
		return "", err
	}
	b := base64.StdEncoding.EncodeToString
	return fmt.Sprintf("SCRAM-SHA-256$%d:%s$%s:%s", scramIterations, b(salt), b(stored), b(server)), nil
}

// scramKeys computes StoredKey and ServerKey (RFC 5802).
func scramKeys(password string, salt []byte, iterations int) (stored, server []byte, err error) {
	salted, err := pbkdf2.Key(sha256.New, password, salt, iterations, sha256.Size)
	if err != nil {
		return nil, nil, fmt.Errorf("SCRAM derivation: %w", err)
	}
	mac := func(key []byte, msg string) []byte {
		h := hmac.New(sha256.New, key)
		h.Write([]byte(msg))
		return h.Sum(nil)
	}
	st := sha256.Sum256(mac(salted, "Client Key"))
	return st[:], mac(salted, "Server Key"), nil
}

// maxScramIterations bounds the cost of a check against an arbitrary
// verifier read from pg_authid.
const maxScramIterations = 1 << 20

// scramMatches says whether verifier (Postgres format "SCRAM-SHA-256$<iter>:<salt>$<StoredKey>:<ServerKey>")
// matches the password. ok is false if verifier is not a
// readable SCRAM-SHA-256 verifier.
func scramMatches(verifier, password string) (match, ok bool, err error) {
	rest, found := strings.CutPrefix(verifier, "SCRAM-SHA-256$")
	if !found {
		return false, false, nil
	}
	params, keys, found := strings.Cut(rest, "$")
	if !found {
		return false, false, nil
	}
	iterStr, saltB64, found := strings.Cut(params, ":")
	if !found {
		return false, false, nil
	}
	storedB64, serverB64, found := strings.Cut(keys, ":")
	if !found {
		return false, false, nil
	}
	iterations, perr := strconv.Atoi(iterStr)
	dec := base64.StdEncoding.DecodeString
	salt, serr := dec(saltB64)
	wantStored, sterr := dec(storedB64)
	wantServer, sverr := dec(serverB64)
	if perr != nil || serr != nil || sterr != nil || sverr != nil ||
		iterations < 1 || iterations > maxScramIterations || len(salt) == 0 ||
		len(wantStored) != sha256.Size || len(wantServer) != sha256.Size {
		return false, false, nil
	}
	stored, server, err := scramKeys(password, salt, iterations)
	if err != nil {
		return false, true, err
	}
	eq := subtle.ConstantTimeCompare(stored, wantStored) & subtle.ConstantTimeCompare(server, wantServer)
	return eq == 1, true, nil
}
