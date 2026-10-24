package service

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func params(t *testing.T, goos string) Params {
	t.Helper()
	home := t.TempDir()
	bin := filepath.Join(t.TempDir(), "reviewd")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(home, ".config", "reviewd", "config.toml")
	return Params{GOOS: goos, UID: 501, Home: home, Binary: bin, Config: cfg,
		StateDir: filepath.Join(home, "state"), Path: "/opt/homebrew/bin:/usr/bin:/bin"}
}

func TestLaunchdPlistIsWellFormedAndRunsTheDaemon(t *testing.T) {
	p := params(t, "darwin")
	unit, err := Render(p)
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	if want := filepath.Join(p.Home, "Library", "LaunchAgents", "dev.reviewd.plist"); unit.Path != want {
		t.Errorf("Path = %q, want %q", unit.Path, want)
	}
	if err := xml.NewDecoder(strings.NewReader(unit.Content)).Decode(new(any)); err != nil {
		var syn *xml.SyntaxError
		if errors.As(err, &syn) {
			t.Fatalf("plist is not well-formed XML: %v\n%s", err, unit.Content)
		}
	}
	for _, want := range []string{
		"<string>dev.reviewd</string>", "<string>" + p.Binary + "</string>", "<string>daemon</string>",
		"<string>--config</string>", "<string>" + p.Config + "</string>",
		"<key>RunAtLoad</key>", "<key>KeepAlive</key>", "<key>PATH</key>", "<string>" + p.Path + "</string>",
		"<key>HOME</key>", filepath.Join(p.StateDir, "launchd.log"),
	} {
		if !strings.Contains(unit.Content, want) {
			t.Errorf("plist missing %q:\n%s", want, unit.Content)
		}
	}
	// Restart after a crash, but stay stopped after a clean `launchctl bootout`.
	if !strings.Contains(unit.Content, "<key>SuccessfulExit</key>\n\t\t<false/>") {
		t.Errorf("KeepAlive must restart only after an unsuccessful exit:\n%s", unit.Content)
	}
	if strings.Contains(strings.ToLower(unit.Content), "token") && !strings.Contains(unit.Content, "token_file") {
		t.Errorf("plist mentions a token:\n%s", unit.Content)
	}
}

func TestPlistEscapesSpecialCharactersInPaths(t *testing.T) {
	p := params(t, "darwin")
	p.Config = "/Users/a&b/<cfg> 1/config.toml"
	unit, err := Render(p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(unit.Content, "a&b") || strings.Contains(unit.Content, "<cfg>") {
		t.Errorf("unescaped characters in the plist:\n%s", unit.Content)
	}
	dec := xml.NewDecoder(strings.NewReader(unit.Content))
	var found bool
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		if cd, ok := tok.(xml.CharData); ok && string(cd) == p.Config {
			found = true
		}
	}
	if !found {
		t.Errorf("the config path does not round-trip through the plist:\n%s", unit.Content)
	}
}

