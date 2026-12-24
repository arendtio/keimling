package main

import (
	"encoding/json"
	"fmt"
	"os"
	"sync"
)

type sessionViewCacheKey struct {
	path  string
	limit int
}

type sessionViewCacheEntry struct {
	stamp        string
	total        int
	msgs         []sessionMessage
	lines        []string
	chapters     []sessionChapter
	timings      []json.RawMessage
	workingState string
}

var (
	sessionViewCacheMu sync.Mutex
	sessionViewCache   = map[sessionViewCacheKey]sessionViewCacheEntry{}
)

const sessionViewCacheMax = 64

func fileFingerprint(path string) string {
	st, err := os.Stat(path)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d:%d", st.ModTime().UnixNano(), st.Size())
}

func sessionViewFingerprint(path string) string {
	return fileFingerprint(path) + "|" +
		fileFingerprint(branchIndexPath(path)) + "|" +
		fileFingerprint(charterPath(path)) + "|" +
		fileFingerprint(indexPath(path))
}

func cachedSessionView(path string, limit int, build func() sessionViewCacheEntry) sessionViewCacheEntry {
	key := sessionViewCacheKey{path: path, limit: limit}
	stamp := sessionViewFingerprint(path)
	sessionViewCacheMu.Lock()
	if entry, ok := sessionViewCache[key]; ok && entry.stamp == stamp {
		sessionViewCacheMu.Unlock()
		return entry
	}
	sessionViewCacheMu.Unlock()
	entry := build()
	entry.stamp = stamp
	sessionViewCacheMu.Lock()
	if len(sessionViewCache) >= sessionViewCacheMax {
		for old := range sessionViewCache {
			delete(sessionViewCache, old)
			break
		}
	}
	sessionViewCache[key] = entry
	sessionViewCacheMu.Unlock()
	return entry
}
