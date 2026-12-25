package main

import (
	"encoding/json"
	"fmt"
	"testing"
)

func TestSessionMessagesWithTotalKeepsTailAndCountsAll(t *testing.T) {
	history := make([]json.RawMessage, 0, 5)
	for i := 1; i <= 5; i++ {
		raw, _ := json.Marshal(map[string]any{"role": "user", "content": fmt.Sprintf("m%d", i)})
		history = append(history, raw)
	}
	total, msgs := sessionMessagesWithTotal(history, 2)
	if total != 5 || len(msgs) != 2 || msgs[0].Text != "m4" || msgs[1].Text != "m5" {
		t.Fatalf("total=%d msgs=%#v", total, msgs)
	}
}

func TestSessionViewCacheInvalidatesOnRevisionBump(t *testing.T) {
	path := "/tmp/session-view-cache-test-" + t.Name()
	builds := 0
	build := func() sessionViewCacheEntry {
		builds++
		return sessionViewCacheEntry{total: builds}
	}
	if entry := cachedSessionView(path, 10, build); entry.total != 1 || builds != 1 {
		t.Fatalf("entry=%#v builds=%d", entry, builds)
	}
	if entry := cachedSessionView(path, 10, build); entry.total != 1 || builds != 1 {
		t.Fatalf("cache miss: entry=%#v builds=%d", entry, builds)
	}
	bumpSessionViewRevision()
	if entry := cachedSessionView(path, 10, build); entry.total != 2 || builds != 2 {
		t.Fatalf("stale cache: entry=%#v builds=%d", entry, builds)
	}
}
