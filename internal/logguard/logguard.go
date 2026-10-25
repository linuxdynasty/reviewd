package logguard

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/linuxdynasty/reviewd/internal/poster"
)

// Withheld replaces a value that held a credential.
const Withheld = "(withheld: it contained a credential)"

// Handler is a slog.Handler that withholds values holding a secret.
type Handler struct {
	inner   slog.Handler
	secrets []string
}

// New wraps inner. With no secrets it passes every record through.
func New(inner slog.Handler, secrets []string) *Handler {
	return &Handler{inner: inner, secrets: secrets}
}

// Enabled reports whether the inner handler logs at level.
func (h *Handler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.inner.Enabled(ctx, level)
}

// Handle logs r with every value that holds a secret replaced.
func (h *Handler) Handle(ctx context.Context, r slog.Record) error {
	msg := r.Message
	if poster.LeaksText(msg, h.secrets) {
		msg = Withheld
	}
	out := slog.NewRecord(r.Time, r.Level, msg, r.PC)
	r.Attrs(func(a slog.Attr) bool {
		out.AddAttrs(h.attr(a))
		return true
	})
	return h.inner.Handle(ctx, out)
}

// WithAttrs returns a handler whose permanent attributes are checked too.
func (h *Handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	checked := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		checked[i] = h.attr(a)
	}
	return &Handler{inner: h.inner.WithAttrs(checked), secrets: h.secrets}
}

// WithGroup returns a handler that opens a group.
func (h *Handler) WithGroup(name string) slog.Handler {
	return &Handler{inner: h.inner.WithGroup(name), secrets: h.secrets}
}

// attr returns a with its value replaced when it holds a secret. A group is
// checked member by member so one dirty member does not hide the others.
func (h *Handler) attr(a slog.Attr) slog.Attr {
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindGroup:
		members := v.Group()
		checked := make([]any, len(members))
		for i, m := range members {
			checked[i] = h.attr(m)
		}
		return slog.Group(a.Key, checked...)
	case slog.KindString:
		if poster.LeaksText(v.String(), h.secrets) {
			return slog.String(a.Key, Withheld)
		}
	case slog.KindAny:
		if poster.LeaksText(anyText(v.Any()), h.secrets) {
			return slog.String(a.Key, Withheld)
		}
	}
	return slog.Attr{Key: a.Key, Value: v}
}

// anyText is the text a handler would print for x.
func anyText(x any) string {
	switch t := x.(type) {
	case error:
		return t.Error()
	case fmt.Stringer:
		return t.String()
	default:
		return fmt.Sprintf("%+v", x)
	}
}
