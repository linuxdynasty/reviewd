package proofreq

import (
	"slices"
	"testing"
)

func ids(files []string) []string { return IDs(ForFiles(files)) }

func TestDocsOnlyNeedsNoProof(t *testing.T) {
	if got := ids([]string{"README.md", "docs/guide.md"}); len(got) != 0 {
		t.Errorf("docs-only requirements = %v, want none", got)
	}
}

func TestPlainCodeNeedsFocusedTestsOnly(t *testing.T) {
	got := ids([]string{"internal/parser/parse.go", "internal/parser/parse_test.go"})
	want := []string{"focused-tests"}
	if !slices.Equal(got, want) {
		t.Errorf("requirements = %v, want %v", got, want)
	}
}

func TestQueuePostgresChangeNeedsTheFullLadder(t *testing.T) {
	got := ids([]string{"go/internal/storage/postgres/reducer_queue_claim.go"})
	for _, want := range []string{"focused-tests", "race", "live-postgres", "contention", "producer-consumer", "scaled-perf", "flow-diagram"} {
		if !slices.Contains(got, want) {
			t.Errorf("requirements = %v, missing %q", got, want)
		}
	}
}

func TestMigrationNeedsLivePostgres(t *testing.T) {
	got := ids([]string{"migrations/359_carry.sql"})
	if !slices.Contains(got, "live-postgres") {
		t.Errorf("requirements = %v, want live-postgres", got)
	}
}

func TestOpenAPIChangeNeedsContractProofNotContention(t *testing.T) {
	got := ids([]string{"go/internal/query/openapi/paths/status/compare.go"})
	if !slices.Contains(got, "contract-golden") {
		t.Errorf("requirements = %v, want contract-golden", got)
	}
	if slices.Contains(got, "contention") {
		t.Errorf("requirements = %v, an OpenAPI shape file must not demand contention proof", got)
	}
}

func TestTestOnlyChangeStillNeedsItsTestsRun(t *testing.T) {
	got := ids([]string{"internal/queue/claim_test.go"})
	if !slices.Contains(got, "focused-tests") || !slices.Contains(got, "contention") {
		t.Errorf("requirements = %v, want focused-tests and contention", got)
	}
}

func TestRequirementsAreStableAndUnique(t *testing.T) {
	files := []string{"a/reducer/x.go", "b/reducer/y.go", "c/postgres/z.go"}
	got := ids(files)
	seen := map[string]bool{}
	for _, id := range got {
		if seen[id] {
			t.Errorf("duplicate requirement %q in %v", id, got)
		}
		seen[id] = true
	}
	if again := ids(files); !slices.Equal(got, again) {
		t.Errorf("unstable order: %v vs %v", got, again)
	}
}

func TestFileClassificationHelpers(t *testing.T) {
	files := []string{"a/x_test.go", "a/x.go", "docs/diagrams/flow.mmd", "docs/architecture-diagram.md", "tests/run.sh"}
	if got := TestFiles(files); len(got) != 2 {
		t.Errorf("TestFiles = %v, want the _test.go and tests/ files", got)
	}
	if got := DiagramFiles(files); len(got) != 2 {
		t.Errorf("DiagramFiles = %v, want both diagram files", got)
	}
}
