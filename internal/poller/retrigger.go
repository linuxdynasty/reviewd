package poller

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/ledger"
	"github.com/linuxdynasty/reviewd/internal/targets"
)

// ReviewMetaStore looks up metadata for an already-recorded review head.
// *ledger.Ledger implements it via Get.
type ReviewMetaStore interface {
	Get(ctx context.Context, repo string, pr int, sha string) (ledger.Entry, error)
}

// checkRetriggerComment checks whether an authorized maintainer posted a new
// `/reviewd` (or `/reviewd <sha-prefix>`) comment at or after the recorded
// review of pr.HeadSHA. Quiet PRs whose UpdatedAt predates the review (or has
// not advanced since the last check) make zero GitHub API calls. The matching
// comment id is not consumed until the re-review posts successfully, so
// transient failures retry on the next cycle.
func (p *Poller) checkRetriggerComment(ctx context.Context, r targets.Resolved, pr github.PullRequest, key string, c *cycle) (int64, bool) {
	if p.Comments == nil || len(r.TriggerAuthors) == 0 || pr.UpdatedAt.IsZero() {
		return 0, false
	}
	metaStore, ok := p.Store.(ReviewMetaStore)
	if !ok {
		return 0, false
	}
	entry, err := metaStore.Get(ctx, r.FullName, pr.Number, pr.HeadSHA)
	if err != nil {
		if !errors.Is(err, ledger.ErrNotFound) {
			p.log().Error("ledger metadata lookup failed during retrigger check",
				"repo", r.FullName, "pr", pr.Number, "sha", pr.HeadSHA, "error", err)
		}
		return 0, false
	}
	if entry.ReviewedAt.IsZero() || pr.UpdatedAt.Before(entry.ReviewedAt) {
		return 0, false
	}
	if lastChecked, seen := p.retriggerCheckedAt(key); seen && !pr.UpdatedAt.After(lastChecked) {
		return 0, false
	}

	comments, err := p.Comments.ListIssueComments(ctx, r.FullName, pr.Number)
	if err != nil {
		p.log().Warn("list PR comments failed during retrigger check; skipping until next cycle",
			"repo", r.FullName, "pr", pr.Number, "sha", pr.HeadSHA, "error", err)
		p.noteRateLimit(c, err)
		return 0, false
	}
	maxUsed, err := p.maxTriggerCommentID(ctx, r.FullName, pr.Number)
	if err != nil {
		p.log().Error("max trigger comment lookup failed during retrigger check",
			"repo", r.FullName, "pr", pr.Number, "sha", pr.HeadSHA, "error", err)
		return 0, false
	}

	headLower := strings.ToLower(pr.HeadSHA)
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
		matched, shaPrefix := parseTriggerCommand(cm.Body)
		if !matched {
			continue
		}
		if shaPrefix != "" && !strings.HasPrefix(headLower, shaPrefix) {
			continue
		}
		if cm.CreatedAt.Before(entry.ReviewedAt) {
			p.log().Debug("ignoring pre-review /reviewd comment",
				"repo", r.FullName, "pr", pr.Number, "sha", pr.HeadSHA,
				"comment_id", cm.ID, "created_at", cm.CreatedAt, "reviewed_at", entry.ReviewedAt)
			continue
		}
		if cm.ID > matchID {
			matchID = cm.ID
			matchAuthor = cm.Author
		}
	}
	if matchID == 0 {
		p.markRetriggerChecked(key, pr.UpdatedAt)
		return 0, false
	}
	p.noteRetriggerAttempt(key, matchID)
	p.log().Info("maintainer requested re-review via /reviewd comment",
		"repo", r.FullName, "pr", pr.Number, "sha", pr.HeadSHA,
		"comment_id", matchID, "triggered_by", matchAuthor)
	return matchID, true
}

// recordRetriggerCompletion persists the consumed retrigger comment id after a
// re-review posts successfully, preventing replay across restarts.
func (p *Poller) recordRetriggerCompletion(ctx context.Context, job Job, key string, sink outcomeSink) bool {
	if err := p.recordTriggerApproval(ctx, job.Repo, job.PR.Number, job.PR.HeadSHA, key, job.RetriggerCommentID); err != nil {
		sink.noteRecordError()
		p.log().Error("re-review posted but trigger approval write failed; this comment may retrigger again",
			"repo", job.Repo, "pr", job.PR.Number, "sha", job.PR.HeadSHA,
			"comment_id", job.RetriggerCommentID, "error", err)
		return false
	}
	p.markRetriggerChecked(key, job.PR.UpdatedAt)
	p.clearFailures(key)
	return true
}

func (p *Poller) retriggerCheckedAt(key string) (time.Time, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	t, ok := p.lastRetriggerCheck[key]
	return t, ok
}

func (p *Poller) markRetriggerChecked(key string, updatedAt time.Time) {
	if updatedAt.IsZero() {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.lastRetriggerCheck == nil {
		p.lastRetriggerCheck = map[string]time.Time{}
	}
	if updatedAt.After(p.lastRetriggerCheck[key]) {
		p.lastRetriggerCheck[key] = updatedAt
	}
}

// noteRetriggerAttempt resets the failure budget and any stale CI wait start
// time when a newer maintainer retrigger comment arrives for this head.
func (p *Poller) noteRetriggerAttempt(key string, commentID int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.retriggerAttemptID == nil {
		p.retriggerAttemptID = map[string]int64{}
	}
	if p.retriggerAttemptID[key] != commentID {
		p.retriggerAttemptID[key] = commentID
		delete(p.failures, key)
		delete(p.firstPending, key)
	}
}

func (p *Poller) clearFailures(key string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.failures, key)
}
