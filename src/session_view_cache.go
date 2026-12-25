package main

import (
	"encoding/json"
	"sync"
	"sync/atomic"
)

type sessionViewCacheKey struct {
	path  string
	limit int
}

type sessionViewCacheEntry struct {
	rev          uint64
	total        int
	msgs         []sessionMessage
	lines        []string
	chapters     []sessionChapter
	timings      []json.RawMessage
	workingState string
}

var (
	sessionViewCacheMu  sync.Mutex
	sessionViewCache    = map[sessionViewCacheKey]sessionViewCacheEntry{}
	sessionViewRevision atomic.Uint64
)

const sessionViewCacheMax = 64

func bumpSessionViewRevision() { sessionViewRevision.Add(1) }

func cachedSessionView(path string, limit int, build func() sessionViewCacheEntry) sessionViewCacheEntry {
	key := sessionViewCacheKey{path: path, limit: limit}
	rev := sessionViewRevision.Load()
	sessionViewCacheMu.Lock()
	if entry, ok := sessionViewCache[key]; ok && entry.rev == rev {
		sessionViewCacheMu.Unlock()
		return entry
	}
	sessionViewCacheMu.Unlock()
	entry := build()
	entry.rev = rev
	sessionViewCacheMu.Lock()
	if sessionViewRevision.Load() == rev {
		if len(sessionViewCache) >= sessionViewCacheMax {
			for old := range sessionViewCache {
				delete(sessionViewCache, old)
				break
			}
		}
		sessionViewCache[key] = entry
	}
	sessionViewCacheMu.Unlock()
	return entry
}
