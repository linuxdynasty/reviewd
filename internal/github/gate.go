package github

import (
	"context"
	"net/url"
	"strconv"
	"time"
)

// IssueComment is a conversation comment on a pull request (GitHub serves PR
// conversation comments under the issues endpoint).
type IssueComment struct {
	ID                int64
	Author            string
	AuthorAssociation string
	Body              string
	CreatedAt         time.Time
}

// ListIssueComments lists the conversation comments of a pull request.
func (c *Client) ListIssueComments(ctx context.Context, repo string, number int) ([]IssueComment, error) {
	type commentJSON struct {
		ID                int64     `json:"id"`
		Body              string    `json:"body"`
		AuthorAssociation string    `json:"author_association"`
		CreatedAt         time.Time `json:"created_at"`
		User              struct {
			Login string `json:"login"`
		} `json:"user"`
	}
	path := "/repos/" + repo + "/issues/" + strconv.Itoa(number) + "/comments?per_page=100"
	raw, err := collectFor[commentJSON](ctx, c, ownerOf(repo), path)
	if err != nil {
		return nil, err
	}
	out := make([]IssueComment, len(raw))
	for i, m := range raw {
		out[i] = IssueComment{
			ID:                m.ID,
			Author:            m.User.Login,
			AuthorAssociation: m.AuthorAssociation,
			Body:              m.Body,
			CreatedAt:         m.CreatedAt,
		}
	}
	return out, nil
}

// HasActionRequiredWorkflows reports whether any GitHub Actions workflow run
// on sha is currently paused in status "action_required" (waiting for a
// maintainer to click "Approve and run" on an external pull request).
func (c *Client) HasActionRequiredWorkflows(ctx context.Context, repo, sha string) (bool, error) {
	var wrapper struct {
		TotalCount   int `json:"total_count"`
		WorkflowRuns []struct {
			ID     int64  `json:"id"`
			Status string `json:"status"`
		} `json:"workflow_runs"`
	}
	u := c.baseURL + "/repos/" + repo + "/actions/runs?head_sha=" + url.QueryEscape(sha) + "&status=action_required&per_page=1"
	if _, err := c.getFor(ctx, ownerOf(repo), u, &wrapper); err != nil {
		return false, err
	}
	return wrapper.TotalCount > 0 || len(wrapper.WorkflowRuns) > 0, nil
}
