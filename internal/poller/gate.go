package poller

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/linuxdynasty/reviewd/internal/config"
	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/targets"
)

// WorkflowChecker checks whether GitHub Actions has workflows awaiting
// maintainer approval ("Approve and run") on a commit. *github.Client
// implements it.
type WorkflowChecker interface {
	HasActionRequiredWorkflows(ctx context.Context, repo, sha string) (bool, error)
}

// CommentLister lists pull request conversation comments. *github.Client
// implements it.
type CommentLister interface {
	ListIssueComments(ctx context.Context, repo string, number int) ([]github.IssueComment, error)
}

// TriggerStore persists maintainer `/reviewd` trigger approvals per PR head so
// approvals survive restarts, allow transient retries of the same head, and
// cannot be replayed on later pushes. *ledger.Ledger implements it.
type TriggerStore interface {
	TriggerApproved(ctx context.Context, repo string, pr int, sha string) (bool, error)
	MaxTriggerCommentID(ctx context.Context, repo string, pr int) (int64, error)
	RecordTriggerApproval(ctx context.Context, repo string, pr int, sha string, commentID int64) (bool, error)
}

// authorMatches reports whether a GitHub user login or author association
// matches any rule in rules (case-insensitive login or @owner/@member/@collaborator).
func authorMatches(login, association string, rules []string) bool {
	login = strings.TrimSpace(login)
	assoc := strings.ToUpper(strings.TrimSpace(association))
	for _, raw := range rules {
		rule := strings.TrimSpace(raw)
		if rule == "" {
			continue
		}
		if strings.HasPrefix(rule, "@") {
			role := strings.ToUpper(strings.TrimPrefix(rule, "@"))
			if role != "" && assoc == role {
				return true
			}
			continue
		}
		if login != "" && strings.EqualFold(login, rule) {
			return true
		}
	}
	return false
}

// parseTriggerCommand scans a PR comment body for a standalone `/reviewd` or
// `/reviewd <sha-prefix>` line. Markdown blockquotes (`> /reviewd`), fenced
// code blocks (``` / ~~~), and inline prose mentions do not match.
func parseTriggerCommand(body string) (matched bool, shaPrefix string) {
	var fence byte
	var fenceLen int
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if fch, flen := fenceMarker(trimmed); flen >= 3 {
			if fence == 0 {
				fence, fenceLen = fch, flen
				continue
			}
			if fch == fence && flen >= fenceLen && strings.TrimSpace(trimmed[flen:]) == "" {
				fence, fenceLen = 0, 0
				continue
			}
		}
		if fence != 0 || trimmed == "" || strings.HasPrefix(trimmed, ">") {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) == 0 || !strings.EqualFold(fields[0], "/reviewd") {
			continue
		}
		if len(fields) == 1 {
			return true, ""
		}
		if len(fields) == 2 && isHexSHAPrefix(fields[1]) {
			return true, strings.ToLower(fields[1])
		}
	}
	return false, ""
}

func fenceMarker(trimmed string) (byte, int) {
	if len(trimmed) < 3 || (trimmed[0] != '`' && trimmed[0] != '~') {
		return 0, 0
	}
	ch := trimmed[0]
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if ch == '`' && strings.ContainsRune(trimmed[n:], '`') {
		return 0, 0
	}
	return ch, n
}

func isHexSHAPrefix(s string) bool {
	if len(s) < 7 || len(s) > 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isDigit := c >= '0' && c <= '9'
		isLower := c >= 'a' && c <= 'f'
		isUpper := c >= 'A' && c <= 'F'
		if !isDigit && !isLower && !isUpper {
			return false
		}
	}
	return true
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func prKey(repo string, pr int) string {
	return fmt.Sprintf("%s#%d", strings.ToLower(repo), pr)
}

