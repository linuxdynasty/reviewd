package skill

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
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

func TestInstallNeverDeletesFilesItDidNotGenerate(t *testing.T) {
	t.Run("a directory with user files and no SKILL.md", func(t *testing.T) {
		skills := t.TempDir()
		dir := filepath.Join(skills, Name)
		mine := filepath.Join(dir, "notes", "mine.md")
		if err := os.MkdirAll(filepath.Dir(mine), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(mine, []byte("my notes"), 0o644); err != nil {
			t.Fatal(err)
		}
		err := Install(Options{SkillsDir: skills}, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "--force") {
			t.Fatalf("Install() error = %v, want a refusal naming --force", err)
		}
		if _, err := os.Stat(mine); err != nil {
			t.Errorf("a user file in the target was deleted: %v", err)
		}
	})

	t.Run("a user file added beside generated ones survives a reinstall", func(t *testing.T) {
		skills := t.TempDir()
		if err := Install(Options{SkillsDir: skills}, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
		mine := filepath.Join(skills, Name, "references", "my-extra-checks.md")
		if err := os.WriteFile(mine, []byte("# my own checks\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := Install(Options{SkillsDir: skills}, &bytes.Buffer{}); err != nil {
			t.Fatalf("reinstall error = %v", err)
		}
		if b, err := os.ReadFile(mine); err != nil || string(b) != "# my own checks\n" {
			t.Errorf("a file the user added next to the generated ones was deleted or changed: %q, %v", b, err)
		}
	})

	t.Run("a symlinked target is refused, not replaced", func(t *testing.T) {
		skills, elsewhere := t.TempDir(), t.TempDir()
		keep := filepath.Join(elsewhere, "keep.md")
		if err := os.WriteFile(keep, []byte("keep"), 0o644); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(skills, Name)
		if err := os.Symlink(elsewhere, link); err != nil {
			t.Fatal(err)
		}
		if err := Install(Options{SkillsDir: skills}, &bytes.Buffer{}); err == nil {
			t.Error("Install() succeeded through a symlinked target")
		}
		if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Errorf("the user's symlink was replaced: %v", err)
		}
		if _, err := os.Stat(keep); err != nil {
			t.Errorf("the symlink target's contents were touched: %v", err)
		}
	})

	t.Run("a failed write leaves the previous install intact", func(t *testing.T) {
		skills := t.TempDir()
		if err := Install(Options{SkillsDir: skills}, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(filepath.Join(skills, Name, "SKILL.md"))
		if err != nil {
			t.Fatal(err)
		}
		// Make the staging area unwritable so the new install cannot complete.
		if err := os.Chmod(skills, 0o500); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(skills, 0o755)
		if os.Geteuid() == 0 {
			t.Skip("root ignores directory permissions")
		}
		if err := Install(Options{SkillsDir: skills}, &bytes.Buffer{}); err == nil {
			t.Fatal("Install() succeeded in a read-only directory")
		}
		os.Chmod(skills, 0o755)
		after, err := os.ReadFile(filepath.Join(skills, Name, "SKILL.md"))
		if err != nil || string(after) != string(before) {
			t.Errorf("the previous install was damaged by a failed one: %v", err)
		}
	})

	t.Run("references an older version shipped are still removed", func(t *testing.T) {
		skills := t.TempDir()
		if err := Install(Options{SkillsDir: skills}, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
		stale := filepath.Join(skills, Name, "references", "retired.md")
		if err := os.WriteFile(stale, []byte(Marker+"\nold"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := Install(Options{SkillsDir: skills}, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(stale); !os.IsNotExist(err) {
			t.Error("a generated file that is no longer shipped was left behind")
		}
	})
}

func TestModesDoNotDependOnTheCallersUmask(t *testing.T) {
	for _, umask := range []int{0o077, 0o000} {
		old := syscall.Umask(umask)
		skills, agents := t.TempDir(), t.TempDir()
		err := Install(Options{SkillsDir: skills, AgentsDir: agents}, &bytes.Buffer{})
		syscall.Umask(old)
		if err != nil {
			t.Fatal(err)
		}
		check := func(path string, want os.FileMode) {
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != want {
				t.Errorf("umask %04o: %s mode = %v, want %v", umask, path, info.Mode().Perm(), want)
			}
		}
		check(filepath.Join(skills, Name, "SKILL.md"), 0o644)
		check(filepath.Join(skills, Name, "references", "severity.md"), 0o644)
		check(filepath.Join(agents, AgentName+".md"), 0o644)
		// Directories follow the caller's umask (a restrictive one is respected),
		// but must always be usable by the owner and never writable by others.
		for _, d := range []string{filepath.Join(skills, Name), filepath.Join(skills, Name, "references")} {
			info, err := os.Stat(d)
			if err != nil {
				t.Fatal(err)
			}
			if perm := info.Mode().Perm(); perm&0o700 != 0o700 || perm&0o022 != 0 {
				t.Errorf("umask %04o: directory %s mode = %v, want owner rwx and no group or world write", umask, d, perm)
			}
		}
	}
}

func TestDryRunStillRefusesAHandWrittenSkill(t *testing.T) {
	skills := t.TempDir()
	dir := filepath.Join(skills, Name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Install(Options{SkillsDir: skills, DryRun: true}, &bytes.Buffer{}); err == nil {
		t.Error("a dry run reported it would overwrite a hand-written skill, then a real run refuses: the preview lied")
	}
}

func TestInstallLeavesSiblingSkillsAlone(t *testing.T) {
	skills := t.TempDir()
	other := filepath.Join(skills, "someone-elses-skill", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(other), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("not mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ { // a fresh install and a reinstall
		if err := Install(Options{SkillsDir: skills}, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
	}
	if b, err := os.ReadFile(other); err != nil || string(b) != "not mine" {
		t.Errorf("another skill in the skills directory was touched: %q, %v", b, err)
	}
}

func TestOnlyAWholeMarkerLineMakesAFileGenerated(t *testing.T) {
	skills := t.TempDir()
	dir := filepath.Join(skills, Name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// A hand-written skill that merely quotes the marker, for example in notes
	// about how the generated one works, is still hand-written.
	quoting := "---\nname: hostile-review\n---\nMy notes: the generated copy begins with `" + Marker + "` and I keep my own.\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(quoting), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Install(Options{SkillsDir: skills}, &bytes.Buffer{}); err == nil {
		t.Error("a file that only quotes the marker was treated as generated and overwritten")
	}
}

func TestTheMarkerMakesSenseInAUserLevelInstall(t *testing.T) {
	if strings.Contains(Marker, "internal/") {
		t.Errorf("the marker points at repository paths that mean nothing outside the reviewd source tree: %s", Marker)
	}
	if !strings.Contains(Marker, "reviewd install-skill") {
		t.Errorf("the marker does not say how to regenerate the file: %s", Marker)
	}
}

func TestAnInstallMadeWithAnEarlierMarkerIsStillUpgradedInPlace(t *testing.T) {
	skills := t.TempDir()
	dir := filepath.Join(skills, Name)
	if err := os.MkdirAll(filepath.Join(dir, "references"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := "---\nname: hostile-review\ndescription: x\n---\n\n" + legacyMarkers[0] + "\n\nold body\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(dir, "references", "retired.md")
	if err := os.WriteFile(stale, []byte(legacyMarkers[0]+"\nold"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Install(Options{SkillsDir: skills}, &bytes.Buffer{}); err != nil {
		t.Fatalf("upgrading an earlier install error = %v: a user who installed before the marker changed would be locked out", err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "SKILL.md")); !HasMarker(string(b)) || strings.Contains(string(b), "old body") {
		t.Error("the earlier install was not replaced")
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Error("a file generated under the earlier marker and no longer shipped was left behind")
	}
}

func TestInstallDoesNotOverwriteAUserFileThatSitsWhereAGeneratedOneGoes(t *testing.T) {
	skills := t.TempDir()
	if err := Install(Options{SkillsDir: skills}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	// The user replaces a reference with their own version, no marker.
	mine := filepath.Join(skills, Name, "references", "severity.md")
	if err := os.WriteFile(mine, []byte("# my own severity rules\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := Install(Options{SkillsDir: skills}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "--force") || !strings.Contains(err.Error(), "severity.md") {
		t.Fatalf("Install() error = %v, want a refusal naming the file and --force", err)
	}
	if b, _ := os.ReadFile(mine); string(b) != "# my own severity rules\n" {
		t.Errorf("the user's file was overwritten without --force: %q", b)
	}
	if err := Install(Options{SkillsDir: skills, Force: true}, &bytes.Buffer{}); err != nil {
		t.Fatalf("Install(Force) error = %v", err)
	}
	if b, _ := os.ReadFile(mine); !HasMarker(string(b)) {
		t.Error("--force did not replace the file it ships")
	}
}

func TestInstallLeavesNoStagingDirectoryBehind(t *testing.T) {
	skills := t.TempDir()
	if err := Install(Options{SkillsDir: skills}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(skills)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			t.Errorf("staging debris left in the skills directory: %s", e.Name())
		}
	}
}

func TestASymlinkedAgentFileIsRefusedLikeASymlinkedSkillDirectory(t *testing.T) {
	skills, agents, elsewhere := t.TempDir(), t.TempDir(), t.TempDir()
	keep := filepath.Join(elsewhere, "mine.md")
	if err := os.WriteFile(keep, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(agents, AgentName+".md")
	if err := os.Symlink(keep, link); err != nil {
		t.Fatal(err)
	}
	if err := Install(Options{SkillsDir: skills, AgentsDir: agents}, &bytes.Buffer{}); err == nil {
		t.Error("Install() replaced a symlinked agent file")
	}
	if err := Install(Options{SkillsDir: skills, AgentsDir: agents, Force: true}, &bytes.Buffer{}); err == nil {
		t.Error("--force replaced a symlinked agent file: a link is the user's, not a generated file")
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the user's symlink was replaced: %v", err)
	}
	if b, _ := os.ReadFile(keep); string(b) != "mine" {
		t.Error("the symlink's target was written through")
	}
}
