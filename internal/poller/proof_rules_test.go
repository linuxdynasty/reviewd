package poller

import (
	"context"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/proofreq"
)

func TestTheJobCarriesTheTargetsProofRules(t *testing.T) {
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(7, "aaa")}}}
	rev := &fakeReviewer{result: Result{ReviewID: "1"}}
	p := newPoller(lister, newStore(), rev)
	rs := repos("o/r")
	rs[0].ProofRules = []proofreq.Rule{{ID: "console-e2e"}}

	p.PollOnce(context.Background(), rs)
	if len(rev.jobs) != 1 || len(rev.jobs[0].ProofRules) != 1 || rev.jobs[0].ProofRules[0].ID != "console-e2e" {
		t.Errorf("jobs = %+v, want the target's proof rules on the job", rev.jobs)
	}
}
