package review

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/engine"
	"github.com/linuxdynasty/reviewd/internal/poller"
	"github.com/linuxdynasty/reviewd/internal/proofreq"
	"github.com/linuxdynasty/reviewd/internal/workspace"
)

// baseSHA is the base commit fakeGitHub reports for the pull request.
var baseSHA = "b" + strings.Repeat("0", 39)

// ReadBaseFile serves fakeCheckout's base files, and only for the pull
// request's base commit, so a read of any other commit finds nothing.
func (c *fakeCheckout) ReadBaseFile(_ context.Context, sha, p string, _ int64) (string, bool, error) {
	if sha != baseSHA {
		return "", false, nil
	}
	body, ok := c.base[p]
	return body, ok, nil
}

// baseFileWorkspaces records ReadBaseFile calls and can fail them.
type baseFileWorkspaces struct {
	*fakeWorkspaces
	reads []string
	err   error
	// onRead, if set, runs on each base read.
	onRead func()
}

func (w *baseFileWorkspaces) Checkout(ctx context.Context, repo string, pr int, sha string) (Checkout, error) {
	co, err := w.fakeWorkspaces.Checkout(ctx, repo, pr, sha)
	if err != nil {
		return nil, err
	}
	return baseFileCheckout{Checkout: co, w: w}, nil
}

type baseFileCheckout struct {
	Checkout
	w *baseFileWorkspaces
}

func (c baseFileCheckout) ReadBaseFile(ctx context.Context, sha, p string, limit int64) (string, bool, error) {
	c.w.reads = append(c.w.reads, sha+":"+p)
	if c.w.onRead != nil {
		c.w.onRead()
	}
	if c.w.err != nil {
		return "", false, c.w.err
	}
	return c.Checkout.ReadBaseFile(ctx, sha, p, limit)
}

const repoRule = `
[[proof_rules]]
id = "repo-formal-model"
tier = "contract"
why = "The model checker ran on the changed protocol."
paths = ["**/*.go"]
check_patterns = ["tlc"]
`

// lastAttempt is job on the attempt where a report that omits required proof
// rows is posted as blocking instead of being retried.
func lastAttempt() poller.Job {
	j := job
	j.FinalAttempt = true
	return j
}

// proofSetup's engine reports no proof rows at all.
func proofSetup(t *testing.T) (*Reviewer, *fakeGitHub, *baseFileWorkspaces) {
	t.Helper()
	eng := &recordingEngine{out: reportWithProof("")}
	r, gh, ws := setup(t, eng)
	ws.base[proofreq.RepoFile] = repoRule
	bw := &baseFileWorkspaces{fakeWorkspaces: ws}
	r.Workspaces = bw
	return r, gh, bw
}

func proofFile(t *testing.T, ws *baseFileWorkspaces) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(ws.lastDir, "packet", "proof.md"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRepoProofRulesFromTheDefaultBaseBindTheReview(t *testing.T) {
	r, gh, ws := proofSetup(t)
	res, err := r.Review(context.Background(), lastAttempt())
	if err != nil {
		t.Fatal(err)
	}
	if len(ws.reads) != 1 || ws.reads[0] != baseSHA+":"+proofreq.RepoFile {
		t.Errorf("base reads = %v, want one read of %s at the base commit", ws.reads, proofreq.RepoFile)
	}
	if proof := proofFile(t, ws); !strings.Contains(proof, "## repo-formal-model (contract, golden, snapshot, or replay)") {
		t.Errorf("proof.md does not hold the repository rule:\n%s", proof)
	}
	// The engine reported no proof rows, so the custom requirement is missing
	// and is named in the posted review: it binds, not only renders.
	if !strings.Contains(gh.reviews[0].Body, "repo-formal-model") || res.MissingProof < 2 {
		t.Errorf("missing proof = %d, body:\n%s\nwant repo-formal-model held as missing proof", res.MissingProof, gh.reviews[0].Body)
	}
}

func TestRepoProofRulesFromANonDefaultBaseAreNotRead(t *testing.T) {
	r, gh, ws := proofSetup(t)
	gh.branch = "trunk" // the pull request's base is "main"
	if _, err := r.Review(context.Background(), lastAttempt()); err != nil {
		t.Fatal(err)
	}
	if len(ws.reads) != 0 {
		t.Errorf("base reads = %v, want none for a base that is not the default branch", ws.reads)
	}
	if strings.Contains(gh.reviews[0].Body, "repo-formal-model") {
		t.Errorf("a rule from an unreviewed base bound the review:\n%s", gh.reviews[0].Body)
	}
	if proof := proofFile(t, ws); !strings.Contains(proof, "not the default branch") {
		t.Errorf("proof.md does not say why repository rules were not read:\n%s", proof)
	}
}

func TestOperatorProofRulesApplyEvenWhenTheBaseIsNotTrusted(t *testing.T) {
	r, gh, ws := proofSetup(t)
	gh.branch = "trunk"
	j := lastAttempt()
	j.ProofRules = []proofreq.Rule{{ID: "operator-soak", Tier: "e2e", Why: "Soak ran.", Paths: []string{"a.go"}}}
	if _, err := r.Review(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gh.reviews[0].Body, "operator-soak") {
		t.Errorf("the operator's rule did not bind:\n%s", gh.reviews[0].Body)
	}
	if proof := proofFile(t, ws); !strings.Contains(proof, "operator's config") {
		t.Errorf("proof.md does not name the operator rule's source:\n%s", proof)
	}
}

func TestAnUnusableBaseProofConfigIsVisibleAndKeepsBuiltIns(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		err  error
	}{
		"malformed TOML": {body: "[[proof_rules]\n"},
		"unknown key":    {body: repoRule + "disable = [\"focused-tests\"]\n"},
		"built-in id":    {body: strings.Replace(repoRule, "repo-formal-model", "focused-tests", 1)},
		"symlink":        {err: fmt.Errorf("x is a symlink: %w", workspace.ErrUnusableBaseFile)},
	} {
		t.Run(name, func(t *testing.T) {
			r, gh, ws := proofSetup(t)
			ws.base[proofreq.RepoFile] = tc.body
			ws.err = tc.err
			res, err := r.Review(context.Background(), lastAttempt())
			if err != nil {
				t.Fatal(err)
			}
			body := gh.reviews[0].Body
			if !strings.Contains(body, proofreq.RepoFile) || !strings.Contains(body, "NOT_CHECKED") {
				t.Errorf("the review does not say the base %s was not applied:\n%s", proofreq.RepoFile, body)
			}
			if strings.Contains(body, "repo-formal-model") {
				t.Errorf("a rule from a rejected file bound the review:\n%s", body)
			}
			if !strings.Contains(body, "focused-tests") || res.MissingProof < 1 {
				t.Errorf("built-in proof was dropped with the bad file:\n%s", body)
			}
		})
	}
}

