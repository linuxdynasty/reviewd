package proofreq

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// cancelAfter is a context that is cancelled once Err has been asked n times,
// so cancellation arrives in the middle of a loop without timing anything.
type cancelAfter struct {
	context.Context
	n    int
	done chan struct{}
}

func (c *cancelAfter) Done() <-chan struct{} { return c.done }

func (c *cancelAfter) Err() error {
	if c.n > 0 {
		c.n--
		return nil
	}
	if c.n == 0 {
		c.n--
		close(c.done)
	}
	return context.Canceled
}

// Glob matching is files times rules times patterns, so a cancelled review
// must stop partway through the files, and must not report a partial answer.
func TestRuleMatchingStopsBetweenFilesWhenCancelled(t *testing.T) {
	custom, err := Compile([]Rule{uiRule()}, SourceRepository)
	if err != nil {
		t.Fatal(err)
	}
	files := slices.Repeat([]string{"other/x.go"}, 100)
	files = append(files, "apps/console/page.tsx")

	got, err := ForFilesWith(context.Background(), files, custom)
	if err != nil || !slices.Contains(IDs(got), "console-e2e") {
		t.Fatalf("ForFilesWith() = %v, %v, want the rule the last file matches", IDs(got), err)
	}

	ctx := &cancelAfter{Context: context.Background(), n: 3, done: make(chan struct{})}
	got, err = ForFilesWith(ctx, files, custom)
	if !errors.Is(err, context.Canceled) || got != nil {
		t.Errorf("ForFilesWith() = %v, %v, want no requirements and context.Canceled", IDs(got), err)
	}
}
