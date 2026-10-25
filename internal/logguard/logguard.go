package logguard

import (
	"context"
	"encoding/json"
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
	return &Handler{inner: h.inner.WithGroup(h.name(name)), secrets: h.secrets}
}

// name returns an attribute key or group name, or a note when it holds a secret.
func (h *Handler) name(key string) string {
	if poster.LeaksText(key, h.secrets) {
		return "(withheld)"
	}
	return key
}

// attr returns a with its key and value replaced when they hold a secret. A
// group is checked member by member so one dirty member does not hide the
// others.
func (h *Handler) attr(a slog.Attr) slog.Attr {
	key := h.name(a.Key)
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindGroup:
		members := v.Group()
		checked := make([]any, len(members))
		for i, m := range members {
			checked[i] = h.attr(m)
		}
		return slog.Group(key, checked...)
	case slog.KindString:
		if poster.LeaksText(v.String(), h.secrets) {
			return slog.String(key, Withheld)
		}
	case slog.KindAny:
		if poster.LeaksTexts(printed(v.Any()), h.secrets) {
			return slog.String(key, Withheld)
		}
	}
	return slog.Attr{Key: key, Value: v}
}

// printed returns every text a handler could print for x: the text of an error
// or a Stringer; the JSON encoding the JSON handler uses, which also covers a
// text marshaler and the base64 form of a []byte; and fmt's %+v, which the text
// handler falls back to. A probe that panics is skipped: fmt recovers from a
// panic in a method, and the handler that prints x does the same.
func printed(x any) []string {
	var out []string
	probe := func(f func() string) {
		defer func() { _ = recover() }()
		out = append(out, f())
	}
	switch t := x.(type) {
	case error:
		probe(t.Error)
	case fmt.Stringer:
		probe(t.String)
	}
	probe(func() string { b, _ := json.Marshal(x); return string(b) })
	probe(func() string { return fmt.Sprintf("%+v", x) })
	return out
}
