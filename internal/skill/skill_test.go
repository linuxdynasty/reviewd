package skill

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/prompt"
)

var linkRE = regexp.MustCompile(`\]\((references/[a-z0-9-]+\.md)\)`)

func TestSkillHasFrontmatterAndAMarker(t *testing.T) {
	f := Files()["SKILL.md"]
	if !strings.HasPrefix(f, "---\nname: hostile-review\ndescription: ") {
		t.Fatalf("SKILL.md does not start with the frontmatter a skill loader needs:\n%.200s", f)
	}
	end := strings.Index(f[4:], "\n---\n")
	if end < 0 {
		t.Fatal("frontmatter is not closed")
	}
	fm := f[:4+end]
	if strings.Contains(fm, "\n\n") {
		t.Error("frontmatter has a blank line, which some loaders reject")
	}
	if !strings.Contains(f, Marker) {
		t.Error("SKILL.md lacks the generated-file marker, so install could not tell it is safe to overwrite")
	}
	for _, want := range []string{"review code", "pull request", "project"} {
		if !strings.Contains(strings.ToLower(fm), want) {
			t.Errorf("description does not mention %q, so the skill may not trigger when it should", want)
		}
	}
}

func TestEveryReferenceIsLinkedAndEveryLinkResolves(t *testing.T) {
	files := Files()
	linked := map[string]bool{}
	for _, m := range linkRE.FindAllStringSubmatch(files["SKILL.md"], -1) {
		linked[m[1]] = true
		if _, ok := files[m[1]]; !ok {
			t.Errorf("SKILL.md links %s, which does not exist", m[1])
		}
	}
	for name := range files {
		if strings.HasPrefix(name, "references/") && !linked[name] {
			t.Errorf("%s is never linked from SKILL.md, so a reader would not know to open it", name)
		}
	}
}

func TestReferenceLinksInsideReferencesResolve(t *testing.T) {
	files := Files()
	rel := regexp.MustCompile(`\]\(references/([a-z0-9-]+\.md)\)`)
	for name, body := range files {
		if !strings.HasPrefix(name, "references/") {
			continue
		}
		for _, m := range rel.FindAllStringSubmatch(body, -1) {
			if _, ok := files["references/"+m[1]]; !ok {
				t.Errorf("%s links references/%s, which does not exist", name, m[1])
			}
		}
	}
}

func TestSkillEntryStaysShortSoItLoadsCheaply(t *testing.T) {
	if n := strings.Count(Files()["SKILL.md"], "\n"); n > 140 {
		t.Errorf("SKILL.md is %d lines; keep detail in references so every invocation is cheap", n)
	}
	for name, body := range Files() {
		if n := strings.Count(body, "\n"); n > 400 {
			t.Errorf("%s is %d lines, over the 400 line limit", name, n)
		}
	}
}

func TestSkillCarriesEveryCoreModuleVerbatim(t *testing.T) {
	// The daemon prompt and the skill must teach the same method.
	all := ""
	for name, body := range Files() {
		if strings.HasPrefix(name, "references/") {
			all += body + "\n"
		}
	}
	for _, m := range prompt.Core() {
		if !strings.Contains(all, strings.TrimSpace(m.Body)) {
			t.Errorf("core module %s is missing from the skill, so the two modes have diverged", m.Name)
		}
	}
}

func TestSkillHasNothingAboutTheDaemonsLayout(t *testing.T) {
	for name, body := range Files() {
		b := strings.ReplaceAll(body, Marker, "")
		for _, bad := range []string{"packet/", "pr.md", "prior-reviews.md", "diff.patch", "one JSON object", "`repo/`", "{{"} {
			if strings.Contains(b, bad) {
				t.Errorf("%s mentions %q, which exists only in the daemon", name, bad)
			}
		}
	}
}

