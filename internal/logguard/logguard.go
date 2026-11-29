package logguard

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"

	"github.com/linuxdynasty/reviewd/internal/poster"
)

// Withheld replaces a value that held a credential.
const Withheld = "(withheld: it contained a credential)"

// maxDynamicSecrets bounds how many rotated dynamic tokens are retained so a
// long-running daemon does not grow unboundedly across hourly rotations.
const maxDynamicSecrets = 64

type secretStore struct {
	mu      sync.RWMutex
	fixed   int
	secrets []string // immutable slice; replaced on write
}

func newSecretStore(initial []string) *secretStore {
	var clean []string
	for _, s := range initial {
		if s != "" {
			clean = append(clean, s)
		}
	}
	return &secretStore{fixed: len(clean), secrets: clean}
}

func (s *secretStore) list() []string {
	s.mu.RLock()
	out := s.secrets
	s.mu.RUnlock()
	return out
}

func (s *secretStore) add(tok string) {
	if tok == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.secrets {
		if existing == tok {
			return
		}
	}
	fixed := s.secrets[:s.fixed]
	dyn := s.secrets[s.fixed:]
	if len(dyn) >= maxDynamicSecrets {
		dyn = dyn[len(dyn)-maxDynamicSecrets+1:]
	}
	next := make([]string, 0, len(fixed)+len(dyn)+1)
	next = append(next, fixed...)
	next = append(next, dyn...)
	next = append(next, tok)
	s.secrets = next
}

// Handler is a slog.Handler that withholds values holding a secret.
type Handler struct {
	inner slog.Handler
	store *secretStore
}

// New wraps inner. With no secrets it passes every record through.
func New(inner slog.Handler, secrets []string) *Handler {
	return &Handler{inner: inner, store: newSecretStore(secrets)}
}

// AddSecret registers a newly minted credential (such as a GitHub App
// installation token) so subsequent log records from this handler and any
// child handlers created with WithAttrs or WithGroup withhold it.
func (h *Handler) AddSecret(tok string) {
	h.store.add(tok)
}

// Secrets returns a snapshot of the secrets currently tracked by this handler.
func (h *Handler) Secrets() []string {
	cur := h.store.list()
	if len(cur) == 0 {
		return nil
	}
	out := make([]string, len(cur))
	copy(out, cur)
	return out
}

// Enabled reports whether the inner handler logs at level.
func (h *Handler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.inner.Enabled(ctx, level)
}

// Handle logs r with every value that holds a secret replaced.
func (h *Handler) Handle(ctx context.Context, r slog.Record) error {
	secrets := h.store.list()
	msg := r.Message
	if poster.LeaksText(msg, secrets) {
		msg = Withheld
	}
	out := slog.NewRecord(r.Time, r.Level, msg, r.PC)
	r.Attrs(func(a slog.Attr) bool {
		out.AddAttrs(h.attr(a, secrets))
		return true
	})
	return h.inner.Handle(ctx, out)
}

// WithAttrs returns a handler whose permanent attributes are checked too.
func (h *Handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	secrets := h.store.list()
	checked := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		checked[i] = h.attr(a, secrets)
	}
	return &Handler{inner: h.inner.WithAttrs(checked), store: h.store}
}

// WithGroup returns a handler that opens a group.
func (h *Handler) WithGroup(name string) slog.Handler {
	return &Handler{inner: h.inner.WithGroup(h.name(name, h.store.list())), store: h.store}
}

// name returns an attribute key or group name, or a note when it holds a secret.
func (h *Handler) name(key string, secrets []string) string {
	if poster.LeaksText(key, secrets) {
		return "(withheld)"
	}
	return key
}

// attr returns a with its key and value replaced when they hold a secret. A
// group is checked member by member so one dirty member does not hide the
// others.
func (h *Handler) attr(a slog.Attr, secrets []string) slog.Attr {
	key := h.name(a.Key, secrets)
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindGroup:
		members := v.Group()
		checked := make([]any, len(members))
		for i, m := range members {
			checked[i] = h.attr(m, secrets)
		}
		return slog.Group(key, checked...)
	case slog.KindString:
		if poster.LeaksText(v.String(), secrets) {
			return slog.String(key, Withheld)
		}
	case slog.KindAny:
		if poster.LeaksTexts(printed(v.Any()), secrets) {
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