func TestPlistPassesPlutilWhenAvailable(t *testing.T) {
	plutil, err := exec.LookPath("plutil")
	if err != nil {
		t.Skip("plutil not available")
	}
	unit, _ := Render(params(t, "darwin"))
	f := filepath.Join(t.TempDir(), "x.plist")
	if err := os.WriteFile(f, []byte(unit.Content), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(plutil, "-lint", f).CombinedOutput(); err != nil {
		t.Errorf("plutil -lint: %v\n%s", err, out)
	}
}

func TestSystemdUnitRunsTheDaemonAndRestartsOnFailure(t *testing.T) {
	p := params(t, "linux")
	unit, err := Render(p)
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	if want := filepath.Join(p.Home, ".config", "systemd", "user", "reviewd.service"); unit.Path != want {
		t.Errorf("Path = %q, want %q", unit.Path, want)
	}
	for _, want := range []string{
		"[Unit]", "[Service]", "[Install]",
		"ExecStart=" + p.Binary + " daemon --config " + p.Config,
		"Restart=on-failure", "RestartSec=", "WantedBy=default.target",
		`Environment="PATH=` + p.Path + `"`, "WorkingDirectory=" + p.StateDir,
	} {
		if !strings.Contains(unit.Content, want) {
			t.Errorf("unit missing %q:\n%s", want, unit.Content)
		}
	}
}

func TestSystemdQuotesPathsThatNeedIt(t *testing.T) {
	p := params(t, "linux")
	p.Config = "/home/u/my configs/50%/a$b.toml"
	unit, err := Render(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(unit.Content, `"/home/u/my configs/50%%/a$$b.toml"`) {
		t.Errorf("ExecStart does not quote spaces and double %% and $:\n%s", unit.Content)
	}
}

func TestSystemdUnitPassesAnalyzeWhenAvailable(t *testing.T) {
	analyze, err := exec.LookPath("systemd-analyze")
	if err != nil {
		t.Skip("systemd-analyze not available")
	}
	p := params(t, "linux")
	unit, _ := Render(p)
	f := filepath.Join(t.TempDir(), "reviewd.service")
	if err := os.WriteFile(f, []byte(unit.Content), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(analyze, "--user", "verify", f).CombinedOutput(); err != nil {
		t.Errorf("systemd-analyze verify: %v\n%s", err, out)
	}
}

func TestRenderRefusesUnsafeInput(t *testing.T) {
	good := params(t, "linux")
	for name, mutate := range map[string]func(*Params){
		"relative binary":   func(p *Params) { p.Binary = "reviewd" },
		"relative config":   func(p *Params) { p.Config = "config.toml" },
		"missing binary":    func(p *Params) { p.Binary = "/nonexistent/reviewd" },
		"unsupported os":    func(p *Params) { p.GOOS = "windows" },
		"newline in config": func(p *Params) { p.Config = "/a\n[Service]\nExecStart=/bin/evil" },
		"empty path":        func(p *Params) { p.Path = "" },
	} {
		t.Run(name, func(t *testing.T) {
			p := good
			mutate(&p)
			if _, err := Render(p); err == nil {
				t.Error("Render() succeeded, want a refusal")
			}
		})
	}
}

// recorder is a Runner that records commands and fails on demand.
type recorder struct {
	calls []string
	fail  map[string]error
}

func (r *recorder) Run(_ context.Context, name string, args ...string) (string, error) {
	call := name + " " + strings.Join(args, " ")
	r.calls = append(r.calls, call)
	for prefix, err := range r.fail {
		if strings.HasPrefix(call, prefix) {
			return "boom output", err
		}
	}
	return "", nil
}

func TestInstallWritesTheUnitAndStartsItOnMac(t *testing.T) {
	p := params(t, "darwin")
	r := &recorder{}
	var out bytes.Buffer
	if err := Install(context.Background(), p, r, &out, false); err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	unitPath := filepath.Join(p.Home, "Library", "LaunchAgents", "dev.reviewd.plist")
	info, err := os.Stat(unitPath)
	if err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("unit file: %v, %v", info, err)
	}
	want := []string{
		"launchctl bootout gui/501/dev.reviewd",
		"launchctl bootstrap gui/501 " + unitPath,
	}
	if strings.Join(r.calls, "|") != strings.Join(want, "|") {
		t.Errorf("commands = %v, want %v", r.calls, want)
	}
	if !strings.Contains(out.String(), "token_file") {
		t.Errorf("output does not tell the user how to give the service a token:\n%s", out.String())
	}
}

func TestInstallOnLinuxEnablesAndStartsAndMentionsLinger(t *testing.T) {
	p := params(t, "linux")
	r := &recorder{}
	var out bytes.Buffer
	if err := Install(context.Background(), p, r, &out, false); err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	want := []string{"systemctl --user daemon-reload", "systemctl --user enable --now reviewd.service"}
	if strings.Join(r.calls, "|") != strings.Join(want, "|") {
		t.Errorf("commands = %v, want %v", r.calls, want)
	}
	if !strings.Contains(out.String(), "enable-linger") {
		t.Errorf("output does not mention loginctl enable-linger for headless hosts:\n%s", out.String())
	}
}

func TestDryRunPrintsEverythingAndChangesNothing(t *testing.T) {
	p := params(t, "linux")
	r := &recorder{}
	var out bytes.Buffer
	if err := Install(context.Background(), p, r, &out, true); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) != 0 {
		t.Errorf("dry run ran %v", r.calls)
	}
	if _, err := os.Stat(filepath.Join(p.Home, ".config")); err == nil {
		t.Error("dry run created files")
	}
	for _, want := range []string{"ExecStart=", "systemctl --user enable --now reviewd.service", ".config/systemd/user/reviewd.service"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("dry run output missing %q:\n%s", want, out.String())
		}
	}
}

