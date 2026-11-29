package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/linuxdynasty/reviewd/internal/app"
	"github.com/linuxdynasty/reviewd/internal/config"
	"github.com/linuxdynasty/reviewd/internal/engine"
	"github.com/linuxdynasty/reviewd/internal/ledger"
	"github.com/linuxdynasty/reviewd/internal/logfile"
	"github.com/linuxdynasty/reviewd/internal/poller"
	"github.com/linuxdynasty/reviewd/internal/service"
	"github.com/linuxdynasty/reviewd/internal/skill"
)

const (
	logMaxBytes = 10 << 20
	logKeep     = 5
)

func runValidate(ctx context.Context, args []string, e environment) int {
	fs, cfgPath := e.flagSet("validate")
	if fs.Parse(args) != nil {
		return 2
	}
	if badArgs(fs, e) {
		return 2
	}
	cfg, ok := e.loadConfig(*cfgPath)
	if !ok {
		return 2
	}
	rep := app.Validate(ctx, cfg, e.options())
	fmt.Fprint(e.stdout, rep)
	if !rep.OK() {
		return 1
	}
	return 0
}

func runStatus(args []string, e environment) int {
	fs, cfgPath := e.flagSet("status")
	if fs.Parse(args) != nil {
		return 2
	}
	if badArgs(fs, e) {
		return 2
	}
	cfg, ok := e.loadConfig(*cfgPath)
	if !ok {
		return 2
	}
	out, err := app.Status(cfg, e.options())
	if err != nil {
		fmt.Fprintf(e.stderr, "reviewd: %v\n", err)
		return 1
	}
	fmt.Fprint(e.stdout, out)
	return 0
}

func runOnce(ctx context.Context, args []string, e environment) int {
	fs, cfgPath := e.flagSet("once")
	repo := fs.String("repo", "", "review only this repository (owner/name)")
	org := fs.String("org", "", "review only this organization")
	engineName := fs.String("engine", "", "use this engine instead of the configured one")
	pr := fs.Int("pr", 0, "review only this pull request number")
	dry := fs.Bool("dry-run", false, "run the review but print it instead of posting; nothing is recorded")
	rereview := fs.Bool("rereview", false, "review heads that already have a review and post a new one; a head the ledger has a row for keeps that row, and a head with none gets one")
	if fs.Parse(args) != nil {
		return 2
	}
	if badArgs(fs, e) {
		return 2
	}
	if *pr < 0 {
		fmt.Fprintln(e.stderr, "reviewd: --pr must be a pull request number")
		return 2
	}
	if *repo != "" && *org != "" {
		fmt.Fprintln(e.stderr, "reviewd: use --repo or --org, not both")
		return 2
	}
	if *repo != "" && !validRepo(*repo) {
		fmt.Fprintf(e.stderr, "reviewd: --repo %q must look like owner/name\n", *repo)
		return 2
	}
	cfg, ok := e.loadConfig(*cfgPath)
	if !ok {
		return 2
	}
	applyOverrides(cfg, *repo, *org, *engineName)

	a, err := app.New(ctx, cfg, e.onceOptions(*pr, *dry, *rereview))
	if err != nil {
		fmt.Fprintf(e.stderr, "reviewd: %v\n", err)
		return 1
	}
	defer a.Close()
	st, err := a.Once(ctx)
	if err != nil {
		fmt.Fprintf(e.stderr, "reviewd: %v\n", err)
		return 1
	}
	fmt.Fprintln(e.stdout, summarize(st))
	if st.Failed > 0 || st.RepoErrors > 0 || st.RecordErrors > 0 {
		return 1
	}
	return 0
}

// onceOptions are the app options for a one-off run. A dry run must reach the
// app as DryRun, because that is the only thing standing between the operator
// and a real review being posted.
func (e environment) onceOptions(pr int, dry, rereview bool) app.Options {
	opts := e.options()
	opts.Log = slog.New(slog.NewTextHandler(e.stderr, nil))
	opts.OnlyPR = pr
	opts.Rereview = rereview
	if dry {
		opts.DryRun = e.stdout
	}
	return opts
}

// applyOverrides narrows or redirects a loaded config for a one-off run:
// --repo or --org replace every configured target, and --engine replaces the
// engine everywhere, including per-target overrides.
func applyOverrides(cfg *config.Config, repo, org, engineName string) {
	switch {
	case repo != "":
		cfg.Targets = []config.Target{{Repo: repo}}
	case org != "":
		cfg.Targets = []config.Target{{Org: org}}
	}
	if engineName != "" {
		cfg.Defaults.Engine = engineName
		for i := range cfg.Targets {
			cfg.Targets[i].Engine = ""
		}
	}
}

func summarize(st poller.Stats) string {
	return fmt.Sprintf("repos %d, PRs seen %d, reviewed %d, already reviewed %d, drafts %d, failed %d, given up %d, repo errors %d, record errors %d",
		st.Repos, st.PRsSeen, st.Reviewed, st.AlreadyReviewed, st.Drafts, st.Failed, st.GivenUp, st.RepoErrors, st.RecordErrors)
}