// TestSkillCoversEveryInteractiveConceptTheReferenceReviewHas guards the parts of
// the method that only apply when reviewing locally or a live pull request.
func TestSkillCoversEveryInteractiveConceptTheReferenceReviewHas(t *testing.T) {
	var all strings.Builder
	for _, body := range Files() {
		all.WriteString(body + "\n")
	}
	text := strings.Join(strings.Fields(strings.ToLower(all.String())), " ")
	for concept, phrase := range map[string]string{
		"project rules override the method":     "the project's rules and conventions",
		"project review skill is followed":      "the project's own review skill",
		"method stays as a floor":               "as a floor",
		"rules from the default branch":         "default branch",
		"review packet":                         "the review packet",
		"re-measure figures":                    "re-measure",
		"live pr state":                         "live pr state",
		"threads classified by cited code":      "never by who wrote it",
		"pending is not failure":                "pending",
		"red check needs the job log":           "fetch the job log",
		"checks register in waves":              "waves",
		"blocking status confirmed in the host": "blocking status",
		"no pr exists yet":                      "no pr exists yet",
		"read-only contract":                    "read-only",
		"delegation instruction":                "do not approve from intent",
		"finding record fields":                 "closing verification",
		"hard blocks":                           "hard blocks",
		"report template":                       "this verdict becomes stale if",
		"mutation challenge reported":           "mutation challenge",
		"not checked is explicit":               "not checked",
		"disposition counts":                    "p2-deferred",
		"fix-induced counted separately":        "introduced by review fixes",
		"rebase decision table":                 "range-diff",
		"patch id":                              "patch-id",
		"reversion scan":                        "reversion scan",
		"scoped review claims only its scope":   "never claims the old commits",
		"gate can be red on the new base":       "red on the new base",
		"edit after review voids it":            "voids it",
		"ci is the blocking authority":          "blocking authority",
		"independent review":                    "independence",
		"untrusted text":                        "untrusted",
		"run things, do not infer":              "prefer running to inferring",
		"evidence or nothing":                   "evidence or nothing",
		"do not hide p3":                        "do not hide p3",
		"nested rules override root":            "nested rules file",
		"project skill that is not applied":     "does not apply it is a finding",
	} {
		if !strings.Contains(text, phrase) {
			t.Errorf("the skill no longer covers %q (looked for %q)", concept, phrase)
		}
	}
}

func TestAgentIsReadOnlyAndNamesTheSkill(t *testing.T) {
	a := Agent()
	if !strings.HasPrefix(a, "---\nname: hostile-reviewer\ndescription: ") {
		t.Fatalf("agent frontmatter:\n%.200s", a)
	}
	var tools string
	for _, l := range strings.Split(a, "\n") {
		if strings.HasPrefix(l, "tools:") {
			tools = l
		}
	}
	if tools == "" {
		t.Fatal("agent declares no tools line, so it would inherit write tools")
	}
	for _, w := range []string{"Edit", "Write", "MultiEdit", "NotebookEdit"} {
		if strings.Contains(tools, w) {
			t.Errorf("the reviewer agent is granted %s, but it must be read-only", w)
		}
	}
	if !strings.Contains(a, "hostile-review") || !strings.Contains(a, Marker) {
		t.Error("agent does not name the skill or carry the marker")
	}
}

func TestFilesAreDeterministic(t *testing.T) {
	a, b := Files(), Files()
	var names []string
	for n := range a {
		names = append(names, n)
		if a[n] != b[n] {
			t.Errorf("%s differs between two calls", n)
		}
	}
	sort.Strings(names)
	want := "SKILL.md references/bind-the-change.md references/failure-classes.md references/full-picture.md references/hostile.md references/passes.md references/probes.md references/project-rules.md references/proof.md references/rebase-and-staleness.md references/security.md references/severity.md references/surfaces.md references/verdict.md"
	if strings.Join(names, " ") != want {
		t.Errorf("files =\n%s\nwant\n%s", strings.Join(names, " "), want)
	}
}

func TestRepositoryCopyMatchesTheGeneratedSkill(t *testing.T) {
	// The repository dogfoods its own skill. If the sources change and the copy
	// does not, this fails: run `reviewd install-skill --skills-dir .agents/skills`.
	root := filepath.Join("..", "..", ".agents", "skills", Name)
	for name, want := range Files() {
		got, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatalf("repository copy is missing %s: %v (run reviewd install-skill --skills-dir .agents/skills)", name, err)
		}
		if string(got) != want {
			t.Errorf("%s in the repository is out of date; run reviewd install-skill --skills-dir .agents/skills", name)
		}
	}
	agent, err := os.ReadFile(filepath.Join("..", "..", ".agents", "agents", AgentName+".md"))
	if err != nil || string(agent) != Agent() {
		t.Errorf("the repository's agent definition is missing or out of date (%v)", err)
	}
}
