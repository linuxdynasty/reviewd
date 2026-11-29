package logguard

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

const tok = "ghp_Zx81QmN4vT7bKd02LwRcYe5HsUa9FjXo3Pq6"

func newLogger(secrets ...string) (*slog.Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	return slog.New(New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}), secrets)), &buf
}

func TestACredentialInAnyAttributeKindIsWithheld(t *testing.T) {
	type wrapped struct{ A, B string }
	for name, log := range map[string]func(*slog.Logger){
		"string":        func(l *slog.Logger) { l.Info("m", "path", "dir/"+tok) },
		"error":         func(l *slog.Logger) { l.Info("m", "error", errors.New("unlinkat "+tok+": denied")) },
		"any value":     func(l *slog.Logger) { l.Info("m", "v", wrapped{A: "x", B: tok}) },
		"stringer":      func(l *slog.Logger) { l.Info("m", "v", fmt.Stringer(strs(tok))) },
		"group":         func(l *slog.Logger) { l.Info("m", slog.Group("g", slog.String("k", tok))) },
		"nested group":  func(l *slog.Logger) { l.Info("m", slog.Group("g", slog.Group("h", slog.String("k", tok)))) },
		"message":       func(l *slog.Logger) { l.Info("reading " + tok) },
		"With attr":     func(l *slog.Logger) { l.With("k", tok).Info("m") },
		"With group":    func(l *slog.Logger) { l.WithGroup("g").With("k", tok).Info("m") },
		"entity form":   func(l *slog.Logger) { l.Info("m", "k", "ghp&lowbar;Zx81QmN4vT7bKd02LwRcYe5HsUa9FjXo3Pq6") },
		"fragment only": func(l *slog.Logger) { l.Info("m", "k", "LwRcYe5HsUa9FjXo3Pq6") },
		"slice of text": func(l *slog.Logger) { l.Info("m", "k", []string{"a", tok}) },
	} {
		l, buf := newLogger(tok)
		log(l)
		out := buf.String()
		if strings.Contains(out, "Zx81QmN4") || strings.Contains(out, "LwRcYe5H") {
			t.Errorf("%s: the log holds the token:\n%s", name, out)
		}
		if !strings.Contains(out, "level=INFO") {
			t.Errorf("%s: the record was dropped, want it kept with the value withheld:\n%s", name, out)
		}
	}
}

type strs string

func (s strs) String() string { return string(s) }

func TestOrdinaryRecordsPassThroughUnchanged(t *testing.T) {
	l, buf := newLogger(tok)
	l.Info("poll cycle finished", "repos", 15, "duration", "1s", "path", "internal/review/review.go", "ok", true)
	for _, want := range []string{"poll cycle finished", "repos=15", "path=internal/review/review.go", "ok=true"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("the log lost %q:\n%s", want, buf.String())
		}
	}
}

func TestOnlyTheLeakingValueIsWithheld(t *testing.T) {
	l, buf := newLogger(tok)
	l.Info("m", "clean", "keep me", "dirty", tok, "n", 3)
	out := buf.String()
	if !strings.Contains(out, `clean="keep me"`) || !strings.Contains(out, "n=3") {
		t.Errorf("a clean attribute was dropped with the dirty one:\n%s", out)
	}
	if !strings.Contains(out, "withheld") {
		t.Errorf("the log does not say a value was withheld:\n%s", out)
	}
}

func TestLevelsAndEnabledFollowTheInnerHandler(t *testing.T) {
	var buf bytes.Buffer
	l := slog.New(New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn}), []string{tok}))
	if l.Enabled(context.Background(), slog.LevelInfo) {
		t.Error("Info reported enabled over a Warn handler")
	}
	l.Info("hidden")
	if buf.Len() != 0 {
		t.Errorf("a record below the level was written: %s", buf.String())
	}
}

func TestNoSecretsMeansNothingIsWithheld(t *testing.T) {
	l, buf := newLogger()
	l.Info("m", "k", tok)
	if !strings.Contains(buf.String(), tok) {
		t.Errorf("a value was withheld although there was nothing to protect:\n%s", buf.String())
	}
}

type jsonOnly struct{ T string }

func (j jsonOnly) MarshalJSON() ([]byte, error) { return []byte(`{"t":"` + j.T + `"}`), nil }

type textOnly struct{ T string }

func (t textOnly) MarshalText() ([]byte, error) { return []byte("v:" + t.T), nil }

type withPointer struct{ P *string }

type hidden struct{ t string }

type valuer struct{ T string }

func (v valuer) LogValue() slog.Value { return slog.StringValue("lv:" + v.T) }

type panicky struct{}

func (*panicky) String() string { panic("boom") }

type nilDeref struct{ x string }

func (n *nilDeref) Error() string { return n.x }

func bothHandlers(secrets ...string) map[string]func() (*slog.Logger, *bytes.Buffer) {
	mk := func(json bool) func() (*slog.Logger, *bytes.Buffer) {
		return func() (*slog.Logger, *bytes.Buffer) {
			var buf bytes.Buffer
			var inner slog.Handler = slog.NewTextHandler(&buf, nil)
			if json {
				inner = slog.NewJSONHandler(&buf, nil)
			}
			return slog.New(New(inner, secrets)), &buf
		}
	}
	return map[string]func() (*slog.Logger, *bytes.Buffer){"text": mk(false), "json": mk(true)}
}

