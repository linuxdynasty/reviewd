package app

import (
	"context"
	"fmt"
	"io"

	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/ledger"
	"github.com/linuxdynasty/reviewd/internal/poller"
	"github.com/linuxdynasty/reviewd/internal/review"
)

// dryGitHub reads from GitHub as usual but prints, instead of posting, the
// review and reaction. It lets an operator judge the reviewer on real pull
// requests without publishing anything.
type dryGitHub struct {
	review.GitHub
	out io.Writer
}

func (d dryGitHub) CreateReview(_ context.Context, repo string, number int, req github.ReviewRequest) (int64, error) {
	fmt.Fprintf(d.out, "=== DRY RUN: would post a COMMENT review to %s#%d at commit %s ===\n\n%s\n", repo, number, req.CommitSHA, req.Body)
	for _, c := range req.Comments {
		fmt.Fprintf(d.out, "\n--- inline comment on %s:%d ---\n%s\n", c.Path, c.Line, c.Body)
	}
	fmt.Fprintln(d.out)
	return 0, nil
}

func (d dryGitHub) AddThumbsUp(_ context.Context, repo string, number int) error {
	fmt.Fprintf(d.out, "=== DRY RUN: would add a thumbs-up reaction to %s#%d ===\n", repo, number)
	return nil
}

// nullStore remembers nothing, so a dry run neither skips a head it already
// looked at nor leaves a row that would stop the real run from reviewing it.
type nullStore struct{}

func (nullStore) Reviewed(context.Context, string, int, string) (bool, error) { return false, nil }
func (nullStore) HasPriorReview(context.Context, string, int) (bool, error)   { return false, nil }
func (nullStore) Record(context.Context, ledger.Entry) error                  { return nil }

// pullGetter fetches one pull request in any state.
type pullGetter interface {
	GetPull(ctx context.Context, repo string, number int) (github.PullDetail, error)
}

// onlyPR makes the poller consider exactly one pull request, fetched by number.
// A closed or merged pull request is allowed only for a dry run: that is how the
// reviewer is tried on changes already known to be good, and a real review of a
// closed pull request would just be noise under the owner's name.
type onlyPR struct {
	get         pullGetter
	number      int
	allowClosed bool
}

func (o onlyPR) ListOpenPRs(ctx context.Context, repo string) ([]github.PullRequest, error) {
	d, err := o.get.GetPull(ctx, repo, o.number)
	if err != nil {
		return nil, err
	}
	if d.State != "open" && !o.allowClosed {
		return nil, fmt.Errorf("%s#%d is %s; only --dry-run may review a pull request that is not open", repo, o.number, d.State)
	}
	return []github.PullRequest{d.PullRequest}, nil
}

var _ poller.PRLister = onlyPR{}
