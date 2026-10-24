package mdfloor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const doc = "intro words here\n\n# Title\n\nsome body text\n\n## Rules\n\none two three four five six seven eight nine ten\n\n```\ncode words inside\n```\n\n## Other\n\nshort\n"

func TestSectionsSplitOnHeadingsAndCountEveryWordIncludingCode(t *testing.T) {
	got := map[string]int{}
	for _, s := range Sections("m.md", doc) {
		got[s.Key] = s.Words
	}
	want := map[string]int{
		"m.md#(preamble)": 3,
		"m.md#Title":      3,
		"m.md#Rules":      15, // ten words plus the fence markers and three code words
		"m.md#Other":      1,
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("section %q = %d words, want %d (all: %v)", k, got[k], w, got)
		}
	}
}

func TestDuplicateHeadingsGetDistinctKeys(t *testing.T) {
	secs := Sections("m.md", "# A\n\none\n\n# A\n\ntwo\n")
	if len(secs) != 2 || secs[0].Key == secs[1].Key {
		t.Errorf("sections = %+v, want two with different keys", secs)
	}
}

func floorFile(t *testing.T, secs []Section) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "floor.json")
	if err := Write(path, secs); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestWriteSetsTheFloorBelowTheCurrentSizeSoSmallEditsAreFree(t *testing.T) {
	secs := Sections("m.md", doc)
	path := floorFile(t, secs)
	if problems := Verify(path, secs); len(problems) != 0 {
		t.Errorf("the document it was written from fails its own floor: %v", problems)
	}
	// An edit that trims a few words from a long section is allowed.
	long := strings.Repeat("word ", 100)
	a := Sections("m.md", "# L\n\n"+long+"\n")
	p := floorFile(t, a)
	if problems := Verify(p, Sections("m.md", "# L\n\n"+strings.Repeat("word ", 95)+"\n")); len(problems) != 0 {
		t.Errorf("a 5%% trim was rejected: %v", problems)
	}
}

func TestVerifyCatchesEveryWayAMethodGetsWeaker(t *testing.T) {
	base := "# Method\n\n## Mutation challenge\n\n" + strings.Repeat("check each test by breaking the code and see it fail ", 8) + "\n\n## Other\n\n" + strings.Repeat("other rule text goes here ", 8) + "\n"
	path := floorFile(t, Sections("m.md", base))

	for name, tc := range map[string]struct {
		doc  string
		want string
	}{
		"body deleted, heading kept": {"# Method\n\n## Mutation challenge\n\n## Other\n\n" + strings.Repeat("other rule text goes here ", 8) + "\n", "Mutation challenge"},
		"section deleted":            {"# Method\n\n## Other\n\n" + strings.Repeat("other rule text goes here ", 8) + "\n", "Mutation challenge"},
		"body gutted to a sentence":  {"# Method\n\n## Mutation challenge\n\nCheck tests.\n\n## Other\n\n" + strings.Repeat("other rule text goes here ", 8) + "\n", "Mutation challenge"},
		"unrecorded new section":     {base + "\n## Brand new\n\nwords\n", "Brand new"},
	} {
		problems := Verify(path, Sections("m.md", tc.doc))
		if len(problems) == 0 || !strings.Contains(strings.Join(problems, "\n"), tc.want) {
			t.Errorf("%s: problems = %v, want one naming %q", name, problems, tc.want)
		}
	}
}

func TestVerifyReportsAMissingFloorFileAsAProblem(t *testing.T) {
	problems := Verify(filepath.Join(t.TempDir(), "absent.json"), Sections("m.md", doc))
	if len(problems) == 0 || !strings.Contains(strings.Join(problems, " "), "update") {
		t.Errorf("problems = %v, want it to say how to create the floor", problems)
	}
}

func TestWriteIsStableAndSorted(t *testing.T) {
	secs := Sections("m.md", doc)
	a, b := floorFile(t, secs), floorFile(t, secs)
	x, _ := os.ReadFile(a)
	y, _ := os.ReadFile(b)
	if string(x) != string(y) {
		t.Error("two writes of the same sections differ, so the floor file would churn in diffs")
	}
}

func TestNormalizeIgnoresWrapEmphasisAndCase(t *testing.T) {
	if got := Normalize("The **P3 never\n  blocks**, and `X`."); got != "the p3 never blocks, and x." {
		t.Errorf("Normalize() = %q", got)
	}
}

func TestCheckPinsFindsAnInvertedOrDeletedRule(t *testing.T) {
	text := map[string]string{"a.md": "P3 never\nblocks. Ready means P0=0.", "b.md": "other"}
	read := func(m string) (string, error) {
		v, ok := text[m]
		if !ok {
			return "", os.ErrNotExist
		}
		return v, nil
	}
	if p := CheckPins(read, map[string][]string{"a.md": {"p3 never blocks", "ready means p0=0"}}); len(p) != 0 {
		t.Errorf("true pins reported as problems: %v", p)
	}
	text["a.md"] = "P3 blocks. Ready means P0<=1."
	p := CheckPins(read, map[string][]string{"a.md": {"p3 never blocks", "ready means p0=0"}, "gone.md": {"x"}})
	if len(p) != 3 {
		t.Errorf("problems = %v, want two inverted rules and one unreadable module", p)
	}
	if p := CheckPins(read, map[string][]string{"b.md": {"p3 never blocks"}}); len(p) != 1 {
		t.Errorf("a pin must hold in its own module, not anywhere: %v", p)
	}
}

