package poster

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/findings"
)

// bigFinding is a body-only finding whose contract, verification, and fix are
// each 1500 characters, so a list of them overflows the review body.
func bigFinding(sev string, i int) findings.Finding {
	f := finding(sev, fmt.Sprintf("big finding %d", i))
	f.Contract = strings.Repeat("c", 1500)
	f.Verification = strings.Repeat("v", 1500)
	f.Fix = strings.Repeat("x", 1500)
	return f
}

var omittedRE = regexp.MustCompile(`(\d+) findings? (?:was|were) left out`)

func TestAnOversizedFindingsListCannotTruncateAwayTheCouldNotDoListOrTheDropWarning(t *testing.T) {
	rep := report()
	rep.NotChecked = []string{"migration safety: needs a populated table", "load test: no cluster available"}
	chk := findings.Checked{
		Rejected: []findings.Rejection{{Finding: finding("P1", "bad quote"), Reason: "quote not found"}},
	}
	for i := 0; i < 40; i++ {
		chk.BodyOnly = append(chk.BodyOnly, bigFinding("P2", i))
	}
	c := &fakeClient{}
	post(t, c, rep, chk)
	body := c.reviews[0].Body

	if len(body) > MaxBodyChars {
		t.Errorf("body = %d chars, want at most %d", len(body), MaxBodyChars)
	}
	for _, want := range []string{
		"**P0** 0 · **P1** 0 · **P2** 40 · **P3** 0",
		"NOT_CHECKED (could not do)",
		"migration safety: needs a populated table",
		"load test: no cluster available",
		"not an all-clear",
		"1 finding was dropped",
		Marker("headsha"),
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body lost %q to truncation", want)
		}
	}
	if strings.Contains(body, "_(truncated)_") {
		t.Error("the blunt tail cut fired: the findings list should have been trimmed whole findings at a time")
	}

	m := omittedRE.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("body does not say how many findings were left out:\n%s", body[len(body)-1500:])
	}
	omitted, _ := strconv.Atoi(m[1])
	shown := strings.Count(body, "**P2** · ")
	if shown == 0 || omitted == 0 || shown+omitted != 40 {
		t.Errorf("shown = %d, omitted = %d, want them to add up to the 40 findings and both be non-zero", shown, omitted)
	}
	// Whole findings only: every shown finding keeps its last field.
	if got := strings.Count(body, strings.Repeat("x", 1500)); got != shown {
		t.Errorf("%d findings start in the body but %d end there: one was cut mid-finding", shown, got)
	}
}

func TestWhenFindingsAreTrimmedTheMostSevereStayAndTheirOrderHolds(t *testing.T) {
	var loose []findings.Finding
	for i := 0; i < 40; i++ {
		loose = append(loose, bigFinding("P2", i))
	}
	loose = append(loose, bigFinding("P0", 99), bigFinding("P3", 98))
	c := &fakeClient{}
	post(t, c, report(), findings.Checked{BodyOnly: loose})
	body := c.reviews[0].Body
	if !strings.Contains(body, "big finding 99") {
		t.Error("the P0 was trimmed while P2 findings stayed")
	}
	if strings.Contains(body, "big finding 98") {
		t.Error("the P3 stayed although the body had no room for every P2")
	}
}

func TestTheCouldNotDoListIsBoundedAndSaysWhatItLeftOut(t *testing.T) {
	rep := report()
	for i := 0; i < 45; i++ {
		rep.NotChecked = append(rep.NotChecked, fmt.Sprintf("item-%02d %s", i, strings.Repeat("é", 900)))
	}
	c := &fakeClient{}
	post(t, c, rep, findings.Checked{})
	body := c.reviews[0].Body

	if got := strings.Count(body, "- item-"); got != 30 {
		t.Errorf("listed %d could-not-do entries, want 30", got)
	}
	if strings.Contains(body, "item-30") {
		t.Error("entry 31 is listed")
	}
	if !strings.Contains(body, "15 more") {
		t.Errorf("the 15 omitted entries are not counted:\n%s", body)
	}
	if strings.Contains(body, strings.Repeat("é", 400)) {
		t.Error("an entry kept more than about 600 bytes")
	}
	if len(body) > MaxBodyChars {
		t.Errorf("body = %d chars, want at most %d", len(body), MaxBodyChars)
	}
}

func TestASmallReviewRendersHumanizedCollapsibleLayout(t *testing.T) {
	rep := report()
	rep.NotChecked = []string{"migration safety: needs a run"}
	chk := findings.Checked{
		BodyOnly: []findings.Finding{finding("P1", "caller breaks"), finding("P3", "typo")},
		Rejected: []findings.Rejection{{Finding: finding("P0", "x"), Reason: "quote not found"}},
	}
	got := renderBody(rep, chk.BodyOnly, chk)
	want := "**Two risks found.**\n\n**P0** 0 · **P1** 1 · **P2** 0 · **P3** 1\n\n- scope is clean\n" +
		"\n### Findings without an inline comment\n\n" + renderFinding(chk.BodyOnly[0], true) + "\n" +
		"\n<details>\n<summary>P3 (does not block) — 1 item</summary>\n\n" + renderFinding(chk.BodyOnly[1], true) + "\n\n</details>\n" +
		"\n<details>\n<summary>Proof tier</summary>\n\nunit\n\n</details>\n" +
		"\n<details>\n<summary>NOT_CHECKED (could not do) — 1 item</summary>\n\n- migration safety: needs a run\n\n</details>\n" +
		"\n_1 finding was dropped because its evidence did not check out._ _One or more claimed P0 or P1, so treat this review as not an all-clear._\n"
	if got != want {
		t.Errorf("renderBody mismatch:\n got: %q\nwant: %q", got, want)
	}
	if !strings.Contains(renderFinding(chk.BodyOnly[0], true), "**Suggested fix:** assert the value\n\n_Verified: read a_test.go_") {
		t.Errorf("renderFinding did not place Suggested fix before Verified footer:\n%s", renderFinding(chk.BodyOnly[0], true))
	}
}

