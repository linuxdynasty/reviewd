package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/linuxdynasty/reviewd/internal/config"
	"github.com/linuxdynasty/reviewd/internal/ledger"
	"github.com/linuxdynasty/reviewd/internal/lock"
)

// Status describes whether a daemon is running for cfg's state directory, what
// its last cycle did, and how many reviews the ledger holds. It reads files
// only, so it works while the daemon runs and never needs a token.
func Status(cfg *config.Config, o Options) (string, error) {
	o = o.withDefaults()
	stateDir := cfg.StateDirPath(o.Home)
	var b strings.Builder
	fmt.Fprintf(&b, "state directory: %s\n", stateDir)

	if pid, held := lock.Holder(filepath.Join(stateDir, "reviewd.lock")); held {
		fmt.Fprintf(&b, "reviewd: running (pid %d)\n", pid)
	} else {
		b.WriteString("reviewd: not running\n")
	}

	if data, err := os.ReadFile(filepath.Join(stateDir, "status.json")); err == nil {
		var hb beat
		if err := json.Unmarshal(data, &hb); err == nil {
			l := hb.Last
			fmt.Fprintf(&b, "last cycle: %s (%s ago); repos %d, PRs seen %d, reviewed %d, already reviewed %d, drafts %d, failed %d, given up %d, repo errors %d, record errors %d, backoff %s\n",
				hb.LastCycleAt.Format(time.RFC3339), time.Since(hb.LastCycleAt).Round(time.Second),
				l.Repos, l.PRsSeen, l.Reviewed, l.AlreadyReviewed, l.Drafts, l.Failed, l.GivenUp, l.RepoErrors, l.RecordErrors, l.Backoff)
		}
	} else {
		b.WriteString("last cycle: no cycle yet\n")
	}

	dbPath := filepath.Join(stateDir, "ledger.db")
	if _, err := os.Stat(dbPath); err != nil {
		b.WriteString("reviews recorded: 0\n")
		return b.String(), nil
	}
	led, err := ledger.Open(dbPath)
	if err != nil {
		return "", err
	}
	defer led.Close()
	sum, err := led.Summary(context.Background())
	if err != nil {
		return "", err
	}
	fmt.Fprintf(&b, "reviews recorded: %d\n", sum.Total)
	if sum.Total > 0 {
		e := sum.Latest
		fmt.Fprintf(&b, "latest review: %s#%d at %s (P0 %d, P1 %d, P2 %d)\n", e.Repo, e.PR, e.ReviewedAt.Format(time.RFC3339), e.P0, e.P1, e.P2)
	}
	return b.String(), nil
}
