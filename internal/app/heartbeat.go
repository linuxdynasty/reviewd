package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/linuxdynasty/reviewd/internal/poller"
)

// heartbeat writes status.json after every cycle, so `reviewd status` and a
// health check can tell a live daemon from a stuck one without talking to it.
type heartbeat struct {
	path    string
	mu      sync.Mutex
	started time.Time
	cycles  int
}

// beat is the content of status.json.
type beat struct {
	PID         int       `json:"pid"`
	StartedAt   time.Time `json:"started_at"`
	LastCycleAt time.Time `json:"last_cycle_at"`
	Cycles      int       `json:"cycles"`
	Last        cycle     `json:"last"`
}

type cycle struct {
	Repos            int    `json:"repos"`
	PRsSeen          int    `json:"prs_seen"`
	Reviewed         int    `json:"reviewed"`
	AlreadyReviewed  int    `json:"already_reviewed"`
	Drafts           int    `json:"drafts"`
	WaitingForChecks int    `json:"waiting_for_checks"`
	AwaitingApproval int    `json:"awaiting_approval"`
	GivenUp          int    `json:"given_up"`
	Failed           int    `json:"failed"`
	RepoErrors       int    `json:"repo_errors"`
	RecordErrors     int    `json:"record_errors"`
	Backoff          string `json:"backoff"`
}

func (h *heartbeat) start() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.started = time.Now().UTC()
	h.cycles = 0
}

// record is the poller's OnCycle callback.
func (h *heartbeat) record(st poller.Stats) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.cycles++
	b := beat{
		PID: os.Getpid(), StartedAt: h.started, LastCycleAt: time.Now().UTC(), Cycles: h.cycles,
		Last: cycle{Repos: st.Repos, PRsSeen: st.PRsSeen, Reviewed: st.Reviewed, AlreadyReviewed: st.AlreadyReviewed,
			Drafts: st.Drafts, WaitingForChecks: st.WaitingForChecks, AwaitingApproval: st.AwaitingApproval, GivenUp: st.GivenUp, Failed: st.Failed, RepoErrors: st.RepoErrors,
			RecordErrors: st.RecordErrors, Backoff: st.Backoff.String()},
	}
	if err := writeAtomic(h.path, b); err != nil {
		fmt.Fprintf(os.Stderr, "reviewd: write heartbeat: %v\n", err)
	}
}

// writeAtomic replaces path so a reader never sees a half-written file.
func writeAtomic(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".status-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
