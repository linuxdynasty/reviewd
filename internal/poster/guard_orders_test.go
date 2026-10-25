package poster

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/findings"
)

const splitTok = "ghp_Zx81QmN4vT7bKd02LwRcYe5HsUa9FjXo3Pq6"

func TestLeaksTextsFindsASecretSplitAcrossAnyTwoOfTheTextsInEitherOrder(t *testing.T) {
	first, rest := splitTok[:20], splitTok[20:]
	for n := 2; n <= 6; n++ {
		for i := 0; i < n; i++ {
			for j := 0; j < n; j++ {
				if i == j {
					continue
				}
				texts := make([]string, n)
				for k := range texts {
					texts[k] = "junk" + strings.Repeat("z", k)
				}
				texts[i], texts[j] = "-/"+first, "-/"+rest
				if !LeaksTexts(texts, []string{splitTok}) {
					t.Errorf("n=%d: halves in slots %d and %d were not found", n, i, j)
				}
			}
		}
	}
}

func TestLeaksTextsChecksASingleTextAndIgnoresCleanOnes(t *testing.T) {
	if !LeaksTexts([]string{splitTok}, []string{splitTok}) {
		t.Error("a single text holding the token was not found")
	}
	if LeaksTexts([]string{"a", "b", "c"}, []string{splitTok}) || LeaksTexts([]string{splitTok}, nil) || LeaksTexts(nil, []string{splitTok}) {
		t.Error("clean texts, no secrets, or no texts reported a leak")
	}
}

func TestLeaksTextsFindsPiecesShorterThanAFragmentWhenTheySitTogetherInOrderOrReversed(t *testing.T) {
	first, rest := splitTok[:20], splitTok[20:]
	texts := []string{"a", "b", "c", "d", "e", "f", "g"}
	texts[2], texts[3] = "-/"+first, "-/"+rest
	if !LeaksTexts(texts, []string{splitTok}) {
		t.Error("halves next to each other, in order, were not found among 7 texts")
	}
	texts[2], texts[3] = "-/"+rest, "-/"+first
	if !LeaksTexts(texts, []string{splitTok}) {
		t.Error("halves next to each other, in reverse order, were not found among 7 texts")
	}
}

func TestAReviewWhoseFieldsReadAsTheTokenOnceRenderedIsRefused(t *testing.T) {
	// The guard joined Title, File, Quote, Contract, but the posted body puts
	// Title and Contract side by side.
	first, rest := splitTok[:20], splitTok[20:]
	for name, mutate := range map[string]func(*findings.Finding){
		"title then contract": func(f *findings.Finding) { f.Title, f.Contract = "Asserts nothing "+first, rest+" must assert" },
		"contract then quote": func(f *findings.Finding) { f.Contract, f.Quote = "must assert "+first, rest },
	} {
		for _, where := range []string{"inline", "body only"} {
			t.Run(name+"/"+where, func(t *testing.T) {
				f := finding("P1", "t")
				mutate(&f)
				chk := findings.Checked{}
				if where == "inline" {
					chk.Inline = []findings.Finding{f}
				} else {
					chk.BodyOnly = []findings.Finding{f}
				}
				c := &fakeClient{}
				_, err := PostGuarded(context.Background(), c, "o/r", pr, report(), chk, []string{splitTok})
				if !errors.Is(err, ErrSecretInOutput) {
					t.Fatalf("PostGuarded() error = %v, want ErrSecretInOutput", err)
				}
				if len(c.reviews) != 0 {
					t.Errorf("posted %d reviews although the rendered text reads as the token", len(c.reviews))
				}
			})
		}
	}
}

func TestACleanReviewIsStillPostedByTheRenderedTextGuard(t *testing.T) {
	c := &fakeClient{}
	chk := findings.Checked{Inline: []findings.Finding{finding("P1", "Asserts nothing")}}
	if _, err := PostGuarded(context.Background(), c, "o/r", pr, report(), chk, []string{splitTok}); err != nil {
		t.Fatalf("PostGuarded() error = %v", err)
	}
	if len(c.reviews) != 1 {
		t.Errorf("posted %d reviews, want 1", len(c.reviews))
	}
}

func TestLeaksTextsFindsASecretSplitThreeWaysAcrossTheTextsInAnyOrder(t *testing.T) {
	a, b, c := splitTok[:13], splitTok[13:27], splitTok[27:]
	parts := []string{a, b, c}
	orders := [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}
	for n := 3; n <= 6; n++ {
		for _, slots := range orders {
			for s0 := 0; s0 < n; s0++ {
				for s1 := 0; s1 < n; s1++ {
					for s2 := 0; s2 < n; s2++ {
						if s0 == s1 || s0 == s2 || s1 == s2 {
							continue
						}
						texts := make([]string, n)
						for k := range texts {
							texts[k] = "junk" + strings.Repeat("z", k)
						}
						texts[s0], texts[s1], texts[s2] = "-/"+parts[slots[0]], "-/"+parts[slots[1]], "-/"+parts[slots[2]]
						if !LeaksTexts(texts, []string{splitTok}) {
							t.Fatalf("n=%d: the three parts in slots %d,%d,%d (parts %v) were not found", n, s0, s1, s2, slots)
						}
					}
				}
			}
		}
	}
}

func TestLeaksTextsFindsPiecesShorterThanAFragmentSittingTogether(t *testing.T) {
	// Six pieces of six characters are each below fragmentLen, so only reading
	// them together finds them.
	var pieces []string
	for i := 0; i < len(splitTok); i += 6 {
		pieces = append(pieces, "-/"+splitTok[i:min(i+6, len(splitTok))])
	}
	if !LeaksTexts(pieces, []string{splitTok}) {
		t.Error("short pieces in order were not found")
	}
	reversed := make([]string, len(pieces))
	for i, p := range pieces {
		reversed[len(pieces)-1-i] = p
	}
	if !LeaksTexts(reversed, []string{splitTok}) {
		t.Error("short pieces in reverse order were not found")
	}
	if LeaksText(pieces[0], []string{splitTok}) {
		t.Error("a piece shorter than a fragment was flagged on its own")
	}
}
