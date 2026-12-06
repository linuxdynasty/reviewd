package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	defaultGoWarmTimeout = 3 * time.Minute
	goVersionTimeout     = 15 * time.Second
	minRaceWarmBudget    = 5 * time.Second
	maxGoModDepth        = 3
	maxGoModules         = 8
	maxGoModFileBytes    = 4 << 20
	goCacheMetaFile      = "meta.json"
)

// GoCache holds the prepared Go caches for one review. ModCache is a shared,
// read-only GOMODCACHE snapshot prepared from the repository's base commit.
// BuildCache is a per-review copy-on-write GOCACHE inside Checkout.ScratchDir.
// Either field is empty when warming was skipped or degraded.
type GoCache struct {
	ModCache   string
	BuildCache string
}

type goCacheMeta struct {
	BaseSHA   string `json:"base_sha"`
	ModHash   string `json:"mod_hash"`
	GoVersion string `json:"go_version"`
	BuildOK   bool   `json:"build_ok"`
}

func (m *Manager) goBin() string {
	if m.Go != "" {
		return m.Go
	}
	return "go"
}

func (m *Manager) goWarmTimeout() time.Duration {
	if m.GoWarmTimeout > 0 {
		return m.GoWarmTimeout
	}
	return defaultGoWarmTimeout
}

func (m *Manager) goCacheDir(repo string) string {
	owner, name, _ := strings.Cut(strings.ToLower(repo), "/")
	return filepath.Join(m.Root, "cache", "go", owner, name)
}

func (m *Manager) goCacheLock(repo string) *sync.RWMutex {
	l, _ := m.goCacheLocks.LoadOrStore(strings.ToLower(repo), &sync.RWMutex{})
	return l.(*sync.RWMutex)
}

// PrepareGoCache warms or attaches per-repository Go caches for baseSHA.
//
// When allowWarm is true (trusted default base branch), it warms a shared
// read-only GOMODCACHE snapshot and an incremental GOCACHE from baseSHA, then
// copy-on-write clones GOCACHE into c.ScratchDir. When allowWarm is false, it
// reuses any existing warm caches on disk without executing go build or go mod
// download. Non-Go repositories return an empty GoCache with zero go
// invocations. Any warm-up failure or timeout degrades gracefully and never
// fails the review.
func (c *Checkout) PrepareGoCache(ctx context.Context, baseSHA string, allowWarm bool) GoCache {
	if !commit.MatchString(baseSHA) {
		return GoCache{}
	}
	cacheDir := c.m.goCacheDir(c.repo)
	if gc, done := c.tryFastGoCache(ctx, cacheDir, baseSHA, allowWarm); done {
		return gc
	}
	if !allowWarm {
		return GoCache{}
	}
	return c.warmGoCache(ctx, cacheDir, baseSHA)
}

func (c *Checkout) tryFastGoCache(ctx context.Context, cacheDir, baseSHA string, allowWarm bool) (GoCache, bool) {
	rw := c.m.goCacheLock(c.repo)
	rw.RLock()
	defer rw.RUnlock()

	meta, ok := readGoCacheMeta(cacheDir)
	if !ok {
		return GoCache{}, !allowWarm
	}
	if !allowWarm {
		cloneBuild := false
		if meta.BuildOK {
			goVer, err := c.m.goVersion(ctx)
			cloneBuild = err == nil && goVer == meta.GoVersion
		}
		return c.attachGoCacheLocked(cacheDir, meta, cloneBuild), true
	}
	goVer, err := c.m.goVersion(ctx)
	if err != nil {
		c.m.log().Warn("go toolchain unavailable; using cold Go cache", "repo", c.repo, "error", c.m.safe(err))
		return GoCache{}, true
	}
	if meta.BaseSHA != baseSHA || meta.GoVersion != goVer {
		return GoCache{}, false
	}
	if meta.BuildOK && meta.ModHash != "" && !isDir(filepath.Join(cacheDir, "gomod-"+meta.ModHash)) {
		return GoCache{}, false
	}
	return c.attachGoCacheLocked(cacheDir, meta, meta.BuildOK), true
}

