package engine

import (
	"bytes"
	"errors"
)

var errOutputLimit = errors.New("engine: output limit exceeded")

// limitedBuffer collects output up to limit bytes and then refuses more,
// which stops the copy and lets the process die on a closed pipe. It wraps a
// bytes.Buffer by field, not embedding: an embedded Buffer's ReadFrom would be
// promoted, and io.Copy would use it and skip the limit.
type limitedBuffer struct {
	buf      bytes.Buffer
	limit    int
	overflow bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > b.limit {
		b.overflow = true
		return 0, errOutputLimit
	}
	return b.buf.Write(p)
}

func (b *limitedBuffer) String() string { return b.buf.String() }

// tailBuffer keeps only the last keep bytes written to it.
type tailBuffer struct {
	buf  bytes.Buffer
	keep int
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.buf.Write(p)
	if over := b.buf.Len() - b.keep; over > 0 {
		b.buf.Next(over)
	}
	return len(p), nil
}

func (b *tailBuffer) String() string { return b.buf.String() }
