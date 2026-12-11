package workspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type goBlobInfo struct {
	object string
	size   int64
}

// discoverGoModules lists Go module directories at baseSHA and computes the
// 16-hex-character SHA-256 hash of their go.mod, go.sum, go.work, and
// go.work.sum contents directly from git objects.
func (c *Checkout) discoverGoModules(ctx context.Context, baseSHA string) ([]string, string, error) {
	mu := c.m.lock(c.repo)
	mu.Lock()
	defer mu.Unlock()

	if _, err := c.m.run(ctx, c.bare, "cat-file", "-e", baseSHA+"^{commit}"); err != nil {
		if err := c.fetchBase(ctx, baseSHA); err != nil {
			return nil, "", err
		}
	}
	listing, err := c.m.run(ctx, c.bare, "ls-tree", "-r", "-z", "-l", baseSHA)
	if err != nil {
		return nil, "", err
	}

	blobs := map[string]goBlobInfo{}
	var modPaths []string
	for _, entry := range strings.Split(listing, "\x00") {
		if entry == "" {
			continue
		}
		meta, p, ok := strings.Cut(entry, "\t")
		if !ok {
			continue
		}
		f := strings.Fields(meta)
		if len(f) < 4 || f[1] != "blob" || (f[0] != "100644" && f[0] != "100755") {
			continue
		}
		sz, err := strconv.ParseInt(f[3], 10, 64)
		if err != nil {
			continue
		}
		blobs[p] = goBlobInfo{object: f[2], size: sz}
		if (p == "go.mod" || strings.HasSuffix(p, "/go.mod")) && goModPathAllowed(p) {
			modPaths = append(modPaths, p)
		}
	}
	if len(modPaths) == 0 {
		return nil, "", nil
	}
	sort.Slice(modPaths, func(i, j int) bool {
		di, dj := strings.Count(modPaths[i], "/"), strings.Count(modPaths[j], "/")
		if di != dj {
			return di < dj
		}
		return modPaths[i] < modPaths[j]
	})
	if len(modPaths) > maxGoModules {
		modPaths = modPaths[:maxGoModules]
	}

	hashPaths := map[string]struct{}{}
	modDirs := make([]string, 0, len(modPaths))
	for _, mp := range modPaths {
		dir := path.Dir(mp)
		modDirs = append(modDirs, dir)
		hashPaths[mp] = struct{}{}
		sumPath := "go.sum"
		if dir != "." {
			sumPath = dir + "/go.sum"
		}
		if _, ok := blobs[sumPath]; ok {
			hashPaths[sumPath] = struct{}{}
		}
	}
	for _, wf := range []string{"go.work", "go.work.sum"} {
		if _, ok := blobs[wf]; ok {
			hashPaths[wf] = struct{}{}
		}
	}

	sortedFiles := make([]string, 0, len(hashPaths))
	for p := range hashPaths {
		sortedFiles = append(sortedFiles, p)
	}
	sort.Strings(sortedFiles)

	h := sha256.New()
	for _, p := range sortedFiles {
		b := blobs[p]
		if b.size > maxGoModFileBytes {
			return nil, "", fmt.Errorf("workspace: %s exceeds %d bytes", p, maxGoModFileBytes)
		}
		body, err := c.m.run(ctx, c.bare, "cat-file", "blob", b.object)
		if err != nil {
			return nil, "", err
		}
		_, _ = fmt.Fprintf(h, "%s\x00%d\x00%s\x00", p, len(body), body)
	}
	modHash := hex.EncodeToString(h.Sum(nil))[:16]
	return modDirs, modHash, nil
}

func goModPathAllowed(p string) bool {
	dir := path.Dir(p)
	if dir == "." {
		return true
	}
	parts := strings.Split(dir, "/")
	if len(parts) > maxGoModDepth {
		return false
	}
	for _, seg := range parts {
		if seg == "vendor" || seg == "testdata" || seg == "node_modules" || strings.HasPrefix(seg, ".") {
			return false
		}
	}
	return true
}