func (c *Checkout) warmGoCache(ctx context.Context, cacheDir, baseSHA string) GoCache {
	rw := c.m.goCacheLock(c.repo)
	rw.Lock()
	defer rw.Unlock()

	// Discover Go modules from git objects before invoking go so non-Go repos
	// make zero go invocations.
	modDirs, modHash, err := c.discoverGoModules(ctx, baseSHA)
	if err != nil {
		c.m.log().Warn("could not inspect base for Go modules; using cold Go cache", "repo", c.repo, "error", c.m.safe(err))
		return GoCache{}
	}
	if len(modDirs) == 0 {
		return GoCache{}
	}

	goVer, err := c.m.goVersion(ctx)
	if err != nil {
		c.m.log().Warn("go toolchain unavailable; using cold Go cache", "repo", c.repo, "error", c.m.safe(err))
		return GoCache{}
	}

	oldMeta, hasOld := readGoCacheMeta(cacheDir)
	if hasOld && oldMeta.BaseSHA == baseSHA && oldMeta.GoVersion == goVer {
		if !oldMeta.BuildOK || oldMeta.ModHash == "" || isDir(filepath.Join(cacheDir, "gomod-"+oldMeta.ModHash)) {
			return c.attachGoCacheLocked(cacheDir, oldMeta, oldMeta.BuildOK)
		}
	}

	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		c.m.log().Warn("could not create Go cache directory; using cold Go cache", "repo", c.repo, "error", c.m.safe(err))
		return GoCache{}
	}
	wctx, cancel := context.WithTimeout(ctx, c.m.goWarmTimeout())
	defer cancel()

	warmDir, err := os.MkdirTemp(cacheDir, "warm-")
	if err != nil {
		c.m.log().Warn("could not create Go warm staging directory; using cold Go cache", "repo", c.repo, "error", c.m.safe(err))
		return GoCache{}
	}
	warmRepo := filepath.Join(warmDir, "repo")
	worktreeAdded := false
	defer func() {
		if worktreeAdded {
			mu := c.m.lock(c.repo)
			mu.Lock()
			_, _ = c.m.run(context.Background(), c.bare, "worktree", "remove", "--force", warmRepo)
			_, _ = c.m.run(context.Background(), c.bare, "worktree", "prune")
			mu.Unlock()
		}
		_ = c.m.remove(warmDir)
	}()

	for _, sub := range []string{"home", "gopath", "gotmp", "tmp", "dlcache"} {
		if err := os.MkdirAll(filepath.Join(warmDir, sub), 0o700); err != nil {
			c.m.log().Warn("could not prepare Go warm workspace; using cold Go cache", "repo", c.repo, "error", c.m.safe(err))
			return GoCache{}
		}
	}

	// Hold the bare-repo mutex ONLY for git worktree add, never across go commands.
	mu := c.m.lock(c.repo)
	mu.Lock()
	_, err = c.m.run(wctx, c.bare, "worktree", "add", "--detach", "-q", warmRepo, baseSHA)
	mu.Unlock()
	if err != nil {
		c.m.log().Warn("could not check out base for Go cache warming; using cold Go cache", "repo", c.repo, "error", c.m.safe(err))
		return GoCache{}
	}
	worktreeAdded = true

	modDir := filepath.Join(cacheDir, "gomod-"+modHash)
	modReady := isDir(modDir)
	if !modReady {
		modReady = c.warmGoModCache(wctx, cacheDir, warmDir, warmRepo, modDirs, modDir)
	}

	buildCacheDir := filepath.Join(cacheDir, "gocache")
	buildOK := false
	if modReady {
		buildOK = c.warmGoBuildCache(wctx, warmDir, warmRepo, modDirs, modDir, buildCacheDir)
	}

	if ctx.Err() != nil {
		return GoCache{}
	}
	recordedModHash := ""
	switch {
	case modReady:
		recordedModHash = modHash
	case hasOld && oldMeta.ModHash != "" && isDir(filepath.Join(cacheDir, "gomod-"+oldMeta.ModHash)):
		recordedModHash = oldMeta.ModHash
	}
	meta := goCacheMeta{
		BaseSHA:   baseSHA,
		ModHash:   recordedModHash,
		GoVersion: goVer,
		BuildOK:   buildOK,
	}
	if err := writeGoCacheMeta(cacheDir, meta); err != nil {
		c.m.log().Warn("could not record Go cache metadata", "repo", c.repo, "error", c.m.safe(err))
	}
	return c.attachGoCacheLocked(cacheDir, meta, buildOK)
}

