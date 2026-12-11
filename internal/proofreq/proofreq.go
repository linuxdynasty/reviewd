// Package proofreq computes, deterministically from the changed file paths,
// which proof a pull request owes. It is the machine half of the proof-tier
// rules: the reviewer engine still judges whether the evidence is sound, but
// it no longer chooses whether a tier applies, so a required tier cannot be
// talked away or silently deferred.
//
// The mapping is path-based and conservative in both directions: a surface
// that can break under contention, at scale, or across a producer/consumer
// boundary owes that proof, and a change that touches no such surface (for
// example documentation only) owes none of it.
package proofreq

import (
	"path"
	"strings"
)

// Requirement is one proof row a change owes.
type Requirement struct {
	// ID is the stable name the engine reports back in its proof rows.
	ID string
	// Tier names the proof tier, in the vocabulary of the review method.
	Tier string
	// Why says what this proof must show for this change.
	Why string
	// CheckPatterns are lowercase words a CI check name may carry when it
	// runs this proof. A substring match lists a check as a lead or lets it
	// veto; only a whole-word match settles the requirement (see CIVerified).
	// Empty means CI names cannot evidence it (the reviewer must run or read
	// it itself).
	CheckPatterns []string
	// Artifacts are the kinds of verification artifact (from ArtifactKinds)
	// this proof is expected to leave, such as screenshots or before/after
	// measurements.
	Artifacts []string
	// Source is where the requirement came from; empty is built-in.
	Source Source
	// Assumed is set on a custom requirement applied without a match, because
	// matching the change's paths against its rule reached the work limit.
	Assumed bool
}

// catalog is every requirement, in the order requirements are reported.
var catalog = []Requirement{
	{
		ID: "focused-tests", Tier: "unit or static",
		Why:           "Focused tests for the changed packages ran and passed, and a new or changed test would fail on the bug or behavior it guards.",
		CheckPatterns: []string{"test", "core", "unit"},
	},
	{
		ID: "race", Tier: "integration against real dependencies",
		Why:           "The changed packages pass under the race detector; shared state touched by the change is exercised concurrently, not only sequentially.",
		CheckPatterns: []string{"race"},
	},
	{
		ID: "live-postgres", Tier: "integration against real dependencies",
		Why:           "Live tests against a real database ran (not DSN-skipped) for the changed SQL, schema, or storage behavior.",
		CheckPatterns: []string{"postgres", "live", "migration"},
	},
	{
		ID: "contention", Tier: "scaled or performance",
		Why:           "Concurrent producers/workers contend for the changed claim, lease, or queue path in a real-dependency test, proving ordering, idempotency, and no deadlock or starvation under a backlog.",
		CheckPatterns: []string{"contention", "race"},
	},
	{
		ID: "producer-consumer", Tier: "contract, golden, snapshot, or replay",
		Why:           "A producer-to-consumer proof: what the producer emits or re-emits (including duplicate and re-ingested input) converges to the consumer-visible result, and the system quiesces instead of re-enqueueing itself.",
		CheckPatterns: []string{"replay", "golden", "e2e", "ifa", "determinism"},
	},
	{
		ID: "scaled-perf", Tier: "scaled or performance",
		Why:           "Before/after measurement on the same input shape at production-like cardinality (hot key, fan-out, or backlog depth), with the budget it must stay inside.",
		CheckPatterns: []string{"bench", "benchmark", "scale", "latency"},
		Artifacts:     []string{"measurement"},
	},
	{
		ID: "contract-golden", Tier: "contract, golden, snapshot, or replay",
		Why:           "Committed contract, golden, or snapshot assertions pin the exact changed output shape and would fail on a drift. When an API, MCP, or route surface changed, the committed contract (OpenAPI or equivalent) must cover the new or changed operations and shapes: evidence is the contract change in this diff, or a citation of the existing contract entry that already covers them.",
		CheckPatterns: []string{"golden", "contract", "openapi", "snapshot", "replay"},
	},
	{
		ID: "ui-runtime", Tier: "end-to-end or deployed",
		Why:           "The changed UI ran in a real browser, not only in a unit render: an E2E or Playwright run exercised the changed component or page and its interactions, and an accessibility check passed on it. A visual change carries before and after screenshots.",
		CheckPatterns: []string{"e2e", "playwright", "cypress", "a11y", "accessibility", "visual"},
		Artifacts:     []string{"screenshot"},
	},
	{
		ID: "flow-diagram", Tier: "unit or static",
		Why:           "If the change alters flow topology (a stage, queue, store, ownership boundary, or producer/consumer edge), the owning flow diagram or architecture record changed with it; otherwise state why the topology is unchanged.",
		CheckPatterns: nil,
	},
}

var byID = func() map[string]Requirement {
	m := make(map[string]Requirement, len(catalog))
	for _, r := range catalog {
		m[r.ID] = r
	}
	return m
}()

// IDs returns the requirement ids, in catalog order.
func IDs(reqs []Requirement) []string {
	out := make([]string, len(reqs))
	for i, r := range reqs {
		out[i] = r.ID
	}
	return out
}

// AllIDs returns every requirement id in the catalog, in catalog order.
func AllIDs() []string {
	return IDs(catalog)
}

