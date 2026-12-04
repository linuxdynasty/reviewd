package main

import (
	"context"
	"fmt"

	"github.com/linuxdynasty/reviewd/internal/app"
)

// maxRecurrenceDays bounds --days to a century, well inside the range where
// date arithmetic and the ledger's timestamps stay ordered.
const maxRecurrenceDays = 36500

func runRecurrences(ctx context.Context, args []string, e environment) int {
	fs, cfgPath := e.flagSet("recurrences")
	repo := fs.String("repo", "", "report only this repository (owner/name)")
	days := fs.Int("days", 30, "look back this many days")
	minimum := fs.Int("min", 2, "report groups seen in at least this many distinct pull requests")
	asJSON := fs.Bool("json", false, "print JSON")
	if fs.Parse(args) != nil {
		return 2
	}
	if badArgs(fs, e) {
		return 2
	}
	if *repo != "" && !validRepo(*repo) {
		fmt.Fprintf(e.stderr, "reviewd: --repo %q must look like owner/name\n", *repo)
		return 2
	}
	if *days < 1 || *days > maxRecurrenceDays {
		fmt.Fprintf(e.stderr, "reviewd: --days must be between 1 and %d\n", maxRecurrenceDays)
		return 2
	}
	if *minimum < 1 {
		fmt.Fprintln(e.stderr, "reviewd: --min must be at least 1")
		return 2
	}
	cfg, ok := e.loadConfig(*cfgPath)
	if !ok {
		return 2
	}
	out, err := app.Recurrences(ctx, cfg, e.options(), app.RecurrenceOptions{Repo: *repo, Days: *days, Min: *minimum, JSON: *asJSON})
	if err != nil {
		fmt.Fprintf(e.stderr, "reviewd: %v\n", err)
		return 1
	}
	fmt.Fprint(e.stdout, out)
	return 0
}
