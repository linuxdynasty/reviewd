// Package targets turns the configured org and repo targets into the concrete
// list of repositories to poll.
package targets

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/linuxdynasty/reviewd/internal/config"
	"github.com/linuxdynasty/reviewd/internal/proofreq"
)

// Repo is one repository as reported by the hosting API.
type Repo struct {
	// FullName is "owner/name".
	FullName string
	// Archived repositories are read-only and are never reviewed.
	Archived bool
	// Fork repositories are skipped in org expansion.
	Fork bool
}

// RepoLister lists the repositories of an organization. The GitHub client
// implements it; tests use a fake.
type RepoLister interface {
	ListOrgRepos(ctx context.Context, org string) ([]Repo, error)
}

// Resolved is one repository to poll, with its engine and PR-trigger settings
// resolved against the config defaults.
type Resolved struct {
	FullName           string
	Engine             string
	Model              string
	ReasoningEffort    string
	AutoReviewGated    bool
	AutoReviewAuthors  []string
	ExternalPRTrigger  string
	TriggerAuthors     []string
	WaitForChecksScope string
	// ProofRules are the target's operator proof rules.
	ProofRules []proofreq.Rule
}

func resolvedFrom(fullName string, eff config.Effective) Resolved {
	return Resolved{
		FullName:           fullName,
		Engine:             eff.Engine,
		Model:              eff.Model,
		ReasoningEffort:    eff.ReasoningEffort,
		AutoReviewGated:    eff.AutoReviewGated,
		AutoReviewAuthors:  eff.AutoReviewAuthors,
		ExternalPRTrigger:  eff.ExternalPRTrigger,
		TriggerAuthors:     eff.TriggerAuthors,
		WaitForChecksScope: eff.WaitForChecksScope,
		ProofRules:         eff.ProofRules,
	}
}

// Resolve expands cfg.Targets into a deduplicated list sorted by name
// (case-insensitive).
//
// An org target lists the org and keeps every repository that is not archived,
// not a fork, and not in the target's exclude list. A repo target is taken
// as written and is never listed. When a repository is selected more than
// once, an explicit repo target wins over an org target, and the first org
// target wins over a later one.
//
// A failing org listing does not stop the others: Resolve returns every
// repository it could resolve together with a joined error naming each org
// that failed, so one rate-limited org cannot silence all reviews.
func Resolve(ctx context.Context, cfg *config.Config, lister RepoLister) ([]Resolved, error) {
	byKey := make(map[string]Resolved)
	var errs []error

	for _, t := range cfg.Targets {
		if t.Org == "" {
			continue
		}
		repos, err := lister.ListOrgRepos(ctx, t.Org)
		if err != nil {
			errs = append(errs, fmt.Errorf("list org %q: %w", t.Org, err))
			continue
		}
		eff := cfg.Effective(t)
		excluded := excludeSet(t.Exclude)
		for _, r := range repos {
			if r.Archived || r.Fork || excluded[strings.ToLower(repoName(r.FullName))] {
				continue
			}
			key := strings.ToLower(r.FullName)
			if _, taken := byKey[key]; !taken {
				byKey[key] = resolvedFrom(r.FullName, eff)
			}
		}
	}

	for _, t := range cfg.Targets {
		if t.Repo == "" {
			continue
		}
		eff := cfg.Effective(t)
		byKey[strings.ToLower(t.Repo)] = resolvedFrom(t.Repo, eff)
	}

	out := make([]Resolved, 0, len(byKey))
	for _, r := range byKey {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].FullName) < strings.ToLower(out[j].FullName)
	})
	return out, errors.Join(errs...)
}

func excludeSet(names []string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, n := range names {
		set[strings.ToLower(n)] = true
	}
	return set
}

// repoName returns the part of "owner/name" after the slash.
func repoName(fullName string) string {
	_, name, _ := strings.Cut(fullName, "/")
	return name
}
