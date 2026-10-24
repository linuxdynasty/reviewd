package targets

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/config"
)

// fakeLister serves canned org listings and can fail per org.
type fakeLister struct {
	orgs map[string][]Repo
	errs map[string]error
}

func (f fakeLister) ListOrgRepos(_ context.Context, org string) ([]Repo, error) {
	if err := f.errs[org]; err != nil {
		return nil, err
	}
	return f.orgs[org], nil
}

func names(rs []Resolved) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = r.FullName
	}
	return out
}

func parse(t *testing.T, src string) *config.Config {
	t.Helper()
	cfg, err := config.Parse([]byte(src))
	if err != nil {
		t.Fatalf("config.Parse() error = %v", err)
	}
	return cfg
}

func TestResolveOrgSkipsArchivedForksAndExcluded(t *testing.T) {
	cfg := parse(t, `
[[targets]]
org = "eshu-hq"
exclude = ["Skip-Me"]
`)
	lister := fakeLister{orgs: map[string][]Repo{"eshu-hq": {
		{FullName: "eshu-hq/eshu"},
		{FullName: "eshu-hq/old", Archived: true},
		{FullName: "eshu-hq/forked", Fork: true},
		{FullName: "eshu-hq/skip-me"},
		{FullName: "eshu-hq/collector-jira"},
	}}}

	got, err := Resolve(context.Background(), cfg, lister)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	want := []string{"eshu-hq/collector-jira", "eshu-hq/eshu"}
	if !reflect.DeepEqual(names(got), want) {
		t.Errorf("repos = %v, want %v (sorted, archived/fork/excluded removed, exclude is case-insensitive)", names(got), want)
	}
}

func TestResolveExplicitRepoWinsOverOrgAndOverridesEngine(t *testing.T) {
	cfg := parse(t, `
[defaults]
engine = "muse"

[[targets]]
org = "eshu-hq"

[[targets]]
repo = "eshu-hq/eshu"
engine = "claude"
`)
	lister := fakeLister{orgs: map[string][]Repo{"eshu-hq": {
		{FullName: "eshu-hq/eshu"},
		{FullName: "eshu-hq/other"},
	}}}

	got, err := Resolve(context.Background(), cfg, lister)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2 (no duplicate for eshu-hq/eshu): %v", len(got), names(got))
	}
	engines := map[string]string{}
	for _, r := range got {
		engines[r.FullName] = r.Engine
	}
	if engines["eshu-hq/eshu"] != "claude" {
		t.Errorf("explicit repo engine = %q, want claude", engines["eshu-hq/eshu"])
	}
	if engines["eshu-hq/other"] != "muse" {
		t.Errorf("org repo engine = %q, want muse", engines["eshu-hq/other"])
	}
}

func TestResolveDedupesCaseInsensitively(t *testing.T) {
	cfg := parse(t, `
[[targets]]
repo = "LinuxDynasty/FleetBoard"

[[targets]]
org = "linuxdynasty"
`)
	lister := fakeLister{orgs: map[string][]Repo{"linuxdynasty": {
		{FullName: "linuxdynasty/fleetboard"},
	}}}

	got, err := Resolve(context.Background(), cfg, lister)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if len(got) != 1 {
		t.Errorf("len = %d, want 1: %v", len(got), names(got))
	}
}

func TestResolveKeepsGoingWhenOneOrgListingFails(t *testing.T) {
	cfg := parse(t, `
[[targets]]
org = "good-org"

[[targets]]
org = "broken-org"

[[targets]]
repo = "solo/repo"
`)
	lister := fakeLister{
		orgs: map[string][]Repo{"good-org": {{FullName: "good-org/a"}}},
		errs: map[string]error{"broken-org": errors.New("403 rate limited")},
	}

	got, err := Resolve(context.Background(), cfg, lister)
	if err == nil || !strings.Contains(err.Error(), "broken-org") || !strings.Contains(err.Error(), "403 rate limited") {
		t.Fatalf("error = %v, want it to name broken-org and the cause", err)
	}
	want := []string{"good-org/a", "solo/repo"}
	if !reflect.DeepEqual(names(got), want) {
		t.Errorf("partial results = %v, want %v so one bad org does not stop all reviews", names(got), want)
	}
}

func TestResolveExplicitRepoNeedsNoListing(t *testing.T) {
	cfg := parse(t, "[[targets]]\nrepo = \"a/b\"\n")
	got, err := Resolve(context.Background(), cfg, fakeLister{errs: map[string]error{"a": errors.New("must not be called")}})
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if !reflect.DeepEqual(names(got), []string{"a/b"}) {
		t.Errorf("repos = %v, want [a/b]", names(got))
	}
}
