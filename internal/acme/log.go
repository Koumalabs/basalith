package acme

import (
	"io"
	"log/slog"

	legolog "github.com/go-acme/lego/v5/log"
)

// lego writes its progress to the standard output by default: in the full-screen
// installer, these lines would print over the interface. It therefore
// goes nowhere, except to the log chosen by SetLog.
func init() { SetLog(nil) }

// SetLog sends the ACME client's progress to w (nil: nowhere). The setting
// applies to the whole process.
func SetLog(w io.Writer) {
	if w == nil {
		legolog.SetDefault(slog.New(slog.DiscardHandler))
		return
	}
	legolog.SetDefault(slog.New(slog.NewTextHandler(w, nil)))
}