func TestWhatTheHandlersPrintIsWhatIsChecked(t *testing.T) {
	s := tok
	for hname, mk := range bothHandlers(tok) {
		for name, log := range map[string]func(*slog.Logger){
			"bytes":               func(l *slog.Logger) { l.Info("m", "v", []byte(tok)) },
			"MarshalJSON":         func(l *slog.Logger) { l.Info("m", "v", jsonOnly{tok}) },
			"MarshalText":         func(l *slog.Logger) { l.Info("m", "v", textOnly{tok}) },
			"pointer in a struct": func(l *slog.Logger) { l.Info("m", "v", withPointer{&s}) },
			"map":                 func(l *slog.Logger) { l.Info("m", "v", map[string]string{"k": tok}) },
			"LogValuer":           func(l *slog.Logger) { l.Info("m", "v", valuer{tok}) },
			"key is the token":    func(l *slog.Logger) { l.Info("m", tok, 1) },
			"group name":          func(l *slog.Logger) { l.Info("m", slog.Group(tok, slog.Int("n", 1))) },
			"WithGroup name":      func(l *slog.Logger) { l.WithGroup(tok).Info("m", "n", 1) },
			"With key":            func(l *slog.Logger) { l.With(tok, 1).Info("m") },
			"wrapped error":       func(l *slog.Logger) { l.Info("m", "e", fmt.Errorf("outer: %w", errors.New(tok))) },
			"joined error":        func(l *slog.Logger) { l.Info("m", "e", errors.Join(errors.New("a"), errors.New(tok))) },
			"unexported field":    func(l *slog.Logger) { l.Info("m", "v", hidden{t: tok}) },
		} {
			l, buf := mk()
			log(l)
			if out := buf.String(); strings.Contains(out, "Zx81QmN4") || strings.Contains(out, "LwRcYe5H") {
				t.Errorf("%s/%s: the log holds the token:\n%s", hname, name, out)
			}
			if !strings.Contains(buf.String(), "INFO") && !strings.Contains(buf.String(), `"level":"INFO"`) {
				t.Errorf("%s/%s: the record was dropped:\n%s", hname, name, buf.String())
			}
		}
	}
}

func TestAValueThatPanicsWhilePrintingDoesNotCrashTheCaller(t *testing.T) {
	var nilPtr *nilDeref
	for hname, mk := range bothHandlers(tok) {
		for name, v := range map[string]any{"panicking Stringer": &panicky{}, "typed nil error": nilPtr} {
			l, buf := mk()
			func() {
				defer func() {
					if r := recover(); r != nil {
						t.Errorf("%s/%s: logging panicked: %v", hname, name, r)
					}
				}()
				l.Info("m", "v", v, "after", "kept")
			}()
			_ = buf
		}
	}
}

func TestTheWrappedHandlerKeepsLevelTimeAndSource(t *testing.T) {
	var bare, guarded bytes.Buffer
	opts := &slog.HandlerOptions{AddSource: true, Level: slog.LevelDebug}
	h1, h2 := slog.NewJSONHandler(&bare, opts), New(slog.NewJSONHandler(&guarded, opts), []string{tok})
	when := time.Date(2026, 10, 25, 1, 2, 3, 0, time.UTC)
	var pcs [1]uintptr
	runtime.Callers(1, pcs[:])
	for _, h := range []slog.Handler{h1, h2} {
		r := slog.NewRecord(when, slog.LevelWarn, "m", pcs[0])
		r.AddAttrs(slog.String("k", "v"))
		if err := h.Handle(context.Background(), r); err != nil {
			t.Fatal(err)
		}
	}
	if bare.String() != guarded.String() {
		t.Errorf("the wrapped handler changed a clean record:\nbare:    %sguarded: %s", bare.String(), guarded.String())
	}
}

func TestAChildLoggerKeepsCheckingForTheSecret(t *testing.T) {
	l, buf := newLogger(tok)
	child := l.With("a", 1).WithGroup("g").With("b", 2)
	child.Info("m", "k", tok)
	if strings.Contains(buf.String(), "Zx81QmN4") {
		t.Errorf("a logger made with With and WithGroup stopped checking:\n%s", buf.String())
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestAddSecretRedactsNewlyMintedTokensAcrossChildrenUnderRace(t *testing.T) {
	buf := &syncBuffer{}
	h := New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}), nil)
	parent := slog.New(h)
	child := parent.With("component", "poller").WithGroup("repo")

	instTok := "ghs_Mn94KpL2vX8qWr51TzVbYj7NcDf3HgQs6Au0"
	h.AddSecret(instTok)

	parent.Info("parent log", "token", instTok)
	child.Info("child log", "token", instTok)

	out := buf.String()
	if strings.Contains(out, "Mn94KpL2") || strings.Contains(out, "TzVbYj7N") {
		t.Errorf("log leaked dynamically added installation token:\n%s", out)
	}
	if !strings.Contains(out, Withheld) {
		t.Errorf("expected withheld marker in log:\n%s", out)
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			tokN := fmt.Sprintf("ghs_RaceToken%02dAbCdEfGhIjKlMnOpQrStUvWx", n)
			h.AddSecret(tokN)
			_ = h.Secrets()
			parent.Info("concurrent", "v", tokN)
			child.Info("concurrent child", "v", tokN)
		}(i)
	}
	wg.Wait()

	finalOut := buf.String()
	for i := 0; i < 8; i++ {
		frag := fmt.Sprintf("RaceToken%02d", i)
		if strings.Contains(finalOut, frag) {
			t.Errorf("concurrent log leaked token fragment %q", frag)
		}
	}
}