// deferForWorkflowApproval reports whether GitHub Actions has workflows paused
// in status "action_required" on pr.HeadSHA. Unlike pending CI checks, a
// workflow awaiting maintainer approval never times out.
func (p *Poller) deferForWorkflowApproval(ctx context.Context, repo string, pr github.PullRequest, key string, c *cycle) bool {
	if p.Workflows == nil {
		return false
	}
	waiting, err := p.Workflows.HasActionRequiredWorkflows(ctx, repo, pr.HeadSHA)
	if err != nil {
		var api *github.APIError
		if errors.As(err, &api) && (api.Status == http.StatusForbidden || api.Status == http.StatusNotFound) {
			if p.markActionsWarned(repo) {
				p.log().Warn("workflow approval check unavailable; grant actions:read to hold PRs awaiting Approve and run",
					"repo", repo, "status", api.Status, "error", err)
			}
			return false
		}
		p.log().Warn("check action_required workflows failed; deferring review to next cycle",
			"repo", repo, "pr", pr.Number, "sha", pr.HeadSHA, "error", err)
		p.noteRateLimit(c, err)
		c.update(func(s *Stats) { s.WaitingForChecks++ })
		return true
	}
	if !waiting {
		return false
	}
	p.publishStatus(ctx, repo, pr.HeadSHA, key, "pending", "waiting for workflow approval", "")
	c.update(func(s *Stats) { s.WaitingForChecks++ })
	p.log().Info("waiting for GitHub Actions workflow approval before review",
		"repo", repo, "pr", pr.Number, "sha", pr.HeadSHA)
	return true
}

// deferForExternalGate checks whether an open PR requires a maintainer trigger
// before spending review credits. It returns (deferPR, checksAlreadyVerified).
// When checksAlreadyVerified is true, CI check runs were already fetched and
// confirmed complete so the caller need not re-fetch them.
func (p *Poller) deferForExternalGate(ctx context.Context, r targets.Resolved, pr github.PullRequest, key string, c *cycle) (bool, bool) {
	if !r.AutoReviewGated || p.BypassGate {
		return false, false
	}
	if authorMatches(pr.Author, pr.AuthorAssociation, r.AutoReviewAuthors) {
		return false, false
	}

	approved, failed := p.checkCommentTrigger(ctx, r, pr, key, c)
	if failed {
		return true, false
	}
	if approved {
		return false, false
	}

	if r.ExternalPRTrigger == config.ExternalPRTriggerCIOrComment && p.Checks != nil {
		deferred, completedNonIgnored := p.checkRunsForGate(ctx, r.FullName, pr, key, c)
		if deferred {
			return true, false
		}
		if completedNonIgnored > 0 {
			return false, true
		}
	}

	desc := fmt.Sprintf("awaiting maintainer: comment /reviewd %s", shortSHA(pr.HeadSHA))
	p.publishStatus(ctx, r.FullName, pr.HeadSHA, key, "pending", desc, "")
	c.update(func(s *Stats) { s.AwaitingApproval++ })
	p.log().Info("PR author outside auto_review_authors; awaiting maintainer trigger",
		"repo", r.FullName, "pr", pr.Number, "sha", pr.HeadSHA,
		"author", pr.Author, "author_association", pr.AuthorAssociation,
		"external_pr_trigger", r.ExternalPRTrigger)
	return true, false
}

