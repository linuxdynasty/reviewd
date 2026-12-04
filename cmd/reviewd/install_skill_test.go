package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallSkillDefaultsToTheUsersClaudeDirectories(t *testing.T) {
	home := t.TempDir()
	r := runCmd(t, testEnv{home: home}, "install-skill")
	if r.code != 0 {
		t.Fatalf("install-skill: %+v", r)
	}
	for _, p := range []string{
		filepath.Join(home, ".claude", "skills", "hostile-review", "SKILL.md"),
		filepath.Join(home, ".claude", "skills", "hostile-review", "references", "severity.md"),
		filepath.Join(home, ".claude", "agents", "hostile-reviewer.md"),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("missing %s: %v", p, err)
		}
	}
	if !strings.Contains(r.out, "hostile-review") {
		t.Errorf("output does not name what was installed: %q", r.out)
	}
}

func TestInstallSkillRepoWritesTheAgentsLayout(t *testing.T) {
	home, repo := t.TempDir(), t.TempDir()
	if r := runCmd(t, testEnv{home: home}, "install-skill", "--repo", repo); r.code != 0 {
		t.Fatalf("install-skill --repo: %+v", r)
	}
	for _, p := range []string{
		filepath.Join(repo, ".agents", "skills", "hostile-review", "SKILL.md"),
		filepath.Join(repo, ".agents", "agents", "hostile-reviewer.md"),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("missing %s: %v", p, err)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".claude")); err == nil {
		t.Error("--repo also wrote into the home directory")
	}
}

func TestInstallSkillFlagsAndRefusals(t *testing.T) {
	home := t.TempDir()
	e := testEnv{home: home}
	if r := runCmd(t, e, "install-skill", "--repo", "/x", "--skills-dir", "/y"); r.code != 2 {
		t.Errorf("--repo with --skills-dir: %+v, want a usage error", r)
	}
	if r := runCmd(t, e, "install-skill", "--repo", "/x", "--agents-dir", "/y"); r.code != 2 {
		t.Errorf("--repo with --agents-dir: %+v, want a usage error", r)
	}
	if r := runCmd(t, e, "install-skill", "--no-agent", "--dry-run"); r.code != 0 || !strings.Contains(r.out, "Would install") || strings.Contains(r.out, "agent to") {
		t.Errorf("--no-agent --dry-run: %+v", r)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude")); err == nil {
		t.Error("a dry run created files")
	}
	dir := filepath.Join(home, ".claude", "skills", "hostile-review")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("hand written"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := runCmd(t, e, "install-skill"); r.code != 1 || !strings.Contains(r.err, "--force") {
		t.Errorf("install over a hand-written skill: %+v, want exit 1 naming --force", r)
	}
	if r := runCmd(t, e, "install-skill", "--force"); r.code != 0 {
		t.Errorf("--force: %+v", r)
	}
}

func TestInstallSkillWithoutAHomeDirectoryIsAUsageErrorNotAWriteIntoTheCurrentDirectory(t *testing.T) {
	cwd := t.TempDir()
	old, _ := os.Getwd()
	if err := os.Chdir(cwd); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(old) }()
	r := runCmd(t, testEnv{home: ""}, "install-skill")
	if r.code != 2 || !strings.Contains(r.err, "home directory") {
		t.Errorf("install-skill with no home: %+v, want exit 2 naming the home directory", r)
	}
	if _, err := os.Stat(filepath.Join(cwd, ".claude")); err == nil {
		t.Error("it wrote a .claude tree into the current directory")
	}
	// The agent directory also defaults to the home directory, so an explicit
	// skills directory alone is not enough unless the agent is skipped.
	if r := runCmd(t, testEnv{home: ""}, "install-skill", "--skills-dir", filepath.Join(t.TempDir(), "s")); r.code != 2 || !strings.Contains(r.err, "agents") {
		t.Errorf("install-skill --skills-dir only, no home: %+v, want exit 2 about the agents directory", r)
	}
	// Explicit directories need no home.
	dir := t.TempDir()
	if r := runCmd(t, testEnv{home: ""}, "install-skill", "--skills-dir", filepath.Join(dir, "s"), "--no-agent"); r.code != 0 {
		t.Errorf("explicit --skills-dir without a home: %+v", r)
	}
}

