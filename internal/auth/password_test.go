package auth

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/argon2"
)

func TestHashPassword_Format(t *testing.T) {
	h1, err := HashPassword("a-solid-password-here")
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(h1, "$argon2id$v=19$m=65536,t=2,p=1$"), h1)
	h2, err := HashPassword("a-solid-password-here")
	require.NoError(t, err)
	assert.NotEqual(t, h1, h2)
}

const saltHash = "c2FsdHNhbHRzYWx0c2FsdA$aGFzaGhhc2hoYXNoaGFzaGhhc2hoYXNoaGFzaGhhc2g"

func TestVerifyPassword_CustomParams(t *testing.T) {
	salt := []byte("0123456789abcdef")
	key := argon2.IDKey([]byte("a-solid-password-here"), salt, 1, 8192, 2, keyLen)
	enc := base64.RawStdEncoding
	encoded := "$argon2id$v=19$m=8192,t=1,p=2$" + enc.EncodeToString(salt) + "$" + enc.EncodeToString(key)
	ok, err := VerifyPassword(encoded, "a-solid-password-here")
	require.NoError(t, err)
	assert.True(t, ok)
}

func TestVerifyPassword(t *testing.T) {
	h, err := HashPassword("a-solid-password-here")
	require.NoError(t, err)

	ok, err := VerifyPassword(h, "a-solid-password-here")
	require.NoError(t, err)
	assert.True(t, ok)

	ok, err = VerifyPassword(h, "wrong-password-here")
	require.NoError(t, err)
	assert.False(t, ok)

	malformed := []string{
		"",
		"$argon2id$v=19$m=x",
		"$bcrypt$v=19$m=65536,t=2,p=1$c2Fs$aGFzaA",
		"$argon2id$v=18$m=65536,t=2,p=1$c2FsdHNhbHRzYWx0c2FsdA$aGFzaA",
		"$argon2id$v=19$m=65536,t=2,p=1$!!!$aGFzaA",
		// absurd parameters: refused without computing
		"$argon2id$v=19$m=4294967295,t=2,p=1$c2FsdHNhbHRzYWx0c2FsdA$aGFzaGhhc2hoYXNoaGFzaGhhc2hoYXNoaGFzaGhhc2g",
		"$argon2id$v=19$m=65536,t=99,p=1$c2FsdHNhbHRzYWx0c2FsdA$aGFzaGhhc2hoYXNoaGFzaGhhc2hoYXNoaGFzaGhhc2g",
		"$argon2id$v=19$m=65536,t=2,p=99$c2FsdHNhbHRzYWx0c2FsdA$aGFzaGhhc2hoYXNoaGFzaGhhc2hoYXNoaGFzaGhhc2g",
		"$argon2id$v=19$m=65536,t=2,p=1$c2FsdHNhbHRzYWx0c2FsdA$aGFzaA",
		"$argon2id$v=19$m=99999999999,t=2,p=1$" + saltHash,
		"$argon2id$v=19$m=-1,t=2,p=1$" + saltHash,
		"$argon2id$v=19$m=65536,t=2$" + saltHash,
		"$argon2id$v=19$m=65536,t=2,p=1junk$" + saltHash,
		"$argon2id$v=19$m=65536, t=2,p=1$" + saltHash,
		"$argon2id$v=19$m=+65536,t=2,p=1$" + saltHash,
		h + "$extra",
	}
	for _, m := range malformed {
		assert.NotPanics(t, func() {
			ok, err := VerifyPassword(m, "x")
			assert.Error(t, err, m)
			assert.False(t, ok, m)
		}, m)
	}
}

func TestHashPassword_TooShort(t *testing.T) {
	_, err := HashPassword("12345678901")
	assert.ErrorIs(t, err, ErrPasswordTooShort)
	_, err = HashPassword("123456789012")
	assert.NoError(t, err)
	// counted in characters, not bytes: 11 "é" = 22 bytes
	_, err = HashPassword(strings.Repeat("é", 11))
	assert.ErrorIs(t, err, ErrPasswordTooShort)
}

func TestDummyVerify(t *testing.T) {
	assert.NotPanics(t, func() { DummyVerify("whatever") })
}
