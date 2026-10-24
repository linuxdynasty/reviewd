// Package service installs reviewd as a background service: a launchd user
// agent on macOS or a systemd user unit on Linux. The unit runs
// `reviewd daemon --config <file>` and carries no secrets; the GitHub token
// reaches the daemon through the config's token_file.
package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	launchdLabel = "dev.reviewd"
	systemdName  = "reviewd.service"
)

// Params describes the installation.
type Params struct {
	// GOOS selects the service manager: "darwin" or "linux".
	GOOS string
	// UID is the user id, needed for launchd's per-user domain.
	UID int
	// Home is the user's home directory.
	Home string
	// Binary is the absolute path of the reviewd executable.
	Binary string
	// Config is the absolute path of the config file.
	Config string
	// StateDir is where the daemon keeps its state; it is the working directory.
	StateDir string
	// Path is the PATH the daemon runs with. A service manager starts with a
	// minimal PATH, so the directories of git, rg and the engine go here.
	Path string
}

// Unit is a rendered service definition.
type Unit struct {
	// Path is where the unit file belongs.
	Path    string
	Content string
}

// Runner runs the service manager's commands.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) (output string, err error)
}

// ExecRunner runs real commands.
type ExecRunner struct{}

// Run implements Runner.
func (ExecRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// Render builds the unit for p without touching the system.
func Render(p Params) (Unit, error) {
	if p.GOOS != "darwin" && p.GOOS != "linux" {
		return Unit{}, fmt.Errorf("service: %s is not supported; use macOS (launchd) or Linux (systemd)", p.GOOS)
	}
	for name, v := range map[string]string{"binary": p.Binary, "config": p.Config, "state directory": p.StateDir, "PATH": p.Path, "home": p.Home} {
		if v == "" {
			return Unit{}, fmt.Errorf("service: %s is empty", name)
		}
		if strings.ContainsAny(v, "\n\r\x00") {
			return Unit{}, fmt.Errorf("service: %s contains a control character", name)
		}
	}
	if !filepath.IsAbs(p.Binary) || !filepath.IsAbs(p.Config) {
		return Unit{}, errors.New("service: the binary and config paths must be absolute, because the service starts elsewhere")
	}
	if info, err := os.Stat(p.Binary); err != nil || info.IsDir() {
		return Unit{}, fmt.Errorf("service: binary %s does not exist", p.Binary)
	}
	if p.GOOS == "darwin" {
		return Unit{Path: filepath.Join(p.Home, "Library", "LaunchAgents", launchdLabel+".plist"), Content: plist(p)}, nil
	}
	return Unit{Path: filepath.Join(p.Home, ".config", "systemd", "user", systemdName), Content: systemdUnit(p)}, nil
}

func plist(p Params) string {
	s := func(v string) string {
		var b strings.Builder
		_ = xmlEscape(&b, v)
		return "<string>" + b.String() + "</string>"
	}
	log := filepath.Join(p.StateDir, "launchd.log")
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	` + s(launchdLabel) + `
	<key>ProgramArguments</key>
	<array>
		` + s(p.Binary) + `
		` + s("daemon") + `
		` + s("--config") + `
		` + s(p.Config) + `
	</array>
	<key>EnvironmentVariables</key>
	<dict>
		<key>PATH</key>
		` + s(p.Path) + `
		<key>HOME</key>
		` + s(p.Home) + `
	</dict>
	<key>WorkingDirectory</key>
	` + s(p.StateDir) + `
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<key>ThrottleInterval</key>
	<integer>30</integer>
	<key>StandardOutPath</key>
	` + s(log) + `
	<key>StandardErrorPath</key>
	` + s(log) + `
</dict>
</plist>
`
}

func systemdUnit(p Params) string {
	return `[Unit]
Description=reviewd pull request reviewer
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=` + sdQuote(p.Binary) + ` daemon --config ` + sdQuote(p.Config) + `
WorkingDirectory=` + sdPercent(p.StateDir) + `
Environment=` + sdQuoteWith(sdPercent, "PATH="+p.Path) + `
Restart=on-failure
RestartSec=30

[Install]
WantedBy=default.target
`
}

// sdPercent doubles "%", which systemd expands as a specifier in every
// setting.
func sdPercent(s string) string { return strings.ReplaceAll(s, "%", "%%") }

// sdEscape also doubles "$", which systemd expands as a variable in the
// arguments of ExecStart only.
func sdEscape(s string) string { return strings.ReplaceAll(sdPercent(s), "$", "$$") }

// sdQuote quotes an ExecStart argument only when it needs it.
func sdQuote(s string) string {
	if strings.ContainsAny(s, " \t\"'\\") {
		return sdQuoteWith(sdEscape, s)
	}
	return sdEscape(s)
}

// sdQuoteWith double-quotes s after applying esc.
func sdQuoteWith(esc func(string) string, s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(esc(s)) + `"`
}

// Install writes the unit and starts the service. With dryRun it only prints
// what it would write and run.
func Install(ctx context.Context, p Params, r Runner, w io.Writer, dryRun bool) error {
	unit, err := Render(p)
	if err != nil {
		return err
	}
	cmds := startCommands(p, unit)
	if dryRun {
		fmt.Fprintf(w, "Would write %s:\n\n%s\nThen run:\n", unit.Path, unit.Content)
		for _, c := range cmds {
			fmt.Fprintf(w, "  %s %s\n", c.name, strings.Join(c.args, " "))
		}
		return nil
	}
	if err := os.MkdirAll(p.StateDir, 0o700); err != nil {
		return fmt.Errorf("service: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(unit.Path), 0o755); err != nil {
		return fmt.Errorf("service: %w", err)
	}
	if err := os.WriteFile(unit.Path, []byte(unit.Content), 0o644); err != nil {
		return fmt.Errorf("service: %w", err)
	}
	if err := os.Chmod(unit.Path, 0o644); err != nil {
		return fmt.Errorf("service: %w", err)
	}
	for _, c := range cmds {
		out, err := r.Run(ctx, c.name, c.args...)
		if err != nil && !c.optional {
			return fmt.Errorf("service: %s %s: %w: %s", c.name, strings.Join(c.args, " "), err, out)
		}
	}
	fmt.Fprintf(w, "Installed %s\n\n", unit.Path)
	fmt.Fprintf(w, "The service does not inherit your shell's environment. Put the GitHub token in a file only you can read\n"+
		"(chmod 600) and set token_file in %s, then run `reviewd validate`.\n"+
		"Logs: %s\n", p.Config, filepath.Join(p.StateDir, "reviewd.log"))
	if p.GOOS == "linux" {
		fmt.Fprintln(w, "\nOn a headless host, run `loginctl enable-linger $USER` once so the service starts at boot and survives logout.")
	}
	return nil
}

// Uninstall stops the service and removes its unit. It succeeds when nothing
// is installed.
func Uninstall(ctx context.Context, p Params, r Runner, w io.Writer, dryRun bool) error {
	unit, err := Render(p)
	if err != nil {
		return err
	}
	if dryRun {
		fmt.Fprintf(w, "Would stop the service and remove %s\n", unit.Path)
		return nil
	}
	if p.GOOS == "darwin" {
		_, _ = r.Run(ctx, "launchctl", "bootout", launchdDomain(p)+"/"+launchdLabel)
	} else {
		_, _ = r.Run(ctx, "systemctl", "--user", "disable", "--now", systemdName)
	}
	if err := os.Remove(unit.Path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("service: %w", err)
	}
	if p.GOOS == "linux" {
		_, _ = r.Run(ctx, "systemctl", "--user", "daemon-reload")
	}
	fmt.Fprintf(w, "Removed %s. The state directory %s was left in place.\n", unit.Path, p.StateDir)
	return nil
}

type command struct {
	name     string
	args     []string
	optional bool
}

func launchdDomain(p Params) string { return "gui/" + strconv.Itoa(p.UID) }

func startCommands(p Params, unit Unit) []command {
	if p.GOOS == "darwin" {
		return []command{
			// Replace a running copy; a first install has none to boot out.
			{name: "launchctl", args: []string{"bootout", launchdDomain(p) + "/" + launchdLabel}, optional: true},
			{name: "launchctl", args: []string{"bootstrap", launchdDomain(p), unit.Path}},
		}
	}
	return []command{
		{name: "systemctl", args: []string{"--user", "daemon-reload"}},
		{name: "systemctl", args: []string{"--user", "enable", "--now", systemdName}},
	}
}

// ToolPath builds a PATH for the service: the directory of each tool that look
// can find, in order, then the standard system directories, without repeats.
func ToolPath(look func(string) (string, error), tools []string) string {
	var dirs []string
	seen := map[string]bool{}
	add := func(d string) {
		if d != "" && !seen[d] {
			seen[d] = true
			dirs = append(dirs, d)
		}
	}
	for _, t := range tools {
		if p, err := look(t); err == nil {
			add(filepath.Dir(p))
		}
	}
	add("/usr/bin")
	add("/bin")
	return strings.Join(dirs, ":")
}
