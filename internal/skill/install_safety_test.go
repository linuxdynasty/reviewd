package skill

import (
	"bytes"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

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

// installed returns a skills directory with a clean install in it.
func installed(t *testing.T) string {
	t.Helper()
	skills := t.TempDir()
	if err := Install(Options{SkillsDir: skills}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	return skills
}

func TestASymlinkedReferencesDirectoryIsNeverWrittenThrough(t *testing.T) {
	for _, force := range []bool{false, true} {
		skills := installed(t)
		refs := filepath.Join(skills, Name, "references")
		if err := os.RemoveAll(refs); err != nil {
			t.Fatal(err)
		}
		elsewhere := t.TempDir()
		mine := filepath.Join(elsewhere, "severity.md")
		if err := os.WriteFile(mine, []byte("# mine\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(elsewhere, refs); err != nil {
			t.Fatal(err)
		}
		err := Install(Options{SkillsDir: skills, Force: force}, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Errorf("force=%v: Install() error = %v, want a refusal naming the symlink", force, err)
		}
		if b, _ := os.ReadFile(mine); string(b) != "# mine\n" {
			t.Errorf("force=%v: a file outside the skill was overwritten through the link: %q", force, b)
		}
		if entries, _ := os.ReadDir(elsewhere); len(entries) != 1 {
			t.Errorf("force=%v: files were written into the linked directory: %v", force, entries)
		}
	}
}

func TestASymlinkAtAShippedFileIsRefusedWithAndWithoutForce(t *testing.T) {
	for _, force := range []bool{false, true} {
		skills := installed(t)
		target := filepath.Join(skills, Name, "references", "severity.md")
		keep := filepath.Join(t.TempDir(), "mine.md")
		if err := os.WriteFile(keep, []byte("mine"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(target); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(keep, target); err != nil {
			t.Fatal(err)
		}
		if err := Install(Options{SkillsDir: skills, Force: force}, &bytes.Buffer{}); err == nil {
			t.Errorf("force=%v: Install() replaced a symlink at a shipped path", force)
		}
		if fi, err := os.Lstat(target); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Errorf("force=%v: the link was replaced: %v", force, err)
		}
		if b, _ := os.ReadFile(keep); string(b) != "mine" {
			t.Errorf("force=%v: the link's target was written through", force)
		}
	}
}

// countRenames makes renameFile count its calls for the rest of the test. A
// refusal that is found up front makes none.
func countRenames(t *testing.T) *int {
	t.Helper()
	real, n := renameFile, new(int)
	renameFile = func(from, to string) error { *n++; return real(from, to) }
	t.Cleanup(func() { renameFile = real })
	return n
}

// snapshot returns every regular file under dir by relative path.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out, err := readTree(dir)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// readTree is snapshot without the test: it returns what it could not read.
func readTree(dir string) (map[string]string, error) {
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		out[rel] = string(b)
		return err
	})
	return out, err
}

// markOld puts generated content older than what ships into an installed file,
// so a later rewrite shows even when it writes the shipped content.
func markOld(t *testing.T, skills string) {
	t.Helper()
	path := filepath.Join(skills, Name, "references", "verdict.md")
	if err := os.WriteFile(path, []byte(Marker+"\nold verdict\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// changedPaths names the paths that were added, removed or rewritten.
func changedPaths(before, after map[string]string) []string {
	var out []string
	for path, content := range before {
		if got, ok := after[path]; !ok || got != content {
			out = append(out, path)
		}
	}
	for path := range after {
		if _, ok := before[path]; !ok {
			out = append(out, path)
		}
	}
	slices.Sort(out)
	return out
}

// A partial tree would let a before-and-after comparison pass on files it never
// saw, so every read failure has to be returned.
func TestReadTreeReturnsWhatItCannotRead(t *testing.T) {
	tree := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "sub", "f"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	got, err := readTree(tree(t))
	if want := filepath.Join("sub", "f"); err != nil || len(got) != 1 || got[want] != "x" {
		t.Errorf("readTree() = %v, %v; want only %s holding x", got, err, want)
	}
	if _, err := readTree(filepath.Join(t.TempDir(), "gone")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("readTree(missing directory) error = %v, want not exist", err)
	}
	for _, locked := range []string{"sub", filepath.Join("sub", "f")} {
		t.Run("unreadable "+locked, func(t *testing.T) {
			if os.Geteuid() == 0 {
				t.Skip("root ignores permissions")
			}
			dir := tree(t)
			path := filepath.Join(dir, locked)
			if err := os.Chmod(path, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(path, 0o755) })
			if _, err := readTree(dir); !errors.Is(err, fs.ErrPermission) {
				t.Errorf("readTree() error = %v, want permission denied", err)
			}
		})
	}
}

func TestAFailureThatCanBeSeenUpFrontChangesNothing(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	t.Run("agents directory not writable", func(t *testing.T) {
		skills, agents := t.TempDir(), t.TempDir()
		if err := os.Chmod(agents, 0o555); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chmod(agents, 0o755) }()
		if err := Install(Options{SkillsDir: skills, AgentsDir: agents}, &bytes.Buffer{}); err == nil {
			t.Fatal("Install() succeeded into an unwritable agents directory")
		}
		if _, err := os.Stat(filepath.Join(skills, Name)); err == nil {
			t.Error("the skill was installed although the agent could not be")
		}
	})
	t.Run("agent path is a directory", func(t *testing.T) {
		skills, agents := installed(t), t.TempDir()
		markOld(t, skills)
		before := snapshot(t, filepath.Join(skills, Name))
		if err := os.Mkdir(filepath.Join(agents, AgentName+".md"), 0o755); err != nil {
			t.Fatal(err)
		}
		renames := countRenames(t)
		if err := Install(Options{SkillsDir: skills, AgentsDir: agents, Force: true}, &bytes.Buffer{}); err == nil {
			t.Fatal("Install() succeeded with a directory where the agent file goes")
		}
		if *renames != 0 {
			t.Errorf("%d renames happened before the agent path was found unusable", *renames)
		}
		after := snapshot(t, filepath.Join(skills, Name))
		if !maps.Equal(before, after) {
			t.Errorf("the previous install changed: %q added, removed or rewritten", changedPaths(before, after))
		}
	})
	t.Run("a directory where a shipped file goes", func(t *testing.T) {
		for _, force := range []bool{false, true} {
			skills := installed(t)
			target := filepath.Join(skills, Name, "references", "severity.md")
			if err := os.Remove(target); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(target, 0o755); err != nil {
				t.Fatal(err)
			}
			markOld(t, skills)
			before := snapshot(t, filepath.Join(skills, Name))
			renames := countRenames(t)
			err := Install(Options{SkillsDir: skills, Force: force}, &bytes.Buffer{})
			if err == nil || !strings.Contains(err.Error(), "is a directory") {
				t.Errorf("force=%v: Install() error = %v, want a refusal saying a directory is in the way", force, err)
			}
			if *renames != 0 {
				t.Errorf("force=%v: %d renames happened before the directory was found", force, *renames)
			}
			if after := snapshot(t, filepath.Join(skills, Name)); !maps.Equal(before, after) {
				t.Errorf("force=%v: the previous install changed: %q added, removed or rewritten", force, changedPaths(before, after))
			}
		}
	})
	t.Run("references is a regular file", func(t *testing.T) {
		skills := installed(t)
		refs := filepath.Join(skills, Name, "references")
		if err := os.RemoveAll(refs); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(refs, []byte("user file"), 0o644); err != nil {
			t.Fatal(err)
		}
		skillMD := filepath.Join(skills, Name, "SKILL.md")
		if err := os.WriteFile(skillMD, []byte(Marker+"\nold index\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		renames := countRenames(t)
		if err := Install(Options{SkillsDir: skills, Force: true}, &bytes.Buffer{}); err == nil {
			t.Fatal("Install() succeeded with a file where a directory goes")
		}
		if *renames != 0 {
			t.Errorf("%d renames happened before the blocking file was found", *renames)
		}
		if b, _ := os.ReadFile(skillMD); !strings.Contains(string(b), "old index") {
			t.Error("SKILL.md was replaced before the failure was found, leaving a new index over missing references")
		}
		if b, _ := os.ReadFile(refs); string(b) != "user file" {
			t.Error("the user's file was changed")
		}
	})
}

func TestTheIndexIsRenamedLastSoAFailureKeepsTheOldOne(t *testing.T) {
	skills := installed(t)
	skillMD := filepath.Join(skills, Name, "SKILL.md")
	if err := os.WriteFile(skillMD, []byte(Marker+"\nold index\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	real := renameFile
	defer func() { renameFile = real }()
	renameFile = func(from, to string) error {
		if filepath.Base(to) != "SKILL.md" {
			return errors.New("injected rename failure")
		}
		return real(from, to)
	}
	if err := Install(Options{SkillsDir: skills}, &bytes.Buffer{}); err == nil {
		t.Fatal("the injected failure was not reported")
	}
	if b, _ := os.ReadFile(skillMD); !strings.Contains(string(b), "old index") {
		t.Error("SKILL.md was renamed before the references, so a failure leaves a new index over old references")
	}
}
