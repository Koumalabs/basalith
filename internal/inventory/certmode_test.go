package inventory

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCertMode_Labels(t *testing.T) {
	for mode, want := range map[string]string{
		"letsencrypt": "Let's Encrypt", "provided": "provided", "selfsigned": "Self-signed",
		"none": "none", "": "unknown",
	} {
		assert.Equal(t, want, certMode(mode), mode)
	}
}