func TestInstallSkillRepoMustBeAnExistingDirectory(t *testing.T) {
	home := t.TempDir()
	missing := filepath.Join(home, "typo-repo")
	if r := runCmd(t, testEnv{home: home}, "install-skill", "--repo", missing); r.code != 2 || !strings.Contains(r.err, "--repo") {
		t.Errorf("--repo of a missing directory: %+v, want exit 2", r)
	}
	if _, err := os.Stat(missing); err == nil {
		t.Error("a typo in --repo created a directory tree")
	}
	file := filepath.Join(home, "afile")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if r := runCmd(t, testEnv{home: home}, "install-skill", "--repo", file); r.code != 2 {
		t.Errorf("--repo of a file: %+v, want exit 2", r)
	}
}

func TestInstallSkillExpandsTildeInDirectoryFlags(t *testing.T) {
	home := t.TempDir()
	if r := runCmd(t, testEnv{home: home}, "install-skill", "--skills-dir", "~/my-skills", "--no-agent"); r.code != 0 {
		t.Fatalf("install-skill --skills-dir ~/my-skills: %+v", r)
	}
	if _, err := os.Stat(filepath.Join(home, "my-skills", "hostile-review", "SKILL.md")); err != nil {
		t.Errorf("~ was not expanded to the home directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join("~")); err == nil {
		os.RemoveAll("~")
		t.Error("a literal directory named ~ was created in the current directory")
	}
}

func TestAStrayWordCannotSilentlyTurnADryRunIntoARealInstall(t *testing.T) {
	// Flag parsing stops at the first non-flag word, so a typo before --dry-run
	// used to leave --dry-run unread and install for real.
	home := t.TempDir()
	r := runCmd(t, testEnv{home: home}, "install-skill", "oops", "--dry-run")
	if r.code != 2 || !strings.Contains(r.err, "oops") {
		t.Errorf("a stray argument: %+v, want exit 2 naming it", r)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude")); err == nil {
		t.Error("it installed for real despite the --dry-run that followed")
	}
}

func TestEveryCommandRejectsStrayArguments(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, goodConfig(home))
	for _, cmd := range []string{"validate", "status", "once", "daemon", "migrate-ledger", "install-service", "uninstall-service", "install-skill", "recurrences"} {
		r := runCmd(t, testEnv{home: home}, cmd, "stray")
		if r.code != 2 || !strings.Contains(r.err, "stray") {
			t.Errorf("%s with a stray argument: %+v, want exit 2 naming it", cmd, r)
		}
	}
}

func TestRepoConflictWithSkillsDirIsRejectedOnItsOwn(t *testing.T) {
	// With an existing repo directory the only thing wrong is the flag
	// combination, so a pass here cannot come from a missing-directory error.
	home, repo := t.TempDir(), t.TempDir()
	for _, extra := range [][]string{{"--skills-dir", filepath.Join(home, "s")}, {"--agents-dir", filepath.Join(home, "a")}} {
		args := append([]string{"install-skill", "--repo", repo}, extra...)
		r := runCmd(t, testEnv{home: home}, args...)
		if r.code != 2 || !strings.Contains(r.err, "not both") {
			t.Errorf("%v: %+v, want the flag-conflict error", extra, r)
		}
	}
}

func TestAFlagThatTakesAValueCannotSwallowTheNextFlag(t *testing.T) {
	// Go's flag package hands a value flag whatever comes next, so
	// `--skills-dir --dry-run` used to install into a directory named
	// "--dry-run" and write the agent for real.
	home := t.TempDir()
	for _, args := range [][]string{
		{"install-skill", "--skills-dir", "--dry-run"},
		{"install-skill", "--agents-dir", "--no-agent", "--dry-run"},
		{"install-skill", "--repo", "--dry-run"},
	} {
		r := runCmd(t, testEnv{home: home}, args...)
		if r.code != 2 || !strings.Contains(r.err, "--") {
			t.Errorf("%v: %+v, want exit 2 naming the swallowed flag", args, r)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".claude")); err == nil {
		t.Error("something was installed although every form was a usage error")
	}
}

func TestAnEmptyFlagValueIsAUsageErrorNotNotGiven(t *testing.T) {
	// A blank shell variable (--repo "$R") must not widen a repo install to a
	// machine-wide one, or a single-repo review to every configured target.
	home := t.TempDir()
	writeConfig(t, home, goodConfig(home))
	for _, args := range [][]string{
		{"install-skill", "--repo", ""},
		{"install-skill", "--skills-dir", ""},
		{"install-skill", "--agents-dir", ""},
		{"once", "--repo", ""},
		{"once", "--org", ""},
		{"once", "--engine", ""},
		{"validate", "--config", ""},
	} {
		r := runCmd(t, testEnv{home: home}, args...)
		if r.code != 2 || !strings.Contains(r.err, "empty") {
			t.Errorf("%v: %+v, want exit 2 saying the value is empty", args, r)
		}
	}
}