func (c *Checkout) warmGoModCache(ctx context.Context, cacheDir, warmDir, warmRepo string, modDirs []string, modDir string) bool {
	modTmp, err := os.MkdirTemp(cacheDir, "gomod-tmp-")
	if err != nil {
		c.m.log().Warn("could not create GOMODCACHE staging dir", "repo", c.repo, "error", c.m.safe(err))
		return false
	}
	renamed := false
	defer func() {
		if !renamed {
			_ = c.m.remove(modTmp)
		}
	}()

	dlCache := filepath.Join(warmDir, "dlcache")
	env := goWarmEnv(warmDir, modTmp, dlCache)
	for _, rel := range modDirs {
		dir := warmRepo
		if rel != "." {
			dir = filepath.Join(warmRepo, filepath.FromSlash(rel))
		}
		if err := c.m.runGo(ctx, dir, env, "mod", "download"); err != nil {
			c.m.log().Warn("go mod download failed during cache warm; degrading", "repo", c.repo, "module", rel, "error", c.m.safe(err))
			return false
		}
	}
	if err := chmodTreeReadOnly(modTmp); err != nil {
		c.m.log().Warn("could not mark GOMODCACHE read-only; degrading", "repo", c.repo, "error", c.m.safe(err))
		return false
	}
	if err := os.Rename(modTmp, modDir); err != nil {
		if isDir(modDir) {
			return true
		}
		c.m.log().Warn("could not install GOMODCACHE snapshot; degrading", "repo", c.repo, "error", c.m.safe(err))
		return false
	}
	renamed = true
	c.m.retireOldGoMods(cacheDir, modDir)
	return true
}

func (c *Checkout) warmGoBuildCache(ctx context.Context, warmDir, warmRepo string, modDirs []string, modDir, buildCacheDir string) bool {
	if err := os.MkdirAll(buildCacheDir, 0o700); err != nil {
		c.m.log().Warn("could not create GOCACHE dir; degrading", "repo", c.repo, "error", c.m.safe(err))
		return false
	}
	env := goWarmEnv(warmDir, modDir, buildCacheDir)
	for _, rel := range modDirs {
		dir := warmRepo
		if rel != "." {
			dir = filepath.Join(warmRepo, filepath.FromSlash(rel))
		}
		if err := c.m.runGo(ctx, dir, env, "build", "./..."); err != nil {
			c.m.log().Warn("go build failed during cache warm; using GOMODCACHE only", "repo", c.repo, "module", rel, "error", c.m.safe(err))
			return false
		}
	}
	// Best-effort race-instrumented build while timeout budget remains.
	for _, rel := range modDirs {
		if ctx.Err() != nil {
			break
		}
		if dl, ok := ctx.Deadline(); ok && time.Until(dl) < minRaceWarmBudget {
			break
		}
		dir := warmRepo
		if rel != "." {
			dir = filepath.Join(warmRepo, filepath.FromSlash(rel))
		}
		if err := c.m.runGo(ctx, dir, env, "build", "-race", "./..."); err != nil {
			c.m.log().Debug("best-effort go build -race failed during cache warm", "repo", c.repo, "module", rel, "error", c.m.safe(err))
			break
		}
	}
	return true
}

