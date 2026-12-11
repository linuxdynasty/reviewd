package workspace

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

var retireSeq atomic.Uint64

func randomRetireSuffix() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%x-%x", time.Now().UnixNano(), retireSeq.Add(1))
	}
	return hex.EncodeToString(b[:])
}

func (c *Checkout) acquireGoMod(modDir string) bool {
	var toDelete string
	c.m.goModMu.Lock()
	if !isDir(modDir) {
		c.m.goModMu.Unlock()
		return false
	}
	if c.goModDir == modDir {
		delete(c.m.goModRetired, modDir)
		c.m.goModMu.Unlock()
		return true
	}
	if c.m.goModRefs == nil {
		c.m.goModRefs = map[string]int{}
	}
	if c.goModDir != "" {
		toDelete = c.m.releaseGoModRefLocked(c.goModDir)
	}
	delete(c.m.goModRetired, modDir)
	c.m.goModRefs[modDir]++
	c.goModDir = modDir
	c.m.goModMu.Unlock()
	if toDelete != "" {
		_ = c.m.remove(toDelete)
	}
	return true
}

func (c *Checkout) releaseGoMod() {
	c.m.goModMu.Lock()
	dir := c.goModDir
	c.goModDir = ""
	toDelete := c.m.releaseGoModRefLocked(dir)
	c.m.goModMu.Unlock()
	if toDelete != "" {
		_ = c.m.remove(toDelete)
	}
}

func (m *Manager) acquireGoModRef(modDir string) bool {
	m.goModMu.Lock()
	defer m.goModMu.Unlock()
	if !isDir(modDir) {
		return false
	}
	if m.goModRefs == nil {
		m.goModRefs = map[string]int{}
	}
	delete(m.goModRetired, modDir)
	m.goModRefs[modDir]++
	return true
}

func (m *Manager) releaseGoModRef(modDir string) {
	m.goModMu.Lock()
	toDelete := m.releaseGoModRefLocked(modDir)
	m.goModMu.Unlock()
	if toDelete != "" {
		_ = m.remove(toDelete)
	}
}

func (m *Manager) releaseGoModRefLocked(dir string) string {
	if dir == "" {
		return ""
	}
	m.goModRefs[dir]--
	if m.goModRefs[dir] > 0 {
		return ""
	}
	delete(m.goModRefs, dir)
	if _, retired := m.goModRetired[dir]; !retired {
		return ""
	}
	return m.stageGoModRemovalLocked(dir)
}

// stageGoModRemovalLocked renames a retired GOMODCACHE snapshot to a unique
// gomod-tmp-retire-* path while m.goModMu is held so isDir(dir) turns false
// atomically before m.remove runs outside the lock.
func (m *Manager) stageGoModRemovalLocked(dir string) string {
	delete(m.goModRetired, dir)
	dst := filepath.Join(filepath.Dir(dir), "gomod-tmp-retire-"+randomRetireSuffix())
	err := os.Rename(dir, dst)
	if err == nil {
		return dst
	}
	if os.IsNotExist(err) {
		return ""
	}
	// If rename fails for another reason, remove synchronously under goModMu so
	// no concurrent warm-up or acquireGoMod can race with removal of dir.
	_ = m.remove(dir)
	return ""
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
		} else if staged := m.stageGoModRemovalLocked(full); staged != "" {
			toDelete = append(toDelete, staged)
		}
	}
	m.goModMu.Unlock()
	for _, p := range toDelete {
		_ = m.remove(p)
	}
}

// defaultMaxGoBuildBytes caps one repository's shared build cache. Go drops
// entries unused for five days but never limits the size, so a busy
// repository otherwise grows without bound.
const defaultMaxGoBuildBytes int64 = 15 << 30

// capGoBuildCache removes the build cache at dir once it is over the cap, so
// the warm that follows rebuilds it from the current base. The caller holds
// the repository's Go cache write lock.
func (m *Manager) capGoBuildCache(repo, dir string) {
	limit := m.maxGoBuildBytes
	if limit <= 0 {
		limit = defaultMaxGoBuildBytes
	}
	var size int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			size += info.Size()
		}
		return nil
	})
	if size <= limit {
		return
	}
	m.log().Info("Go build cache over its cap; rebuilding it", "repo", repo, "bytes", size, "cap_bytes", limit)
	if err := m.remove(dir); err != nil {
		m.log().Warn("oversized Go build cache could not be removed", "repo", repo, "error", m.safe(err))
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