func TestOverflowingP3FindingsAlwaysCloseDetailsTag(t *testing.T) {
	// Place a few P2s plus enough P3s to overflow mid-way through the P3 section.
	var loose []findings.Finding
	for i := 0; i < 4; i++ {
		loose = append(loose, bigFinding("P2", i))
	}
	for i := 0; i < 20; i++ {
		loose = append(loose, bigFinding("P3", i))
	}
	rep := report()
	rep.NotChecked = []string{"live cluster: unavailable"}
	c := &fakeClient{}
	post(t, c, rep, findings.Checked{BodyOnly: loose})
	body := c.reviews[0].Body

	if len(body) > MaxBodyChars {
		t.Errorf("body = %d chars, want at most %d", len(body), MaxBodyChars)
	}
	opens := strings.Count(body, "<details>")
	closes := strings.Count(body, "</details>")
	if opens == 0 || opens != closes {
		t.Errorf("unbalanced <details> tags: opens=%d closes=%d", opens, closes)
	}
	if !strings.Contains(body, "left out") {
		t.Error("expected overflow note when P3 findings were trimmed")
	}
}

func TestMissingProofStaysOutsideDetails(t *testing.T) {
	rep := report()
	rep.NotChecked = []string{"live cluster: unavailable"}
	chk := findings.Checked{MissingProof: []string{"live-postgres: not run"}}
	body := renderBody(rep, nil, chk)

	missIdx := strings.Index(body, "Required proof not shown")
	detIdx := strings.Index(body, "<details>")
	if missIdx == -1 || detIdx == -1 || missIdx > detIdx {
		t.Errorf("missing proof must render open before <details> blocks:\n%s", body)
	}
}

func TestFitReservesRoomForSectionFooter(t *testing.T) {
	blk := findingBlock{heading: "<details>\n", footer: "</details>\n", text: "body\n"}
	exact := len(blk.heading) + len(blk.text) + len(blk.footer)
	if got := fit([]findingBlock{blk}, exact-1); got != 0 {
		t.Errorf("fit(budget=%d) = %d, want 0 (no room for closing footer)", exact-1, got)
	}
	if got := fit([]findingBlock{blk}, exact); got != 1 {
		t.Errorf("fit(budget=%d) = %d, want 1", exact, got)
	}

	next := findingBlock{heading: "### Next\n", text: "item\n"}
	two := []findingBlock{blk, next}
	wantJoined := blk.heading + blk.text + blk.footer + next.heading + next.text
	if got := join(two); got != wantJoined {
		t.Errorf("join(two sections) = %q, want %q", got, wantJoined)
	}
	twoExact := len(wantJoined)
	if got := fit(two, twoExact-1); got != 1 {
		t.Errorf("fit(two sections, budget=%d) = %d, want 1 (no room for outgoing footer + next heading)", twoExact-1, got)
	}
	if got := fit(two, twoExact); got != 2 {
		t.Errorf("fit(two sections, budget=%d) = %d, want 2", twoExact, got)
	}
}

func TestAHugeVerdictSummaryAndFullCouldNotDoListStillLeaveRoomForEverything(t *testing.T) {
	rep := report()
	rep.Verdict = strings.Repeat("verdict ", 9000)
	rep.ProofTier = strings.Repeat("tier ", 2000)
	for i := 0; i < 200; i++ {
		rep.Summary = append(rep.Summary, strings.Repeat("long line ", 100))
	}
	for i := 0; i < 30; i++ {
		rep.NotChecked = append(rep.NotChecked, fmt.Sprintf("entry-%02d %s", i, strings.Repeat("n", 2000)))
	}
	var loose []findings.Finding
	for i := 0; i < 40; i++ {
		loose = append(loose, bigFinding("P2", i))
	}
	chk := findings.Checked{
		BodyOnly: loose,
		Rejected: []findings.Rejection{{Finding: finding("P0", "x"), Reason: "quote not found"}},
	}
	c := &fakeClient{}
	post(t, c, rep, chk)
	body := c.reviews[0].Body

	if len(body) > MaxBodyChars {
		t.Errorf("body = %d chars, want at most %d", len(body), MaxBodyChars)
	}
	if strings.Contains(body, "_(truncated)_") {
		t.Error("the blunt tail cut fired although every part is bounded")
	}
	for _, want := range []string{"**P0** 0 · **P1** 0 · **P2** 40 · **P3** 0", "entry-00", "entry-29", "not an all-clear", "more summary lines not shown", "left out"} {
		if !strings.Contains(body, want) {
			t.Errorf("body lost %q:\n%.600s", want, body)
		}
	}
	if strings.Contains(body, strings.Repeat("verdict ", 400)) {
		t.Error("the verdict was not capped")
	}
	if strings.Contains(body, strings.Repeat("tier ", 150)) {
		t.Error("the proof tier was not capped")
	}
}