// ForFiles returns the proof the change described by files owes, in catalog
// order with no duplicates. Pure documentation changes owe nothing.
func ForFiles(files []string) []Requirement {
	need := map[string]bool{}
	for _, f := range files {
		lower := strings.ToLower(f)
		if isDoc(lower) {
			// Markdown that a binary embeds or an agent loads at runtime
			// (prompt modules, templates, skills) is behavior-bearing: it
			// owes the tests that pin its contract, like code does.
			if isBehaviorDoc(lower) {
				need["focused-tests"] = true
				need["contract-golden"] = true
			}
			continue
		}
		if isSource(lower) || isTest(lower) {
			need["focused-tests"] = true
		}
		postgres := hasAny(lower, "postgres", "migration") || strings.HasSuffix(lower, ".sql")
		// Queue-shaped surfaces owe real contention proof; merely
		// concurrent in-process shared state (a poller, a worker pool)
		// owes the race detector, not a queue contention suite.
		queueish := hasAny(lower, "queue", "claim", "lease", "reducer", "projector")
		racey := queueish || hasAny(lower, "poller", "worker", "concurr")
		hot := hasAny(lower, "reducer", "projector", "materializ", "cypher", "queryplan", "storage/", "ingester")
		flow := hasAny(lower, "queue", "reducer", "projector", "ingester", "pipeline", ".github/workflows/")
		if postgres {
			need["live-postgres"] = true
		}
		if racey {
			need["race"] = true
		}
		if queueish {
			need["contention"] = true
		}
		if hasAny(lower, "enqueue", "reducer", "projector", "ingester", "projection") {
			need["producer-consumer"] = true
		}
		if hot {
			need["scaled-perf"] = true
		}
		if hasAny(lower, "openapi", "schema", "golden", "snapshot", "serial") || isAPISurface(lower) {
			need["contract-golden"] = true
		}
		if flow {
			need["flow-diagram"] = true
		}
		if isUISurface(lower) {
			need["ui-runtime"] = true
		}
	}
	var out []Requirement
	for _, r := range catalog {
		if need[r.ID] {
			out = append(out, r)
		}
	}
	return out
}

// ByID returns the catalog requirement with that id.
func ByID(id string) (Requirement, bool) {
	r, ok := byID[id]
	return r, ok
}

// ContractFiles returns the changed files that carry a consumer-facing
// contract: an OpenAPI (or equivalent) spec, golden or snapshot outputs,
// or an interface definition. A database schema is not a contract here.
func ContractFiles(files []string) []string {
	var out []string
	for _, f := range files {
		lower := strings.ToLower(f)
		if hasAny(lower, "openapi", "golden", "snapshot", "contract") || strings.HasSuffix(lower, ".proto") {
			out = append(out, f)
		}
	}
	return out
}

// isAPISurface reports whether a path plausibly defines or serves a
// consumer-facing API: route wiring, an api package, an MCP surface, or a
// handler in an API-serving tree. A domain work handler (for example a
// reducer handler) is not one.
func isAPISurface(lower string) bool {
	if strings.Contains(lower, "mcp") || strings.Contains(lower, "httpapi") ||
		strings.Contains(lower, "/api/") || strings.HasPrefix(lower, "api/") ||
		strings.Contains(lower, "/routes/") || hasAny(lower, "_router", "router_", "routes.go", "routes.ts", "routes.py") {
		return true
	}
	return strings.Contains(lower, "handler") && hasAny(lower, "query", "api", "http")
}

// TestFiles returns the changed files that are tests or test fixtures.
func TestFiles(files []string) []string {
	var out []string
	for _, f := range files {
		if isTest(strings.ToLower(f)) {
			out = append(out, f)
		}
	}
	return out
}

// DiagramFiles returns the changed files that carry a flow diagram or an
// architecture record.
func DiagramFiles(files []string) []string {
	var out []string
	for _, f := range files {
		lower := strings.ToLower(f)
		base := path.Base(lower)
		if strings.Contains(lower, "diagram") || strings.HasSuffix(lower, ".mmd") ||
			strings.HasSuffix(lower, ".puml") || strings.HasSuffix(lower, ".plantuml") ||
			(strings.Contains(base, "architecture") && isDoc(lower)) {
			out = append(out, f)
		}
	}
	return out
}

func hasAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func isDoc(lower string) bool {
	return hasAny(path.Ext(lower), ".md", ".markdown", ".rst", ".txt", ".adoc")
}

// isBehaviorDoc reports whether a documentation-extension file is loaded
// as behavior at runtime: an embedded prompt module, a template, or a
// skill/agent instruction file. Prose in a docs tree is not.
func isBehaviorDoc(lower string) bool {
	return hasAny(lower, "prompt", "template", "skill", "agent") || strings.Contains(lower, "/modules/")
}

var sourceExts = map[string]bool{
	".go": true, ".py": true, ".js": true, ".ts": true, ".tsx": true, ".jsx": true,
	".rs": true, ".java": true, ".c": true, ".cc": true, ".cpp": true, ".h": true,
	".sh": true, ".sql": true, ".rb": true, ".php": true, ".kt": true, ".swift": true,
}

func isSource(lower string) bool { return sourceExts[path.Ext(lower)] && !isTest(lower) }

func isTest(lower string) bool {
	base := path.Base(lower)
	return strings.HasSuffix(lower, "_test.go") || strings.Contains(lower, "/tests/") ||
		strings.HasPrefix(lower, "tests/") || strings.Contains(lower, "testdata") ||
		strings.Contains(lower, "__tests__/") ||
		strings.Contains(base, "_test.") || strings.HasPrefix(base, "test_") ||
		strings.Contains(base, ".test.") ||
		// Elsewhere "spec" means specification, as in openapi.spec.yaml.
		(strings.Contains(base, ".spec.") && jsExts[path.Ext(base)])
}

// jsExts are the JavaScript and TypeScript code extensions, where ".spec."
// before the extension names a test.
var jsExts = map[string]bool{".ts": true, ".tsx": true, ".js": true, ".jsx": true, ".mjs": true, ".cjs": true}
