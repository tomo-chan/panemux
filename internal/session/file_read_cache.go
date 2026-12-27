package session

import (
	"fmt"
	"os"
	"sync"
)

type fileFingerprint string

type fileReadCacheEntry struct {
	cwd         string
	fingerprint fileFingerprint
}

type fileReadCacheStore struct {
	entries map[string]fileReadCacheEntry
	mu      sync.Mutex
}

var fileReadCache = fileReadCacheStore{
	entries: make(map[string]fileReadCacheEntry),
}

var statFileFn = os.Stat

func resetFileReadCache() {
	fileReadCache.reset()
}

func cachedFileCWD(
	cacheKey string,
	fingerprint fileFingerprint,
	load func() (string, error),
) (string, error) {
	entry, ok := fileReadCache.load(cacheKey)
	if ok && entry.fingerprint == fingerprint {
		return entry.cwd, nil
	}

	cwd, err := load()
	if err != nil {
		return "", err
	}

	fileReadCache.store(cacheKey, fileReadCacheEntry{
		cwd:         cwd,
		fingerprint: fingerprint,
	})

	return cwd, nil
}

func localFileFingerprint(path string) (fileFingerprint, error) {
	info, err := statFileFn(path)
	if err != nil {
		return "", err
	}
	return fileFingerprint(fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixNano())), nil
}

func (c *fileReadCacheStore) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.entries = make(map[string]fileReadCacheEntry)
}

func (c *fileReadCacheStore) load(cacheKey string) (fileReadCacheEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	entry, ok := c.entries[cacheKey]
	return entry, ok
}

func (c *fileReadCacheStore) store(cacheKey string, entry fileReadCacheEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.entries[cacheKey] = entry
}
