package ledger

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func open(t *testing.T) (*Ledger, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ledger.db")
	l, err := Open(path)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l, path
}

func entry(repo string, pr int, sha string) Entry {
	return Entry{Repo: repo, PR: pr, HeadSHA: sha, ReviewID: "9001", Engine: "muse", P0: 0, P1: 1, P2: 2}
}

func TestReviewedIsKeyedByRepoPRAndSHA(t *testing.T) {
	ctx := context.Background()
	l, _ := open(t)

	got, err := l.Reviewed(ctx, "o/r", 7, "aaa")
	if err != nil || got {
		t.Fatalf("Reviewed() before record = %v, %v; want false, nil", got, err)
	}
	if err := l.Record(ctx, entry("o/r", 7, "aaa")); err != nil {
		t.Fatalf("Record() error = %v", err)
	}
	cases := []struct {
		repo string
		pr   int
		sha  string
		want bool
	}{
		{"o/r", 7, "aaa", true},
		{"o/r", 7, "bbb", false},     // new head commit is a new review
		{"o/r", 8, "aaa", false},     // other PR
		{"o/other", 7, "aaa", false}, // same number in another repo
		{"O/R", 7, "aaa", true},      // repo names are case-insensitive on GitHub
	}
	for _, c := range cases {
		got, err := l.Reviewed(ctx, c.repo, c.pr, c.sha)
		if err != nil {
			t.Fatalf("Reviewed(%v) error = %v", c, err)
		}
		if got != c.want {
			t.Errorf("Reviewed(%s,%d,%s) = %v, want %v", c.repo, c.pr, c.sha, got, c.want)
		}
	}
}

func TestHasPriorReviewDetectsRepush(t *testing.T) {
	ctx := context.Background()
	l, _ := open(t)
	if err := l.Record(ctx, entry("o/r", 7, "aaa")); err != nil {
		t.Fatal(err)
	}
	if got, _ := l.HasPriorReview(ctx, "o/r", 7); !got {
		t.Error("HasPriorReview(o/r,7) = false, want true")
	}
	if got, _ := l.HasPriorReview(ctx, "o/r", 8); got {
		t.Error("HasPriorReview(o/r,8) = true, want false")
	}
}

func TestRecordIsIdempotentAndKeepsFirstRow(t *testing.T) {
	ctx := context.Background()
	l, _ := open(t)
	first := entry("o/r", 7, "aaa")
	first.ReviewID = "first"
	second := entry("o/r", 7, "aaa")
	second.ReviewID = "second"
	if err := l.Record(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := l.Record(ctx, second); err != nil {
		t.Fatalf("second Record() error = %v, want nil (idempotent)", err)
	}
	got, err := l.Get(ctx, "o/r", 7, "aaa")
	if err != nil {
		t.Fatal(err)
	}
	if got.ReviewID != "first" {
		t.Errorf("ReviewID = %q, want first (the original review stays on record)", got.ReviewID)
	}
}

func TestRecordPersistsAcrossReopen(t *testing.T) {
	ctx := context.Background()
	l, path := open(t)
	e := entry("o/r", 7, "aaa")
	e.ReviewedAt = time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)
	if err := l.Record(ctx, e); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := Open(path)
	if err != nil {
		t.Fatalf("reopen error = %v", err)
	}
	defer again.Close()
	got, err := again.Get(ctx, "o/r", 7, "aaa")
	if err != nil {
		t.Fatalf("Get() after reopen error = %v", err)
	}
	if !got.ReviewedAt.Equal(e.ReviewedAt) || got.P1 != 1 || got.P2 != 2 || got.Engine != "muse" {
		t.Errorf("round trip = %+v, want fields preserved", got)
	}
}

func TestRecordFromManyGoroutinesDoesNotError(t *testing.T) {
	ctx := context.Background()
	l, _ := open(t)
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- l.Record(ctx, entry("o/r", 7, "aaa"))
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("concurrent Record() error = %v", err)
		}
	}
}

func TestImportTSVMigratesOldLedger(t *testing.T) {
	ctx := context.Background()
	l, _ := open(t)
	tsv := strings.Join([]string{
		"4979\t7d17e6e8a90726710bab5147da291f8a43e3f9d1\t4663092295\t2026-07-09T12:50:39Z",
		"4977\t79952b866a02385da0f2bafc76dde35d34a7bc43\tunknown\t2026-07-09T12:50:39Z",
		"4979\t7d17e6e8a90726710bab5147da291f8a43e3f9d1\t4663092295\t2026-07-09T12:50:39Z", // duplicate
		"",
		"not-a-number\tabc\t1\t2026-07-09T12:50:39Z", // malformed
		"4982\tonlythreefields\t5",                   // malformed
	}, "\n")

	res, err := l.ImportTSV(ctx, strings.NewReader(tsv), "eshu-hq/eshu")
	if err != nil {
		t.Fatalf("ImportTSV() error = %v", err)
	}
	if res.Imported != 2 || res.Duplicate != 1 || res.Skipped != 2 {
		t.Errorf("result = %+v, want Imported=2 Duplicate=1 Skipped=2 (blank lines are ignored)", res)
	}
	if got, _ := l.Reviewed(ctx, "eshu-hq/eshu", 4979, "7d17e6e8a90726710bab5147da291f8a43e3f9d1"); !got {
		t.Error("imported row not found; cutover would re-review history")
	}
	e, err := l.Get(ctx, "eshu-hq/eshu", 4977, "79952b866a02385da0f2bafc76dde35d34a7bc43")
	if err != nil {
		t.Fatal(err)
	}
	if e.ReviewID != "unknown" || e.ReviewedAt.IsZero() {
		t.Errorf("imported entry = %+v, want review id and timestamp preserved", e)
	}
}

func TestSummaryCountsReviewsAndFindsTheLatest(t *testing.T) {
	l, _ := open(t)
	ctx := context.Background()
	empty, err := l.Summary(ctx)
	if err != nil || empty.Total != 0 || !empty.Latest.ReviewedAt.IsZero() {
		t.Fatalf("Summary() on an empty ledger = %+v, %v", empty, err)
	}

	old := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	newer := time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)
	for _, e := range []Entry{
		{Repo: "o/a", PR: 1, HeadSHA: "s1", ReviewID: "1", Engine: "muse", ReviewedAt: old},
		{Repo: "o/b", PR: 2, HeadSHA: "s2", ReviewID: "2", Engine: "muse", ReviewedAt: newer},
		{Repo: "o/a", PR: 1, HeadSHA: "s3", ReviewID: "3", Engine: "muse", ReviewedAt: old.Add(time.Hour)},
	} {
		if err := l.Record(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	got, err := l.Summary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.Total != 3 {
		t.Errorf("Total = %d, want 3", got.Total)
	}
	if got.Latest.Repo != "o/b" || got.Latest.PR != 2 || !got.Latest.ReviewedAt.Equal(newer) {
		t.Errorf("Latest = %+v, want o/b#2 at %v", got.Latest, newer)
	}
}
