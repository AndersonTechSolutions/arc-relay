package web

import (
	"io"
	"log/slog"
)

// slogSwap routes the default slog logger into w and returns a restore func.
func slogSwap(w io.Writer) func() {
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(w, nil)))
	return func() { slog.SetDefault(prev) }
}