// checkCommentTrigger reports whether pr.HeadSHA is approved via a maintainer
// `/reviewd` comment (either already persisted for this head or newly claimed).
// When failed is true, a transient API or store error occurred and the caller
// must fail closed and retry on the next cycle.
func (p *Poller) checkCommentTrigger(ctx context.Context, r targets.Resolved, pr github.PullRequest, key string, c *cycle) (approved, failed bool) {
	already, err := p.isTriggerApproved(ctx, r.FullName, pr.Number, pr.HeadSHA, key)
	if err != nil {
		p.log().Error("trigger approval lookup failed; deferring PR",
			"repo", r.FullName, "pr", pr.Number, "sha", pr.HeadSHA, "error", err)
		c.update(func(s *Stats) { s.AwaitingApproval++ })
		return false, true
	}
	if already {
		return true, false
	}
	if p.Comments == nil || len(r.TriggerAuthors) == 0 {
		return false, false
	}
	comments, err := p.Comments.ListIssueComments(ctx, r.FullName, pr.Number)
	if err != nil {
		p.log().Warn("list PR comments failed; deferring gated PR to next cycle",
			"repo", r.FullName, "pr", pr.Number, "sha", pr.HeadSHA, "error", err)
		p.noteRateLimit(c, err)
		c.update(func(s *Stats) { s.AwaitingApproval++ })
		return false, true
	}
	maxUsed, err := p.maxTriggerCommentID(ctx, r.FullName, pr.Number)
	if err != nil {
		p.log().Error("max trigger comment lookup failed; deferring PR",
			"repo", r.FullName, "pr", pr.Number, "sha", pr.HeadSHA, "error", err)
		c.update(func(s *Stats) { s.AwaitingApproval++ })
		return false, true
	}
	headLower := strings.ToLower(pr.HeadSHA)
	// Scan newest to oldest so the most recent matching trigger comment wins.
	var matchID int64
	var matchAuthor string
	for i := len(comments) - 1; i >= 0; i-- {
		cm := comments[i]
		if cm.ID <= maxUsed {
			continue
		}
		if !authorMatches(cm.Author, cm.AuthorAssociation, r.TriggerAuthors) {
			continue
		}
		ok, shaPrefix := parseTriggerCommand(cm.Body)
		if !ok {
			continue
		}
		if shaPrefix != "" && !strings.HasPrefix(headLower, shaPrefix) {
			continue
		}
		if cm.ID > matchID {
			matchID = cm.ID
			matchAuthor = cm.Author
		}
	}
	if matchID == 0 {
		return false, false
	}
	if err := p.recordTriggerApproval(ctx, r.FullName, pr.Number, pr.HeadSHA, key, matchID); err != nil {
		p.log().Error("record trigger approval failed; deferring PR",
			"repo", r.FullName, "pr", pr.Number, "sha", pr.HeadSHA, "comment_id", matchID, "error", err)
		c.update(func(s *Stats) { s.AwaitingApproval++ })
		return false, true
	}
	p.log().Info("maintainer triggered review via /reviewd comment",
		"repo", r.FullName, "pr", pr.Number, "sha", pr.HeadSHA,
		"comment_id", matchID, "triggered_by", matchAuthor)
	return true, false
}

func (p *Poller) isTriggerApproved(ctx context.Context, repo string, pr int, sha, key string) (bool, error) {
	if p.Triggers != nil {
		return p.Triggers.TriggerApproved(ctx, repo, pr, sha)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.memApprovedHeads[key], nil
}

func (p *Poller) maxTriggerCommentID(ctx context.Context, repo string, pr int) (int64, error) {
	if p.Triggers != nil {
		return p.Triggers.MaxTriggerCommentID(ctx, repo, pr)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.memMaxTriggerID[prKey(repo, pr)], nil
}

func (p *Poller) recordTriggerApproval(ctx context.Context, repo string, pr int, sha, key string, commentID int64) error {
	if p.Triggers != nil {
		_, err := p.Triggers.RecordTriggerApproval(ctx, repo, pr, sha, commentID)
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.memApprovedHeads == nil {
		p.memApprovedHeads = map[string]bool{}
	}
	if p.memMaxTriggerID == nil {
		p.memMaxTriggerID = map[string]int64{}
	}
	p.memApprovedHeads[key] = true
	pk := prKey(repo, pr)
	if commentID > p.memMaxTriggerID[pk] {
		p.memMaxTriggerID[pk] = commentID
	}
	return nil
}

func (p *Poller) markActionsWarned(repo string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.actionsWarned == nil {
		p.actionsWarned = map[string]bool{}
	}
	k := strings.ToLower(repo)
	if p.actionsWarned[k] {
		return false
	}
	p.actionsWarned[k] = true
	return true
}
