package poller

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/ledger"
)

func TestTheReviewsFindingsAreRecordedWithTheReview(t *testing.T) {
	want := []ledger.Finding{{Severity: "P1", Confidence: "high", Class: "leak", Dir: ".", Contract: "close", Title: "t"}}
	store := newStore()
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(7, "aaa")}}}
	p := newPoller(lister, store, &fakeReviewer{result: Result{ReviewID: "42", P1: 1, Findings: want}})

	p.PollOnce(context.Background(), repos("o/r"))

	if len(store.records) != 1 || !reflect.DeepEqual(store.records[0].Findings, want) {
		t.Errorf("records = %+v, want one carrying %+v", store.records, want)
	}
}

func TestAFailedReviewRecordsNoFindings(t *testing.T) {
	store := newStore()
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(7, "aaa")}}}
	p := newPoller(lister, store, &fakeReviewer{failPR: map[int]error{7: errors.New("post failed")}})

	p.PollOnce(context.Background(), repos("o/r"))

	if len(store.records) != 0 {
		t.Errorf("records = %+v, want none", store.records)
	}
}