func TestMacBootoutFailureIsIgnoredButBootstrapFailureIsNot(t *testing.T) {
	p := params(t, "darwin")
	r := &recorder{fail: map[string]error{"launchctl bootout": errors.New("not loaded")}}
	if err := Install(context.Background(), p, r, &bytes.Buffer{}, false); err != nil {
		t.Errorf("a first install has nothing to boot out, but Install() error = %v", err)
	}
	r = &recorder{fail: map[string]error{"launchctl bootstrap": errors.New("exit 5")}}
	err := Install(context.Background(), p, r, &bytes.Buffer{}, false)
	if err == nil || !strings.Contains(err.Error(), "boom output") {
		t.Errorf("Install() error = %v, want the launchctl output shown", err)
	}
}

func TestLinuxSystemctlFailureIsAnError(t *testing.T) {
	p := params(t, "linux")
	r := &recorder{fail: map[string]error{"systemctl --user enable": errors.New("exit 1")}}
	if err := Install(context.Background(), p, r, &bytes.Buffer{}, false); err == nil {
		t.Error("Install() succeeded although enable failed")
	}
}

func TestUninstallStopsAndRemovesTheUnit(t *testing.T) {
	for _, tc := range []struct {
		goos string
		want []string
	}{
		{"darwin", []string{"launchctl bootout gui/501/dev.reviewd"}},
		{"linux", []string{"systemctl --user disable --now reviewd.service", "systemctl --user daemon-reload"}},
	} {
		t.Run(tc.goos, func(t *testing.T) {
			p := params(t, tc.goos)
			unit, _ := Render(p)
			if err := os.MkdirAll(filepath.Dir(unit.Path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(unit.Path, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			r := &recorder{}
			if err := Uninstall(context.Background(), p, r, &bytes.Buffer{}, false); err != nil {
				t.Fatalf("Uninstall() error = %v", err)
			}
			if _, err := os.Stat(unit.Path); !os.IsNotExist(err) {
				t.Errorf("unit file still exists: %v", err)
			}
			if strings.Join(r.calls, "|") != strings.Join(tc.want, "|") {
				t.Errorf("commands = %v, want %v", r.calls, tc.want)
			}
			// Running it again, with nothing installed, must still succeed.
			if err := Uninstall(context.Background(), p, &recorder{fail: map[string]error{"": errors.New("not loaded")}}, &bytes.Buffer{}, false); err != nil {
				t.Errorf("second Uninstall() error = %v, want it idempotent", err)
			}
		})
	}
}

func TestToolPathListsToolDirectoriesFirstWithoutDuplicates(t *testing.T) {
	look := func(n string) (string, error) {
		switch n {
		case "git":
			return "/usr/bin/git", nil
		case "rg":
			return "/opt/homebrew/bin/rg", nil
		case "muse":
			return "/Users/u/.local/bin/muse", nil
		}
		return "", errors.New("not found")
	}
	got := ToolPath(look, []string{"git", "rg", "muse", "absent"})
	want := "/usr/bin:/opt/homebrew/bin:/Users/u/.local/bin:/bin"
	if got != want {
		t.Errorf("ToolPath() = %q, want %q", got, want)
	}
}

func TestSystemdEscapesOnlyWhatEachKeyExpands(t *testing.T) {
	p := params(t, "linux")
	p.StateDir = "/home/u/50%/s$tate"
	p.Path = "/opt/a$b:/usr/bin:/bin"
	unit, err := Render(p)
	if err != nil {
		t.Fatal(err)
	}
	// % is a specifier in every key; $ is a variable only in ExecStart.
	if !strings.Contains(unit.Content, "WorkingDirectory=/home/u/50%%/s$tate\n") {
		t.Errorf("WorkingDirectory escapes $, which systemd does not expand there, so the path would be wrong:\n%s", unit.Content)
	}
	if !strings.Contains(unit.Content, `Environment="PATH=/opt/a$b:/usr/bin:/bin"`) {
		t.Errorf("Environment escapes $, which systemd does not expand there:\n%s", unit.Content)
	}
}
