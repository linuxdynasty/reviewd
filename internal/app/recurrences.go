package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/linuxdynasty/reviewd/internal/config"
	"github.com/linuxdynasty/reviewd/internal/ledger"
	"github.com/linuxdynasty/reviewd/internal/poster"
)

// maxContractRunes bounds a sample contract in the text report. The JSON
// report carries it whole.
const maxContractRunes = 200

// RecurrenceOptions selects what the recurrences report covers.
type RecurrenceOptions struct {
	// Repo limits the report to "owner/name". Empty means every repository.
	Repo string
	// Days is how far back from now the report looks.
	Days int
	// Min is how many distinct pull requests a group needs to be reported.
	Min int
	// JSON selects a JSON array instead of text.
	JSON bool
}

// Recurrences reports the findings that recur in cfg's ledger, grouped by
// repository, class and directory. Like Status it needs no token and no daemon
// lock. It records no reviews or findings, and without a ledger the report is
// empty and nothing is created. An existing ledger is not opened read-only:
// ledger.Open adds any missing table or index, sets WAL journal mode and raises
// an older schema version.
func Recurrences(ctx context.Context, cfg *config.Config, o Options, q RecurrenceOptions) (string, error) {
	o = o.withDefaults()
	groups := []ledger.Recurrence{}
	dbPath := filepath.Join(cfg.StateDirPath(o.Home), "ledger.db")
	_, err := os.Stat(dbPath)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return "", fmt.Errorf("find ledger: %w", err)
	default:
		led, err := ledger.Open(dbPath)
		if err != nil {
			return "", err
		}
		defer led.Close()
		groups, err = led.Recurrences(ctx, ledger.RecurrenceQuery{
			Repo: q.Repo, Since: time.Now().AddDate(0, 0, -q.Days), Min: q.Min,
		})
		if err != nil {
			return "", err
		}
	}
	// Rows are cleaned as they are read too, so neither form of the report
	// depends on what stored them.
	for i := range groups {
		plainGroup(&groups[i])
	}
	if q.JSON {
		out, err := json.MarshalIndent(groups, "", "  ")
		if err != nil {
			return "", fmt.Errorf("encode recurrences: %w", err)
		}
		return string(out) + "\n", nil
	}
	return recurrenceText(groups, q), nil
}

// plainGroup passes every stored string of g through poster.PlainText.
func plainGroup(g *ledger.Recurrence) {
	g.Repo, g.Class, g.Dir = poster.PlainText(g.Repo), poster.PlainText(g.Class), poster.PlainText(g.Dir)
	for i, c := range g.Contracts {
		g.Contracts[i] = poster.PlainText(c)
	}
}

// flatten replaces the newlines and tabs poster.PlainText keeps, for a field
// that is printed uncut within a line.
var flatten = strings.NewReplacer("\n", " ", "\t", " ")

func recurrenceText(groups []ledger.Recurrence, q RecurrenceOptions) string {
	if len(groups) == 0 {
		return fmt.Sprintf("no finding group reached %s in the last %s\n", plural(q.Min, "pull request"), plural(q.Days, "day"))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "recurring findings in the last %s (at least %s per group):\n", plural(q.Days, "day"), plural(q.Min, "pull request"))
	for _, g := range groups {
		fmt.Fprintf(&b, "\n%s  %s  %s\n", flatten.Replace(g.Repo), oneLine(g.Class), flatten.Replace(g.Dir))
		fmt.Fprintf(&b, "  %s in %s, last seen %s\n", plural(g.Count, "finding"), plural(g.PRs, "pull request"), g.LastSeen.Format(time.RFC3339))
		for _, c := range g.Contracts {
			fmt.Fprintf(&b, "  - %s\n", oneLine(c))
		}
	}
	return b.String()
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// oneLine keeps engine text to one bounded line, so it cannot pass itself off
// as another line of the report.
func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= maxContractRunes {
		return s
	}
	return string([]rune(s)[:maxContractRunes]) + "..."
}