// goBin returns the go command to run. A version manager's shim on PATH reads
// its settings from HOME, which cache commands replace, so the toolchain
// behind it is resolved under the daemon's own HOME. It is resolved on every
// call, so a toolchain upgrade is followed without restarting the daemon.
func (m *Manager) goBin(ctx context.Context) string {
	if m.Go != "" {
		return m.Go
	}
	rctx, cancel := context.WithTimeout(ctx, goVersionTimeout)
	defer cancel()
	cmd := exec.CommandContext(rctx, "go", "env", "GOROOT")
	// The filesystem root, so no directory-local version file picks the
	// toolchain.
	cmd.Dir = string(filepath.Separator)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LC_ALL=C", "GOTOOLCHAIN=local"}
	out, err := cmd.Output()
	if err != nil {
		m.log().Debug("could not resolve the Go toolchain behind PATH", "error", m.safe(err))
		return "go"
	}
	bin := filepath.Join(strings.TrimSpace(string(out)), "bin", "go")
	if info, err := os.Stat(bin); err != nil || !info.Mode().IsRegular() {
		return "go"
	}
	return bin
}

func (m *Manager) goVersion(ctx context.Context) (string, error) {
	vctx, cancel := context.WithTimeout(ctx, goVersionTimeout)
	defer cancel()
	cmd := exec.CommandContext(vctx, m.goBin(ctx), "env", "GOVERSION")
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.TempDir(),
		"LC_ALL=C",
		"GOTOOLCHAIN=local",
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("go env GOVERSION: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	ver := strings.TrimSpace(stdout.String())
	if ver == "" {
		return "", fmt.Errorf("go env GOVERSION returned empty output")
	}
	return ver, nil
}

func (m *Manager) runGo(ctx context.Context, dir string, env []string, args ...string) error {
	cmd := exec.CommandContext(ctx, m.goBin(ctx), args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > maxGitOutput {
			msg = msg[:maxGitOutput] + "..."
		}
		return fmt.Errorf("go %s: %w: %s", strings.Join(args, " "), err, msg)
	}
	return nil
}

// goWarmEnv returns a strict token-free allowlisted environment for cache warm
// commands. Credentials and verification-disabling Go flags never enter it.
func goWarmEnv(warmDir, modCache, buildCache string) []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + filepath.Join(warmDir, "home"),
		"LC_ALL=C",
		"GOTOOLCHAIN=local",
		"GOMAXPROCS=" + strconv.Itoa(max(2, runtime.NumCPU()/2)),
		"GOPATH=" + filepath.Join(warmDir, "gopath"),
		"GOTMPDIR=" + filepath.Join(warmDir, "gotmp"),
		"TMPDIR=" + filepath.Join(warmDir, "tmp"),
		"GOMODCACHE=" + modCache,
		"GOCACHE=" + buildCache,
	}
	if proxy, ok := os.LookupEnv("GOPROXY"); ok && proxy != "" {
		env = append(env, "GOPROXY="+proxy)
	}
	return env
}

// chmodTreeReadOnly marks regular files 0444 and directories 0555 bottom-up,
// skipping symlinks.
func chmodTreeReadOnly(root string) error {
	var dirs []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			dirs = append(dirs, p)
			return nil
		}
		if d.Type().IsRegular() {
			return os.Chmod(p, 0o444)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := os.Chmod(dirs[i], 0o555); err != nil {
			return err
		}
	}
	return nil
}

var goModHash = regexp.MustCompile(`^[0-9a-f]{16}$`)

func readGoCacheMeta(cacheDir string) (goCacheMeta, bool) {
	b, err := os.ReadFile(filepath.Join(cacheDir, goCacheMetaFile))
	if err != nil {
		return goCacheMeta{}, false
	}
	var meta goCacheMeta
	if err := json.Unmarshal(b, &meta); err != nil {
		return goCacheMeta{}, false
	}
	if !commit.MatchString(meta.BaseSHA) {
		return goCacheMeta{}, false
	}
	if meta.ModHash != "" && !goModHash.MatchString(meta.ModHash) {
		return goCacheMeta{}, false
	}
	return meta, true
}

func writeGoCacheMeta(cacheDir string, meta goCacheMeta) error {
	b, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(cacheDir, "meta.json.tmp-")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, filepath.Join(cacheDir, goCacheMetaFile)); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}