func TestTokenCountsNoticeASeverityFlipThatKeepsTheWordCount(t *testing.T) {
	before := "A wrong tier is P1. P3 never blocks. You must run it."
	path := filepath.Join(t.TempDir(), "tokens.json")
	if err := WriteTokens(path, TokenCounts("m.md", before)); err != nil {
		t.Fatal(err)
	}
	if p := VerifyTokens(path, TokenCounts("m.md", before)); len(p) != 0 {
		t.Errorf("unchanged text reported: %v", p)
	}
	for name, after := range map[string]string{
		"P1 flipped to P3":      "A wrong tier is P3. P3 never blocks. You must run it.",
		"never removed":         "A wrong tier is P1. P3 blocks. You must run it.",
		"must softened":         "A wrong tier is P1. P3 never blocks. You should run it.",
		"a blocking word added": "A wrong tier is P1. P3 never blocks blocks. You must run it.",
	} {
		if p := VerifyTokens(path, TokenCounts("m.md", after)); len(p) == 0 {
			t.Errorf("%s: no problem reported although the rule changed", name)
		}
	}
}

func TestTokenCountsIgnoreProseThatDoesNotCarryARule(t *testing.T) {
	a := TokenCounts("m.md", "Read the file carefully and note what it does.")
	b := TokenCounts("m.md", "Read the file with care and write down what it does.")
	if len(a) != len(b) {
		t.Errorf("ordinary rewording changed the fingerprint: %v vs %v", a, b)
	}
}

func TestFloorAllowsTrimmingAFifteenthButNotAFifth(t *testing.T) {
	// Pins keepPercent: a boundary change would let a fifth of every rule go.
	path := floorFile(t, Sections("m.md", "# L\n\n"+strings.Repeat("word ", 100)+"\n"))
	if p := Verify(path, Sections("m.md", "# L\n\n"+strings.Repeat("word ", 85)+"\n")); len(p) != 0 {
		t.Errorf("trimming 15%% was rejected: %v", p)
	}
	if p := Verify(path, Sections("m.md", "# L\n\n"+strings.Repeat("word ", 84)+"\n")); len(p) == 0 {
		t.Error("trimming 16% was accepted")
	}
}

func TestSubheadingsAreSectionsOfTheirOwn(t *testing.T) {
	secs := Sections("m.md", "# A\n\none\n\n### Deep\n\ntwo three\n\n###### Deepest\n\nfour\n")
	got := map[string]int{}
	for _, s := range secs {
		got[s.Key] = s.Words
	}
	if got["m.md#Deep"] != 2 || got["m.md#Deepest"] != 1 || got["m.md#A"] != 1 {
		t.Errorf("sections = %v, want ### and ###### headings to split sections", got)
	}
	if _, ok := heading("####### seven"); ok {
		t.Error("seven hashes is not a heading")
	}
	if _, ok := heading("#nospace"); ok {
		t.Error("a hash with no space is not a heading")
	}
}

func TestHashesCatchAnyWordChangeButNotRewrapping(t *testing.T) {
	before := "Never ship a P3 as a blocker.\n\nRun the **tests**.\n"
	path := filepath.Join(t.TempDir(), "hashes.json")
	if err := WriteHashes(path, Hashes("m.md", before)); err != nil {
		t.Fatal(err)
	}
	rewrapped := "never ship a P3\nas a blocker.\n\n\nRun the tests.\n"
	if p := VerifyHashes(path, Hashes("m.md", rewrapped)); len(p) != 0 {
		t.Errorf("rewrapping and emphasis changed the hash: %v", p)
	}
	for name, after := range map[string]string{
		"a word swapped":   "Never ship a P3 as a blocked.\n\nRun the tests.\n",
		"a word appended":  before + "Except on Fridays.\n",
		"a negation added": "Never ship a P3 as a blocker.\n\nDo not run the tests.\n",
	} {
		p := VerifyHashes(path, Hashes("m.md", after))
		if len(p) == 0 || !strings.Contains(p[0], "m.md") || !strings.Contains(strings.Join(p, " "), "update") {
			t.Errorf("%s: problems = %v, want one naming the module and the update flag", name, p)
		}
	}
	if p := VerifyHashes(path, nil); len(p) == 0 {
		t.Error("a module that vanished was not reported")
	}
	if p := VerifyHashes(path, Hashes("other.md", before)); len(p) == 0 {
		t.Error("an unrecorded module was not reported")
	}
}

func TestVerifyHashesReportsAMissingOrBrokenFile(t *testing.T) {
	dir := t.TempDir()
	if p := VerifyHashes(filepath.Join(dir, "absent.json"), Hashes("m.md", doc)); len(p) == 0 {
		t.Error("a missing hash file was not reported")
	}
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if p := VerifyHashes(bad, Hashes("m.md", doc)); len(p) == 0 {
		t.Error("an invalid hash file was not reported")
	}
}
