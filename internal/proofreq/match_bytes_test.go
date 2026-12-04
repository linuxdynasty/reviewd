package proofreq

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// starRule has the most globs a rule can, each of which reads a whole segment.
func starRule(t *testing.T) []Custom {
	t.Helper()
	r := uiRule()
	r.Paths = nil
	for i := range MaxPathsPerRule {
		r.Paths = append(r.Paths, fmt.Sprintf("*zz%d", i))
	}
	custom, err := Compile([]Rule{r}, SourceRepository)
	if err != nil {
		t.Fatal(err)
	}
	return custom
}

// Each glob reads the segments again, so each must pay for them: otherwise
// many globs over long segments cost far more than the budget counts.
func TestEveryGlobPaysForTheSegmentBytesItReads(t *testing.T) {
	name := strings.Repeat("n", 10_000)
	full, err := ForChange(context.Background(), []string{name}, nil, starRule(t))
	if err != nil {
		t.Fatal(err)
	}
	// The path is split once; each glob takes one step and reads it once.
	if want := len(name) + MaxPathsPerRule*(1+len(name)); full.Work != want || len(full.Requirements) != 0 {
		t.Errorf("work = %d, requirements %v, want %d and none", full.Work, IDs(full.Requirements), want)
	}
	const limit = 100_000
	got, err := forChange(context.Background(), []string{name}, nil, starRule(t), limit)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(assumed(got.Requirements), []string{"console-e2e"}) || got.Work > limit {
		t.Errorf("assumed %v, work %d, want console-e2e assumed within %d", assumed(got.Requirements), got.Work, limit)
	}
}

// A walk whose bytes do not fit is not started, not merely charged afterwards.
func TestAWalkWhoseBytesDoNotFitIsNotStarted(t *testing.T) {
	name := strings.Repeat("n", 10_000)
	limit := len(name) + 500
	got, err := forChange(context.Background(), []string{name}, nil, starRule(t), limit)
	if err != nil {
		t.Fatal(err)
	}
	if got.Work != len(name) || assumed(got.Requirements) == nil {
		t.Errorf("work = %d, assumed %v, want only the split (%d) charged and the rule assumed", got.Work, assumed(got.Requirements), len(name))
	}
}

// A long run after a "*" is compared again at every position of a segment, so
// each byte of the segment costs more the longer that run may be. Short ones,
// like a file extension, cost one unit a byte.
func TestALongWildcardSegmentCostsMorePerByte(t *testing.T) {
	name := strings.Repeat("n", 1000)
	for pattern, weight := range map[string]int{
		"*.go":                                1,
		"*" + strings.Repeat("n", 30) + "z":   4,
		"*" + strings.Repeat("n", 200) + "z":  25,
		"n" + strings.Repeat("n", 200) + "zz": 1, // no "*": compared once
	} {
		r := uiRule()
		r.Paths = []string{pattern}
		custom, err := Compile([]Rule{r}, SourceRepository)
		if err != nil {
			t.Fatal(err)
		}
		got, err := ForChange(context.Background(), []string{name}, nil, custom)
		if err != nil {
			t.Fatal(err)
		}
		// Any pattern segment also costs a unit per 16 bytes a comparison.
		if want := len(name) + 1 + weight*len(name) + len(pattern)/chunkRun; got.Work != want {
			t.Errorf("%d-byte pattern %.8s: work = %d, want %d", len(pattern), pattern, got.Work, want)
		}
		// The worst case is checked with the same weight before walking.
		short, err := forChange(context.Background(), []string{name}, nil, custom, len(name)+weight*len(name))
		if err != nil {
			t.Fatal(err)
		}
		if short.Work != len(name) {
			t.Errorf("%.8s: work = %d with too small a budget, want no walk", pattern, short.Work)
		}
	}
}

// A long pattern segment is walked to its end on every comparison, even after
// it has failed and however short the path segment is.
func TestALongPatternSegmentCostsOnEveryComparison(t *testing.T) {
	r := uiRule()
	r.Paths = []string{strings.Repeat("a", 200)}
	custom, err := Compile([]Rule{r}, SourceRepository)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ForChange(t.Context(), []string{"b"}, nil, custom)
	if err != nil {
		t.Fatal(err)
	}
	// One byte split, one step, one byte read, and 200/16 for the pattern.
	if want := 1 + 1 + 1 + 12; got.Work != want {
		t.Errorf("work = %d, want %d", got.Work, want)
	}
	// Its worst case counts the same before walking: 2*2*2+1 steps, one byte
	// and 12 for the pattern, after the byte split.
	short, err := forChange(t.Context(), []string{"b"}, nil, custom, 1+9+1+12-1)
	if err != nil {
		t.Fatal(err)
	}
	if short.Work != 1 || assumed(short.Requirements) == nil {
		t.Errorf("work = %d, assumed %v, want no walk", short.Work, assumed(short.Requirements))
	}
}
