package poller

import (
	"context"
	"testing"
	"time"

	"github.com/linuxdynasty/reviewd/internal/engine"
	"github.com/linuxdynasty/reviewd/internal/github"
)

func TestEngineQuotaAttemptsDoNotCountTowardGivingUp(t *testing.T) {
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(7, "aaa")}}}
	rev := &fakeReviewer{failPR: map[int]error{7: &engine.TransientError{RetryAfter: time.Second, Msg: "quota exhausted"}}}
	p := newPoller(lister, newStore(), rev)
	p.MaxAttempts = 2

	var st Stats
	for i := 0; i < 5; i++ {
		st = p.PollOnce(context.Background(), repos("o/r"))
	}
	if len(rev.jobs) != 5 {
		t.Errorf("attempts = %d, want 5: an engine quota outage is not the head's fault", len(rev.jobs))
	}
	if st.Backoff != time.Second {
		t.Errorf("Backoff = %v, want the transient retry delay to pace the next cycle", st.Backoff)
	}
}
