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

func TestEmbeddedPromptModulesAreBehaviorBearing(t *testing.T) {
	// Markdown that is embedded or loaded at runtime (prompt modules,
	// templates, skills) is behavior, not documentation: it owes the tests
	// that pin its contract.
	for _, f := range []string{
		"internal/prompt/modules/core/40-proof.md",
		"skills/eshu/debrief/SKILL.md",
		"internal/service/templates/unit.md",
	} {
		got := ids([]string{f})
		if !slices.Contains(got, "focused-tests") || !slices.Contains(got, "contract-golden") {
			t.Errorf("%s: requirements = %v, want focused-tests and contract-golden", f, got)
		}
	}
	if got := ids([]string{"docs/guide.md"}); len(got) != 0 {
		t.Errorf("plain docs: requirements = %v, want none", got)
	}
}

func TestPollerNeedsRaceButNotQueueContention(t *testing.T) {
	got := ids([]string{"internal/poller/poller.go"})
	if !slices.Contains(got, "race") {
		t.Errorf("requirements = %v, want race for shared-state poller code", got)
	}
	if slices.Contains(got, "contention") {
		t.Errorf("requirements = %v, in-process concurrency must not demand queue contention proof", got)
	}
}

func TestAPISurfaceNeedsContractProof(t *testing.T) {
	// A new or changed API surface owes its contract even when no contract
	// file is in the diff: that absence is exactly the gap being computed.
	for _, f := range []string{
		"go/cmd/api/wiring_router.go",
		"go/internal/query/status_handler.go",
		"go/internal/cli/localsupervisor/mcpbridge.go",
		"internal/httpapi/server.go",
	} {
		if got := ids([]string{f}); !slices.Contains(got, "contract-golden") {
			t.Errorf("%s: requirements = %v, want contract-golden", f, got)
		}
	}
	// A domain handler that serves no API (a reducer work handler) is not
	// an API surface and must not demand contract proof.
	got := ids([]string{"go/internal/reducer/code_import_repo_edge_handler.go"})
	if slices.Contains(got, "contract-golden") {
		t.Errorf("reducer handler: requirements = %v, must not include contract-golden", got)
	}
}

func TestContractFilesClassification(t *testing.T) {
	files := []string{"a.go", "go/internal/query/openapi/spec.go", "api/v1.proto", "testdata/golden/out.json", "go/internal/storage/postgres/schema.go"}
	got := ContractFiles(files)
	if len(got) != 3 {
		t.Errorf("ContractFiles = %v, want openapi, proto, and golden files only", got)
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