func TestAnOmittedCustomProofRowIsRetriedBeforeTheLastAttempt(t *testing.T) {
	r, gh, _ := proofSetup(t)
	eng := &recordingEngine{out: reportWithProof(satisfiedFocusedTestsProof)}
	r.Engines = func(string) (engine.Engine, error) { return eng, nil }
	j := job
	j.ProofRules = []proofreq.Rule{{ID: "operator-soak", Tier: "e2e", Why: "Soak ran.", Paths: []string{"a.go"}}}
	_, err := r.Review(context.Background(), j)
	if err == nil || !strings.Contains(err.Error(), "repo-formal-model, operator-soak") {
		t.Fatalf("Review() error = %v, want the omitted custom rows named so the poller retries", err)
	}
	if len(gh.reviews) != 0 {
		t.Errorf("posted %d reviews, want none before the last attempt", len(gh.reviews))
	}
}

// The echo engine has no rule list of its own, so the review must tell it which
// ids to account for; otherwise a custom rule makes it fail before posting.
func TestTheEchoEngineAccountsForCustomProofRulesOnAFirstAttempt(t *testing.T) {
	r, gh, _ := proofSetup(t)
	echo, err := engine.New("echo", "")
	if err != nil {
		t.Fatal(err)
	}
	r.Engines = func(string) (engine.Engine, error) { return echo, nil }
	j := job
	j.ProofRules = []proofreq.Rule{{ID: "operator-soak", Tier: "e2e", Why: "Soak ran.", Paths: []string{"a.go"}}}
	res, err := r.Review(context.Background(), j)
	if err != nil {
		t.Fatalf("Review() error = %v, want the echo report posted", err)
	}
	if len(gh.reviews) != 1 || res.MissingProof != 3 {
		t.Fatalf("posted %d reviews with %d missing proofs, want 1 with 3", len(gh.reviews), res.MissingProof)
	}
	for _, id := range []string{"focused-tests", "repo-formal-model", "operator-soak"} {
		if want := id + ": required proof is missing"; !strings.Contains(gh.reviews[0].Body, want) {
			t.Errorf("review body lacks %q:\n%s", want, gh.reviews[0].Body)
		}
	}
}

// The fakes ignore ctx, so only matching the proof rules can notice that the
// review was cancelled here.
func TestACancelledReviewStopsAtProofRuleMatching(t *testing.T) {
	r, gh, ws := proofSetup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ws.onRead = cancel
	if _, err := r.Review(ctx, lastAttempt()); !errors.Is(err, context.Canceled) {
		t.Fatalf("Review() error = %v, want context.Canceled", err)
	}
	if len(gh.reviews) != 0 {
		t.Errorf("posted %d reviews, want none", len(gh.reviews))
	}
}

func TestAFailedBaseReadFailsTheReviewSoItIsRetried(t *testing.T) {
	r, gh, ws := proofSetup(t)
	ws.err = errors.New("workspace: git fetch: network down")
	_, err := r.Review(context.Background(), lastAttempt())
	if !errors.Is(err, ws.err) {
		t.Fatalf("Review() error = %v, want the failed base read", err)
	}
	if len(gh.reviews) != 0 {
		t.Errorf("posted %d reviews, want none", len(gh.reviews))
	}
}
