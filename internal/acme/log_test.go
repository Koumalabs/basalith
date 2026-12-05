package acme

import (
	"bytes"
	"context"
	"log/slog"
	"testing"

	legolog "github.com/go-acme/lego/v5/log"
	"github.com/stretchr/testify/assert"
)

// By default, lego writes its progress to the standard output: in the
// full-screen installer, these lines print over the interface
// (seen on the VM of task 16). The package must silence it outright.
func TestLegoLog_SilentByDefault(t *testing.T) {
	assert.False(t, legolog.Default().Enabled(context.Background(), slog.LevelError),
		"lego's log must go nowhere until SetLog has been called")
}

func TestSetLog_SendsLegoLogToWriter(t *testing.T) {
	t.Cleanup(func() { SetLog(nil) })
	var buf bytes.Buffer
	SetLog(&buf)
	legolog.Info("Registering the account.", slog.String("email", "e2e@example.com"))
	assert.Contains(t, buf.String(), "Registering the account.")

	SetLog(nil)
	buf.Reset()
	legolog.Info("nothing")
	assert.Empty(t, buf.String())
}
