package ledger

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// maxSampleContracts is how many distinct contracts a Recurrence shows.
const maxSampleContracts = 3

// Finding is one finding of a recorded review. The ledger stores the text as
// given, so the caller removes anything that must not be kept.
type Finding struct {
	// Severity is P0, P1, P2 or P3.
	Severity string
	// Confidence is high, medium or low.
	Confidence string
	// Class names the failure class. It is stored trimmed and lower-cased, so
	// spelling differences in case do not split a group.
	Class string
	// Dir is the directory of the file the finding is about, relative to the
	// repository root, or "." for the root.
	Dir string
	// Contract is the rule or behavior the code violated.
	Contract string
	// Title is the one-line name of the defect.
	Title string
}

// insertFindings writes the findings of e. e.ReviewedAt must be set.
func insertFindings(ctx context.Context, x execer, e Entry) error {
	at := e.ReviewedAt.UTC().Format(time.RFC3339)
	for _, f := range e.Findings {
		_, err := x.ExecContext(ctx,
			`INSERT INTO findings
			 (repo_key, pr, head_sha, severity, confidence, class, dir, contract, title, posted_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			key(e.Repo), e.PR, e.HeadSHA, f.Severity, f.Confidence,
			strings.ToLower(strings.TrimSpace(f.Class)), f.Dir, f.Contract, f.Title, at)
		if err != nil {
			return fmt.Errorf("record finding: %w", err)
		}
	}
	return nil
}

// RecurrenceQuery selects the findings Recurrences groups.
type RecurrenceQuery struct {
	// Repo limits the report to "owner/name", ignoring case. Empty means every
	// repository.
	Repo string
	// Since drops findings posted before it. Zero keeps all of them.
	Since time.Time
	// Min is how many distinct pull requests a group needs to be reported.
	// Several findings from one pull request count once.
	Min int
}

// Recurrence is a group of findings sharing a repository, class and directory.
type Recurrence struct {
	// Repo is "owner/name", spelled as in the group's newest finding's review.
	Repo string `json:"repo"`
	// Class is the failure class, trimmed and lower-cased.
	Class string `json:"class"`
	// Dir is the directory the findings are about, relative to the repository
	// root, or "." for the root.
	Dir string `json:"dir"`
	// Count is the number of findings. A defect left unfixed across pushes is
	// reported by each review, and each report counts.
	Count int `json:"count"`
	// PRs is the number of distinct pull requests the findings came from.
	PRs int `json:"prs"`
	// LastSeen is when the newest finding was posted.
	LastSeen time.Time `json:"last_seen"`
	// Contracts holds up to three distinct contracts, newest first.
	Contracts []string `json:"sample_contracts"`
}

// Recurrences groups the stored findings by repository, class and directory
// and returns the groups seen in at least q.Min distinct pull requests. They
// are ordered by pull requests, then findings, both largest first, then by
// repository (ignoring case), class and directory. The result is never nil.
func (l *Ledger) Recurrences(ctx context.Context, q RecurrenceQuery) ([]Recurrence, error) {
	// Timestamps are stored as UTC RFC 3339 of one width, so they compare as text.
	since := ""
	if !q.Since.IsZero() {
		since = q.Since.UTC().Format(time.RFC3339)
	}
	rows, err := l.db.QueryContext(ctx,
		`SELECT f.repo_key, r.repo, f.pr, f.class, f.dir, f.contract, f.posted_at
		 FROM findings f
		 JOIN reviews r ON r.repo_key = f.repo_key AND r.pr = f.pr AND r.head_sha = f.head_sha
		 WHERE f.posted_at >= ? AND (? = '' OR f.repo_key = ?)
		 ORDER BY f.posted_at DESC, f.rowid DESC`,
		since, key(q.Repo), key(q.Repo))
	if err != nil {
		return nil, fmt.Errorf("query findings: %w", err)
	}
	defer rows.Close()

	type group struct {
		Recurrence
		prs map[int]bool
	}
	groups := map[[3]string]*group{}
	for rows.Next() {
		var repoKey, repo, class, dir, contract, at string
		var pr int
		if err := rows.Scan(&repoKey, &repo, &pr, &class, &dir, &contract, &at); err != nil {
			return nil, fmt.Errorf("query findings: %w", err)
		}
		k := [3]string{repoKey, class, dir}
		g := groups[k]
		if g == nil {
			// Rows arrive newest first, so the first one dates the group.
			seen, err := time.Parse(time.RFC3339, at)
			if err != nil {
				return nil, fmt.Errorf("ledger row has bad timestamp %q: %w", at, err)
			}
			g = &group{Recurrence: Recurrence{Repo: repo, Class: class, Dir: dir, LastSeen: seen}, prs: map[int]bool{}}
			groups[k] = g
		}
		g.Count++
		g.prs[pr] = true
		if len(g.Contracts) < maxSampleContracts && !slices.Contains(g.Contracts, contract) {
			g.Contracts = append(g.Contracts, contract)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("query findings: %w", err)
	}

	out := []Recurrence{}
	for _, g := range groups {
		if len(g.prs) < q.Min {
			continue
		}
		g.PRs = len(g.prs)
		out = append(out, g.Recurrence)
	}
	slices.SortFunc(out, func(a, b Recurrence) int {
		return cmp.Or(
			cmp.Compare(b.PRs, a.PRs),
			cmp.Compare(b.Count, a.Count),
			strings.Compare(strings.ToLower(a.Repo), strings.ToLower(b.Repo)),
			strings.Compare(a.Class, b.Class),
			strings.Compare(a.Dir, b.Dir))
	})
	return out, nil
}