func runDaemon(ctx context.Context, args []string, e environment) int {
	fs, cfgPath := e.flagSet("daemon")
	toStderr := fs.Bool("log-stderr", false, "also write log lines to stderr")
	if fs.Parse(args) != nil {
		return 2
	}
	if badArgs(fs, e) {
		return 2
	}
	cfg, ok := e.loadConfig(*cfgPath)
	if !ok {
		return 2
	}
	stateDir := cfg.StateDirPath(e.home)
	lf, err := logfile.Open(filepath.Join(stateDir, "reviewd.log"), logMaxBytes, logKeep)
	if err != nil {
		fmt.Fprintf(e.stderr, "reviewd: %v\n", err)
		return 1
	}
	defer lf.Close()
	var w interface{ Write([]byte) (int, error) } = lf
	if *toStderr || isTerminal(e) {
		w = multi{lf, e.stderr}
	}
	opts := e.options()
	opts.Log = slog.New(slog.NewJSONHandler(w, nil))
	a, err := app.New(ctx, cfg, opts)
	if err != nil {
		opts.Log.Error("reviewd could not start", "error", err.Error())
		fmt.Fprintf(e.stderr, "reviewd: %v\n", err)
		return 1
	}
	defer a.Close()
	if err := a.Daemon(ctx); err != nil {
		opts.Log.Error("reviewd stopped with an error", "error", err.Error())
		fmt.Fprintf(e.stderr, "reviewd: %v\n", err)
		return 1
	}
	return 0
}

// multi writes to several writers, stopping at the first error.
type multi []interface{ Write([]byte) (int, error) }

func (m multi) Write(p []byte) (int, error) {
	for _, w := range m {
		if n, err := w.Write(p); err != nil {
			return n, err
		}
	}
	return len(p), nil
}

// isTerminal reports whether stderr is a terminal, where log lines should show.
func isTerminal(e environment) bool {
	f, ok := e.stderr.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func runMigrate(ctx context.Context, args []string, e environment) int {
	fs, cfgPath := e.flagSet("migrate-ledger")
	from := fs.String("from", "", "path to the old reviewed.tsv")
	repo := fs.String("repo", "", "repository the old rows belong to (owner/name)")
	if fs.Parse(args) != nil {
		return 2
	}
	if badArgs(fs, e) {
		return 2
	}
	if *from == "" || !validRepo(*repo) {
		fmt.Fprintln(e.stderr, "reviewd: migrate-ledger needs --from <reviewed.tsv> and --repo owner/name")
		return 2
	}
	cfg, ok := e.loadConfig(*cfgPath)
	if !ok {
		return 2
	}
	src, err := os.Open(*from)
	if err != nil {
		fmt.Fprintf(e.stderr, "reviewd: %v\n", err)
		return 1
	}
	defer src.Close()
	stateDir := cfg.StateDirPath(e.home)
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		fmt.Fprintf(e.stderr, "reviewd: %v\n", err)
		return 1
	}
	led, err := ledger.Open(filepath.Join(stateDir, "ledger.db"))
	if err != nil {
		fmt.Fprintf(e.stderr, "reviewd: %v\n", err)
		return 1
	}
	defer led.Close()
	res, err := led.ImportTSV(ctx, src, *repo)
	if err != nil {
		fmt.Fprintf(e.stderr, "reviewd: %v\n", err)
		return 1
	}
	fmt.Fprintf(e.stdout, "imported %d, already present %d, skipped %d malformed lines (rows attributed to %s)\n",
		res.Imported, res.Duplicate, res.Skipped, strings.TrimSpace(*repo))
	return 0
}

func runService(ctx context.Context, args []string, e environment, install bool) int {
	name := "uninstall-service"
	if install {
		name = "install-service"
	}
	fs, cfgPath := e.flagSet(name)
	dry := fs.Bool("dry-run", false, "print what would be done and change nothing")
	if fs.Parse(args) != nil {
		return 2
	}
	if badArgs(fs, e) {
		return 2
	}
	cfg, path, ok := e.loadConfigPath(*cfgPath)
	if !ok {
		return 2
	}
	absConfig, err := filepath.Abs(path)
	if err != nil {
		fmt.Fprintf(e.stderr, "reviewd: %v\n", err)
		return 1
	}
	self, err := os.Executable()
	if err == nil {
		self, err = filepath.EvalSymlinks(self)
	}
	if err != nil {
		fmt.Fprintf(e.stderr, "reviewd: cannot find this executable: %v\n", err)
		return 1
	}
	goos := e.goos
	if goos == "" {
		goos = runtime.GOOS
	}
	look := e.lookPath
	if look == nil {
		look = exec.LookPath
	}
	var runner service.Runner = service.ExecRunner{}
	if e.runner != nil {
		runner = e.runner
	}
	tools := []string{"git", "rg"}
	seenBin := map[string]bool{"git": true, "rg": true}
	for _, t := range cfg.Targets {
		for _, bin := range engine.Binaries(cfg.Effective(t).Engine) {
			if !seenBin[bin] {
				seenBin[bin] = true
				tools = append(tools, bin)
			}
		}
	}
	params := service.Params{
		GOOS: goos, UID: os.Getuid(), Home: e.home, Binary: self, Config: absConfig,
		StateDir: cfg.StateDirPath(e.home), Path: service.ToolPath(look, tools),
	}
	do := service.Uninstall
	if install {
		do = service.Install
	}
	if err := do(ctx, params, runner, e.stdout, *dry); err != nil {
		fmt.Fprintf(e.stderr, "reviewd: %v\n", err)
		return 1
	}
	return 0
}

