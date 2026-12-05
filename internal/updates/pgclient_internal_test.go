package updates

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPGClient_NoProxy(t *testing.T) {
	assert.Nil(t, pgTransport().Proxy, "the HTTP(S)_PROXY variables do not divert the request")
	assert.NotNil(t, pgClient.CheckRedirect)
}
