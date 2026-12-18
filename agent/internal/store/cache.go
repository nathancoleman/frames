package store

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Cache keeps rendered, screen-sized JPEGs keyed by photo ID and size, evicting the least
// recently used past a byte cap.
type Cache struct {
	dir string
	max int64

	mu      sync.Mutex
	entries map[string]*cacheEntry
	total   int64
	clock   int64
}

type cacheEntry struct {
	size int64
	used int64 // logical access counter; mtime is the persistent copy
}

var safeID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// CacheKey names a photo at a size. Photo IDs from the server are checked so they can't
// escape the directory.
func CacheKey(photoID string, w, h int) (string, error) {
	if !safeID.MatchString(photoID) {
		return "", fmt.Errorf("unsafe photo id %q", photoID)
	}
	return fmt.Sprintf("%s_%dx%d.jpg", photoID, w, h), nil
}

// PhotoKey is CacheKey for a photo fetched with a fit: "fill" keeps CacheKey's name, "contain"
// (the whole photo, smaller than w×h) gets its own.
func PhotoKey(photoID string, w, h int, fit string) (string, error) {
	k, err := CacheKey(photoID, w, h)
	if err != nil || fit != "contain" {
		return k, err
	}
	return strings.TrimSuffix(k, ".jpg") + "_contain.jpg", nil
}

func OpenCache(dir string, maxBytes int64) (*Cache, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	c := &Cache{dir: dir, max: maxBytes, entries: map[string]*cacheEntry{}}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	type found struct {
		name string
		size int64
		mod  time.Time
	}
	var list []found
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".jpg") {
			if strings.HasSuffix(e.Name(), ".tmp") {
				os.Remove(filepath.Join(dir, e.Name()))
			}
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		list = append(list, found{e.Name(), info.Size(), info.ModTime()})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].mod.Before(list[j].mod) })
	for _, f := range list {
		c.clock++
		c.entries[f.name] = &cacheEntry{size: f.size, used: c.clock}
		c.total += f.size
	}
	c.mu.Lock()
	c.evictLocked("")
	c.mu.Unlock()
	return c, nil
}

// Get returns the cached file's bytes and marks it used.
func (c *Cache) Get(key string) ([]byte, bool) {
	c.mu.Lock()
	e, ok := c.entries[key]
	if ok {
		c.clock++
		e.used = c.clock
	}
	c.mu.Unlock()
	if !ok {
		return nil, false
	}
	b, err := os.ReadFile(filepath.Join(c.dir, key))
	if err != nil {
		c.mu.Lock()
		if e, ok := c.entries[key]; ok {
			c.total -= e.size
			delete(c.entries, key)
		}
		c.mu.Unlock()
		return nil, false
	}
	now := time.Now()
	os.Chtimes(filepath.Join(c.dir, key), now, now)
	return b, true
}

func (c *Cache) Has(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.entries[key]
	return ok
}

// Put stores b under key and evicts old entries to stay under the cap.
func (c *Cache) Put(key string, b []byte) error {
	if err := WriteAtomic(filepath.Join(c.dir, key), b, 0o600); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, ok := c.entries[key]; ok {
		c.total -= old.size
	}
	c.clock++
	c.entries[key] = &cacheEntry{size: int64(len(b)), used: c.clock}
	c.total += int64(len(b))
	c.evictLocked(key)
	return nil
}

func (c *Cache) evictLocked(keep string) {
	for c.total > c.max && len(c.entries) > 0 {
		oldest, oldestUse := "", int64(-1)
		for k, e := range c.entries {
			if k == keep {
				continue
			}
			if oldestUse < 0 || e.used < oldestUse {
				oldest, oldestUse = k, e.used
			}
		}
		if oldest == "" {
			return
		}
		os.Remove(filepath.Join(c.dir, oldest))
		c.total -= c.entries[oldest].size
		delete(c.entries, oldest)
	}
}

// Wipe removes every cached photo (the frame was removed from its household).
func (c *Cache) Wipe() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.entries {
		os.Remove(filepath.Join(c.dir, k))
	}
	c.entries = map[string]*cacheEntry{}
	c.total = 0
	return nil
}

func (c *Cache) Total() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.total
}

func (c *Cache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}
