package app

import (
	"context"
	"strings"
	"testing"
)

const coreProofRule = `
[[proof_rules]]
id = "core-proof"
tier = "contract"
why = "The core contract suite ran."
paths = ["core/**"]
`

// Moving a file out of a guarded tree changes that tree, so a rename must not
// shed the proof the old path owes.
func TestARenameOutOfAGuardedPathStillOwesItsProofRule(t *testing.T) {
	const body = "package x\n\nfunc X() int { return 1 }\n"
	remote, base, head := gitRemoteWith(t,
		map[string]string{".reviewd.toml": coreProofRule, "core/x.go": body},
		map[string]string{"moved/x.go": body}, []string{"core/x.go"})
	e := newEnv(t)
	e.gh = newFakeGitHub(t, base, head)
	e.gh.diffText = "diff --git a/core/x.go b/moved/x.go\nsimilarity index 100%\nrename from core/x.go\nrename to moved/x.go\n"
	e.gh.filesJSON = `[{"filename":"moved/x.go","previous_filename":"core/x.go","status":"renamed","additions":0,"deletions":0}]`
	e.opts.APIBase = e.gh.srv.URL
	e.opts.RemoteURL = func(string) string { return "file://" + remote }

	a, err := New(context.Background(), testConfig(t, e.state, ""), e.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	st, err := a.Once(context.Background())
	if err != nil || st.Reviewed != 1 {
		t.Fatalf("Once() = %+v, %v, want one review", st, err)
	}
	reviews, _ := e.gh.snapshot()
	if len(reviews) != 1 {
		t.Fatalf("posted %d reviews, want 1", len(reviews))
	}
	posted, _ := reviews[0]["body"].(string)
	// The echo engine reports every requirement it was given as missing.
	if !strings.Contains(posted, "core-proof: required proof is missing") {
		t.Errorf("the rule on core/** was shed by renaming out of it:\n%s", posted)
	}
}
