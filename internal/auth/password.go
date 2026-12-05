// Package auth covers password hashing and login rate limiting.
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

const (
	memoryKiB = 64 * 1024
	timeCost  = 2
	threads   = 1
	saltLen   = 16
	keyLen    = 32

	// Accepted bounds at verification time: a tampered stored string must not
	// be able to trigger an oversized computation.
	maxMemoryKiB = 1024 * 1024 // 1 GiB
	maxTimeCost  = 10
	maxThreads   = 16
)

// MinPasswordRunes is the minimum length of a console password, shared by
// the installer, the TUI and "basalith admin".
const MinPasswordRunes = 12

// ErrPasswordTooShort is returned when the password is shorter than 12 characters.
var ErrPasswordTooShort = errors.New("the password must be at least 12 characters")

var errMalformed = errors.New("malformed password hash")

// dummySalt is used by DummyVerify; its value does not matter.
var dummySalt = []byte("basalith-dummy-s")

// HashPassword hashes pw with argon2id, in PHC format.
func HashPassword(pw string) (string, error) {
	if utf8.RuneCountInString(pw) < MinPasswordRunes {
		return "", ErrPasswordTooShort
	}
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generating the salt: %w", err)
	}
	key := argon2.IDKey([]byte(pw), salt, timeCost, memoryKiB, threads, keyLen)
	enc := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, memoryKiB, timeCost, threads,
		enc.EncodeToString(salt), enc.EncodeToString(key)), nil
}

// VerifyPassword compares pw with the encoded hash. A wrong password gives
// (false, nil); a malformed string gives an error.
func VerifyPassword(encoded, pw string) (bool, error) {
	parts := strings.Split(encoded, "$")
	// "", "argon2id", "v=19", "m=..,t=..,p=..", sel, hash
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return false, errMalformed
	}
	version, ok := parseField(parts[2], "v", 32)
	if !ok || version != argon2.Version {
		return false, errMalformed
	}
	params := strings.Split(parts[3], ",")
	if len(params) != 3 {
		return false, errMalformed
	}
	m, okM := parseField(params[0], "m", 32)
	t, okT := parseField(params[1], "t", 32)
	p, okP := parseField(params[2], "p", 32)
	if !okM || !okT || !okP {
		return false, errMalformed
	}
	if m == 0 || m > maxMemoryKiB || t == 0 || t > maxTimeCost || p == 0 || p > maxThreads {
		return false, errMalformed
	}
	enc := base64.RawStdEncoding.Strict()
	salt, err := enc.DecodeString(parts[4])
	if err != nil || len(salt) == 0 {
		return false, errMalformed
	}
	want, err := enc.DecodeString(parts[5])
	if err != nil || len(want) != keyLen {
		return false, errMalformed
	}
	got := argon2.IDKey([]byte(pw), salt, uint32(t), uint32(m), uint8(p), keyLen)
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

// parseField reads "name=number" in strict base 10: no sign, no space, no remainder.
func parseField(s, name string, bits int) (uint64, bool) {
	val, found := strings.CutPrefix(s, name+"=")
	if !found {
		return 0, false
	}
	n, err := strconv.ParseUint(val, 10, bits)
	return n, err == nil
}

// DummyVerify spends the same cost as a real verification. Call it when
// the email is unknown, so the response time does not give it away.
func DummyVerify(pw string) {
	_ = argon2.IDKey([]byte(pw), dummySalt, timeCost, memoryKiB, threads, keyLen)
}
