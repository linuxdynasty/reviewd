// Command reviewd reviews GitHub pull requests the way a careful, hostile
// reviewer would, for one repository, a list of them, or a whole organization.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"unicode"

	"github.com/linuxdynasty/reviewd/internal/app"
	"github.com/linuxdynasty/reviewd/internal/config"
	"github.com/linuxdynasty/reviewd/internal/service"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const usage = `reviewd reviews GitHub pull requests.

Usage: reviewd <command> [flags]

Commands:
  daemon          poll for pull requests and review them until stopped
  once            run one polling cycle and exit
  validate        check the config, token, tools and engines on this machine
  status          show whether the daemon is running and what it last did
  recurrences     report findings that keep recurring, by repository, class and directory
  migrate-ledger  import the old daemon's reviewed.tsv into the ledger
  install-skill   install the hostile-review skill and reviewer agent for Claude Code
  install-service   run the daemon in the background (launchd on macOS, systemd on Linux)
  uninstall-service stop and remove that service
  version         print the version

Every command except version reads the config file given by --config, else the
REVIEWD_CONFIG environment variable, else ~/.config/reviewd/config.toml.
`

// environment is everything run takes from the process, so tests can replace it.
type environment struct {
	stdout, stderr io.Writer
	getenv         func(string) string
	home           string
	apiBase        string
	remoteURL      func(string) string
	lookPath       func(string) (string, error)
	// goos and runner are what install-service targets; empty/nil mean this
	// machine's OS and the real service manager.
	goos   string
	runner service.Runner
}

func main() {
	home, _ := os.UserHomeDir()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], environment{
		stdout: os.Stdout, stderr: os.Stderr, getenv: os.Getenv, home: home, lookPath: exec.LookPath,
	})
	stop()
	os.Exit(code)
}

// run executes one command and returns the process exit code: 0 on success,
// 1 when the work failed, 2 for bad usage or configuration.
func run(ctx context.Context, args []string, e environment) int {
	if len(args) == 0 {
		fmt.Fprint(e.stderr, usage)
		return 2
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "help", "-h", "--help":
		fmt.Fprint(e.stdout, usage)
		return 0
	case "version":
		fmt.Fprintf(e.stdout, "reviewd %s\n", version)
		return 0
	case "daemon":
		return runDaemon(ctx, rest, e)
	case "once":
		return runOnce(ctx, rest, e)
	case "validate":
		return runValidate(ctx, rest, e)
	case "status":
		return runStatus(rest, e)
	case "recurrences":
		return runRecurrences(ctx, rest, e)
	case "migrate-ledger":
		return runMigrate(ctx, rest, e)
	case "install-skill":
		return runInstallSkill(rest, e)
	case "install-service":
		return runService(ctx, rest, e, true)
	case "uninstall-service":
		return runService(ctx, rest, e, false)
	}
	fmt.Fprintf(e.stderr, "reviewd: unknown command %q\n\n%s", cmd, usage)
	return 2
}

func (e environment) options() app.Options {
	return app.Options{Home: e.home, Getenv: e.getenv, APIBase: e.apiBase, RemoteURL: e.remoteURL, LookPath: e.lookPath}
}

// flagSet returns a flag set that reports errors on stderr and the --config flag.
func (e environment) flagSet(name string) (*flag.FlagSet, *string) {
	fs := flag.NewFlagSet("reviewd "+name, flag.ContinueOnError)
	fs.SetOutput(e.stderr)
	return fs, fs.String("config", "", "path to the config file")
}

// loadConfig resolves the config path and loads it. A problem is reported on
// stderr and ok is false.
func (e environment) loadConfig(flagPath string) (cfg *config.Config, ok bool) {
	cfg, _, ok = e.loadConfigPath(flagPath)
	return cfg, ok
}

// loadConfigPath is loadConfig that also returns the resolved path.
func (e environment) loadConfigPath(flagPath string) (cfg *config.Config, path string, ok bool) {
	path = flagPath
	if path == "" && e.getenv != nil {
		path = e.getenv("REVIEWD_CONFIG")
	}
	if path == "" {
		path = filepath.Join(e.home, ".config", "reviewd", "config.toml")
	}
	cfg, err := config.Load(path)
	if err != nil {
		hint := ""
		if os.IsNotExist(unwrapPathError(err)) {
			hint = "\ncopy reviewd.example.toml to that path, or pass --config"
		}
		fmt.Fprintf(e.stderr, "reviewd: config %s: %v%s\n", path, err, hint)
		return nil, "", false
	}
	return cfg, path, true
}

func unwrapPathError(err error) error {
	for err != nil {
		if pe, ok := err.(*os.PathError); ok {
			return pe.Err
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return err
		}
		err = u.Unwrap()
	}
	return err
}

func validRepo(s string) bool {
	owner, name, ok := strings.Cut(s, "/")
	// A name holds no whitespace; one that did would match no repository and
	// read as an empty result.
	return ok && owner != "" && name != "" && !strings.Contains(name, "/") &&
		!strings.ContainsFunc(s, unicode.IsSpace)
}
