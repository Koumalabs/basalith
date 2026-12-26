package engine

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestScramVerifierWithSalt_KnownVector(t *testing.T) {
	salt, err := base64.StdEncoding.DecodeString("c2FsdHNhbHRzYWx0c2FsdA==")
	require.NoError(t, err)
	got, err := scramVerifierWithSalt("pencil", salt)
	require.NoError(t, err)
	// Computed independently with Python hashlib/hmac.
	require.Equal(t, "SCRAM-SHA-256$4096:c2FsdHNhbHRzYWx0c2FsdA==$Y7KMtnzzL+zDqi0RtBNdAPJekq+PCg4eCcAMKDtLILQ=:c1MMj1kLUJb96FIM7IjzQUXiW2pIi8LDbQl55vL1oRo=", got)
}

func TestScramVerifier_RandomSaltAndNoCleartext(t *testing.T) {
	a, err := scramVerifier("secret-pw")
	require.NoError(t, err)
	b, err := scramVerifier("secret-pw")
	require.NoError(t, err)
	require.NotEqual(t, a, b)
	require.NotContains(t, a, "secret-pw")
	require.Regexp(t, `^SCRAM-SHA-256\$4096:[A-Za-z0-9+/=]+\$[A-Za-z0-9+/=]+:[A-Za-z0-9+/=]+$`, a)
}

func TestScramMatches(t *testing.T) {
	v, err := scramVerifier("secret-pw")
	require.NoError(t, err)
	match, ok, err := scramMatches(v, "secret-pw")
	require.NoError(t, err)
	require.True(t, ok)
	require.True(t, match)

	match, ok, err = scramMatches(v, "other-pw")
	require.NoError(t, err)
	require.True(t, ok)
	require.False(t, match)

	// Number of iterations read from the verifier, not assumed.
	const pencil1000 = "SCRAM-SHA-256$1000:c2FsdHNhbHRzYWx0c2FsdA==$"
	salt, _ := base64.StdEncoding.DecodeString("c2FsdHNhbHRzYWx0c2FsdA==")
	st, sv, err := scramKeys("pencil", salt, 1000)
	require.NoError(t, err)
	b := base64.StdEncoding.EncodeToString
	match, ok, err = scramMatches(pencil1000+b(st)+":"+b(sv), "pencil")
	require.NoError(t, err)
	require.True(t, ok)
	require.True(t, match)

	for _, bad := range []string{"", "md5abc", "SCRAM-SHA-256$x:AA==$AA==:AA==", "SCRAM-SHA-256$4096:AA==$AA==:AA==", "SCRAM-SHA-256$4096"} {
		_, ok, err := scramMatches(bad, "pencil")
		require.NoError(t, err, bad)
		require.False(t, ok, bad)
	}
}

// ScramLiteral is what "basalith passwords rotate" sends to Postgres: a quoted
// verifier of the password, never the password.
func TestScramLiteral(t *testing.T) {
	lit, err := ScramLiteral("s3cret-value")
	require.NoError(t, err)
	require.NotContains(t, lit, "s3cret-value")
	require.Regexp(t, `^'SCRAM-SHA-256\$[A-Za-z0-9+/=$:-]+'$`, lit)
	match, ok, err := scramMatches(strings.Trim(lit, "'"), "s3cret-value")
	require.NoError(t, err)
	require.True(t, ok)
	require.True(t, match)
}