func runInstallSkill(args []string, e environment) int {
	fs := flag.NewFlagSet("reviewd install-skill", flag.ContinueOnError)
	fs.SetOutput(e.stderr)
	repo := fs.String("repo", "", "install into this existing repository (.agents/skills and .agents/agents) instead of your user directories")
	skillsDir := fs.String("skills-dir", "", "skills directory (default ~/.claude/skills)")
	agentsDir := fs.String("agents-dir", "", "agents directory (default ~/.claude/agents)")
	noAgent := fs.Bool("no-agent", false, "install the skill only")
	force := fs.Bool("force", false, "replace the files it ships in a skill or agent that was not generated by reviewd")
	dry := fs.Bool("dry-run", false, "print what would be installed and change nothing")
	if fs.Parse(args) != nil {
		return 2
	}
	if badArgs(fs, e) {
		return 2
	}
	if *repo != "" && (*skillsDir != "" || *agentsDir != "") {
		fmt.Fprintln(e.stderr, "reviewd: use --repo, or --skills-dir and --agents-dir, not both")
		return 2
	}
	fail := func(format string, a ...any) int {
		fmt.Fprintf(e.stderr, "reviewd: "+format+"\n", a...)
		return 2
	}
	opts := skill.Options{Force: *force, DryRun: *dry}
	switch {
	case *repo != "":
		root, err := expandHome(*repo, e.home)
		if err != nil {
			return fail("--repo: %v", err)
		}
		if info, err := os.Stat(root); err != nil || !info.IsDir() {
			return fail("--repo %s is not an existing directory; refusing to create a tree for a typo", *repo)
		}
		opts.SkillsDir = filepath.Join(root, ".agents", "skills")
		opts.AgentsDir = filepath.Join(root, ".agents", "agents")
	default:
		var err error
		if opts.SkillsDir, err = userDir(*skillsDir, e.home, "skills"); err != nil {
			return fail("%v", err)
		}
		if !*noAgent {
			if opts.AgentsDir, err = userDir(*agentsDir, e.home, "agents"); err != nil {
				return fail("%v", err)
			}
		}
	}
	if *noAgent {
		opts.AgentsDir = ""
	}
	if err := skill.Install(opts, e.stdout); err != nil {
		fmt.Fprintf(e.stderr, "reviewd: %v\n", err)
		return 1
	}
	return 0
}

// userDir returns dir with a leading ~ expanded, or ~/.claude/<kind> when dir is
// empty. It fails when it would need a home directory and there is none, rather
// than write a tree into whatever the current directory happens to be.
func userDir(dir, home, kind string) (string, error) {
	if dir == "" {
		if home == "" {
			return "", fmt.Errorf("cannot find your home directory for the default %s directory; pass --%s-dir", kind, kind)
		}
		return filepath.Join(home, ".claude", kind), nil
	}
	return expandHome(dir, home)
}

// expandHome expands a leading "~" or "~/" using home.
func expandHome(p, home string) (string, error) {
	if p != "~" && !strings.HasPrefix(p, "~/") {
		return p, nil
	}
	if home == "" {
		return "", fmt.Errorf("cannot expand %q: no home directory", p)
	}
	return filepath.Join(home, strings.TrimPrefix(p, "~")), nil
}

// badArgs reports a command line that parsed but cannot mean what it says, and
// prints why. It catches two things the flag package lets through:
//
//   - A non-flag word left after parsing. Parsing stops at the first one, so
//     anything after it, such as a --dry-run, would be silently ignored and the
//     command would do the real thing.
//   - A string flag whose value is empty or starts with a dash. A value flag
//     takes whatever comes next, so `--skills-dir --dry-run` swallowed the dry
//     run, and an empty value, such as a blank shell variable, reads as "not
//     given" and widens the command to its default scope.
func badArgs(fs *flag.FlagSet, e environment) bool {
	var bad string
	fs.Visit(func(f *flag.Flag) {
		g, ok := f.Value.(flag.Getter)
		if !ok || bad != "" {
			return
		}
		v, isString := g.Get().(string)
		switch {
		case !isString:
		case v == "":
			bad = fmt.Sprintf("--%s was given an empty value (an unset shell variable?)", f.Name)
		case strings.HasPrefix(v, "-"):
			bad = fmt.Sprintf("--%s takes a value but was followed by %q; did you mean to give it a value?", f.Name, v)
		}
	})
	if bad != "" {
		fmt.Fprintf(e.stderr, "reviewd: %s\n", bad)
		return true
	}
	if fs.NArg() == 0 {
		return false
	}
	fmt.Fprintf(e.stderr, "reviewd: unexpected argument %q (flags come first, and %s takes no other arguments)\n", fs.Arg(0), fs.Name())
	return true
}
