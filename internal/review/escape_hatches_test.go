package review

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/engine"
)

// packetReader keeps escape-hatches.md, which is gone once the checkout closes.
type packetReader struct {
	recordingEngine
	hatches string
}

func (e *packetReader) Review(ctx context.Context, req engine.Request) ([]byte, error) {
	b, err := os.ReadFile(filepath.Join(req.Workspace, "packet", "escape-hatches.md"))
	if err != nil {
		return nil, err
	}
	e.hatches = string(b)
	return e.recordingEngine.Review(ctx, req)
}

func TestReviewHandsTheEngineEscapeHatchesAndLogsTheirCount(t *testing.T) {
	eng := &packetReader{recordingEngine: recordingEngine{out: report("")}}
	r, gh, _ := setup(t, &eng.recordingEngine)
	r.Engines = func(string) (engine.Engine, error) { return eng, nil }
	gh.diff = "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1,3 @@\n package a\n" +
		"+var added = 2 //nolint\n+var also = 3 // #nosec\n"
	var buf bytes.Buffer
	r.Log = slog.New(slog.NewTextHandler(&buf, nil))

	if _, err := r.Review(context.Background(), job); err != nil {
		t.Fatalf("Review() error = %v", err)
	}
	if !strings.Contains(eng.hatches, "a.go:2:") || !strings.Contains(eng.hatches, "a.go:3:") {
		t.Errorf("the engine did not get both entries:\n%s", eng.hatches)
	}
	if !strings.Contains(buf.String(), "escape_hatches=2") {
		t.Errorf("the verdict log does not count the escape hatches:\n%s", buf.String())
	}
}
