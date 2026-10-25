package logguard

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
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
