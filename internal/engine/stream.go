package engine

import (
	"bytes"
	"encoding/json"
	"strings"
)

// maxEventLineBytes bounds one line of an event stream. A single tool event
// carries that tool's whole output, so it may be larger than MaxOutputBytes.
const maxEventLineBytes = 8 << 20

// outputBuffer collects an engine's stdout within a bound.
type outputBuffer interface {
	Write(p []byte) (int, error)
	// String returns what was kept. Call it only after the process has exited.
	String() string
	overflowed() bool
}

func (b *limitedBuffer) overflowed() bool { return b.overflow }

// eventFilter reads an NDJSON event stream line by line and keeps only what
// can hold the report or explain a failure, so tool output does not count
// against the report limit. Lines that are not events are kept unchanged.
type eventFilter struct {
	kept    limitedBuffer
	line    []byte
	discard func([]byte) bool
}

func newEventFilter() *eventFilter {
	return newEventFilterWith(discardable)
}

func newEventFilterWith(discard func([]byte) bool) *eventFilter {
	return &eventFilter{
		kept:    limitedBuffer{limit: MaxOutputBytes},
		discard: discard,
	}
}

// Write implements io.Writer.
func (f *eventFilter) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		chunk, rest, ended := bytes.Cut(p, []byte("\n"))
		if len(f.line)+len(chunk) > maxEventLineBytes {
			f.kept.overflow = true
			return 0, errOutputLimit
		}
		f.line = append(f.line, chunk...)
		p = rest
		if ended {
			if err := f.flush("\n"); err != nil {
				return 0, err
			}
		}
	}
	return n, nil
}

// String returns the kept lines, including a final line with no newline.
func (f *eventFilter) String() string {
	// An error here sets overflow, which the caller checks.
	_ = f.flush("")
	return f.kept.String()
}

func (f *eventFilter) overflowed() bool { return f.kept.overflow }

func (f *eventFilter) flush(end string) error {
	line := f.line
	f.line = f.line[:0]
	if len(line) == 0 && end == "" || f.discard(line) {
		return nil
	}
	_, err := f.kept.Write(append(line, end...))
	return err
}

// discardable reports whether line is an event that carries neither assistant
// text nor an error.
func discardable(line []byte) bool {
	var ev struct {
		Type string `json:"type"`
		Part struct {
			Type string `json:"type"`
		} `json:"part"`
	}
	if json.Unmarshal(line, &ev) != nil {
		return false
	}
	switch ev.Type {
	case "", "text", "message", "error":
		return false
	}
	return ev.Part.Type != "text"
}

// unfence removes a Markdown code fence that encloses the whole of s. Models
// without an output schema often add one. Anything else is returned unchanged.
func unfence(s string) string {
	body, ok := strings.CutPrefix(s, "```")
	if !ok {
		return s
	}
	lang, body, ok := strings.Cut(body, "\n")
	// The language tag is not case-sensitive and may be padded.
	lang = strings.TrimSpace(lang)
	if !ok || lang != "" && !strings.EqualFold(lang, "json") {
		return s
	}
	body, ok = strings.CutSuffix(body, "\n```")
	// A fence line inside means there are several blocks, not one.
	if !ok || strings.Contains("\n"+body, "\n```") {
		return s
	}
	return strings.TrimSpace(body)
}