func (c *Checkout) attachGoCacheLocked(cacheDir string, meta goCacheMeta, cloneBuild bool) GoCache {
	var out GoCache
	if meta.ModHash != "" {
		modDir := filepath.Join(cacheDir, "gomod-"+meta.ModHash)
		if isDir(modDir) {
			c.acquireGoMod(modDir)
			out.ModCache = modDir
		}
	}
	if cloneBuild {
		srcBuild := filepath.Join(cacheDir, "gocache")
		if isDir(srcBuild) {
			dstBuild := filepath.Join(c.ScratchDir, "gocache")
			if err := cloneDir(srcBuild, dstBuild); err != nil {
				c.m.log().Warn("could not clone warm GOCACHE; falling back to cold build cache", "repo", c.repo, "error", c.m.safe(err))
				_ = removeTree(dstBuild)
			} else {
				out.BuildCache = dstBuild
			}
		}
	}
	return out
}

func (c *Checkout) acquireGoMod(modDir string) {
	c.m.goModMu.Lock()
	defer c.m.goModMu.Unlock()
	if c.goModDir == modDir {
		return
	}
	if c.m.goModRefs == nil {
		c.m.goModRefs = map[string]int{}
	}
	if c.goModDir != "" {
		c.m.goModRefs[c.goModDir]--
	}
	c.m.goModRefs[modDir]++
	c.goModDir = modDir
}

func (c *Checkout) releaseGoMod() {
	var toDelete string
	c.m.goModMu.Lock()
	dir := c.goModDir
	c.goModDir = ""
	if dir != "" {
		c.m.goModRefs[dir]--
		if c.m.goModRefs[dir] <= 0 {
			delete(c.m.goModRefs, dir)
			if _, retired := c.m.goModRetired[dir]; retired {
				delete(c.m.goModRetired, dir)
				toDelete = dir
			}
		}
	}
	c.m.goModMu.Unlock()
	if toDelete != "" {
		_ = c.m.remove(toDelete)
	}
}

func (m *Manager) retireOldGoMods(cacheDir, keepDir string) {
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		return
	}
	var toDelete []string
	m.goModMu.Lock()
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || !strings.HasPrefix(name, "gomod-") || strings.HasPrefix(name, "gomod-tmp-") {
			continue
		}
		full := filepath.Join(cacheDir, name)
		if full == keepDir {
			continue
		}
		if m.goModRefs[full] > 0 {
			if m.goModRetired == nil {
				m.goModRetired = map[string]struct{}{}
			}
			m.goModRetired[full] = struct{}{}
		} else {
			toDelete = append(toDelete, full)
		}
	}
	m.goModMu.Unlock()
	for _, p := range toDelete {
		_ = m.remove(p)
	}
}

func (m *Manager) sweepGoCaches() {
	repoDirs, _ := filepath.Glob(filepath.Join(m.Root, "cache", "go", "*", "*"))
	for _, cacheDir := range repoDirs {
		keepMod := ""
		if meta, ok := readGoCacheMeta(cacheDir); ok && meta.ModHash != "" {
			keepMod = "gomod-" + meta.ModHash
		}
		entries, err := os.ReadDir(cacheDir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := e.Name()
			stale := strings.HasPrefix(name, "warm-") ||
				strings.HasPrefix(name, "gomod-tmp-") ||
				strings.HasPrefix(name, "meta.json.tmp-") ||
				(strings.HasPrefix(name, "gomod-") && name != keepMod)
			if !stale {
				continue
			}
			full := filepath.Join(cacheDir, name)
			if err := m.remove(full); err != nil {
				m.log().Warn("stale Go cache directory could not be removed", "path", full, "error", m.safe(err))
			}
		}
	}
}
