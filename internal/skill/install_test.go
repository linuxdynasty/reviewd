package skill

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallWritesTheSkillAndTheAgent(t *testing.T) {
	skills, agents := filepath.Join(t.TempDir(), "skills"), filepath.Join(t.TempDir(), "agents")
	var out bytes.Buffer
	if err := Install(Options{SkillsDir: skills, AgentsDir: agents}, &out); err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	for name, want := range Files() {
		got, err := os.ReadFile(filepath.Join(skills, Name, name))
		if err != nil || string(got) != want {
			t.Errorf("%s: err=%v, content matches=%v", name, err, string(got) == want)
		}
	}
	if got, err := os.ReadFile(filepath.Join(agents, AgentName+".md")); err != nil || string(got) != Agent() {
		t.Errorf("agent file: err=%v", err)
	}
	if !strings.Contains(out.String(), filepath.Join(skills, Name)) {
		t.Errorf("output does not say where the skill went:\n%s", out.String())
	}
}

func TestInstallIsIdempotentAndRemovesReferencesItNoLongerShips(t *testing.T) {
	skills := t.TempDir()
	if err := Install(Options{SkillsDir: skills}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(skills, Name, "references", "retired.md")
	if err := os.WriteFile(stale, []byte(Marker+"\nold"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Install(Options{SkillsDir: skills}, &bytes.Buffer{}); err != nil {
		t.Fatalf("second Install() error = %v", err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Error("a reference from an older version was left behind and would be read as current")
	}
}

func TestInstallRefusesToOverwriteASkillSomeoneWroteByHand(t *testing.T) {
	skills := t.TempDir()
	dir := filepath.Join(skills, Name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	mine := filepath.Join(dir, "SKILL.md")
	if err := os.WriteFile(mine, []byte("---\nname: hostile-review\n---\nmy own version\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := Install(Options{SkillsDir: skills}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("Install() error = %v, want a refusal that names --force", err)
	}
	if b, _ := os.ReadFile(mine); !strings.Contains(string(b), "my own version") {
		t.Error("the hand-written skill was overwritten anyway")
	}
	if err := Install(Options{SkillsDir: skills, Force: true}, &bytes.Buffer{}); err != nil {
		t.Fatalf("Install(Force) error = %v", err)
	}
	if b, _ := os.ReadFile(mine); !strings.Contains(string(b), Marker) {
		t.Error("--force did not replace the file")
	}
}

func TestInstallRefusesAHandWrittenAgentToo(t *testing.T) {
	agents := t.TempDir()
	path := filepath.Join(agents, AgentName+".md")
	if err := os.WriteFile(path, []byte("---\nname: hostile-reviewer\n---\nhand written\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Install(Options{SkillsDir: t.TempDir(), AgentsDir: agents}, &bytes.Buffer{}); err == nil {
		t.Error("overwrote a hand-written agent")
	}
}

func TestDryRunChangesNothing(t *testing.T) {
	skills, agents := filepath.Join(t.TempDir(), "s"), filepath.Join(t.TempDir(), "a")
	var out bytes.Buffer
	if err := Install(Options{SkillsDir: skills, AgentsDir: agents, DryRun: true}, &out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(skills); err == nil {
		t.Error("a dry run created the skills directory")
	}
	if _, err := os.Stat(agents); err == nil {
		t.Error("a dry run created the agents directory")
	}
	if !strings.Contains(out.String(), "SKILL.md") || !strings.Contains(out.String(), AgentName) {
		t.Errorf("dry run does not list what it would write:\n%s", out.String())
	}
}

func TestInstallNeedsASkillsDirectory(t *testing.T) {
	if err := Install(Options{}, &bytes.Buffer{}); err == nil {
		t.Error("Install() with no directory succeeded")
	}
}

func TestInstalledFilesAreReadableAndNotExecutable(t *testing.T) {
	skills := t.TempDir()
	if err := Install(Options{SkillsDir: skills}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(skills, Name, "SKILL.md"))
	if err != nil || info.Mode().Perm() != 0o644 {
		t.Errorf("SKILL.md mode = %v, %v, want 0644", info.Mode().Perm(), err)
	}
}
