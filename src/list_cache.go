package main

import (
	"sync"
	"sync/atomic"
)

var agentListRevision atomic.Uint64

func bumpAgentListRevision() { agentListRevision.Add(1) }

var threadListRevision atomic.Uint64

func bumpThreadListRevision() { threadListRevision.Add(1) }

var workspaceListRevision atomic.Uint64

func bumpWorkspaceListRevision() { workspaceListRevision.Add(1) }

type agentListCacheEntry struct {
	rev   uint64
	items []AgentInstanceMeta
}

var (
	agentListCacheMu sync.Mutex
	agentListCache   = map[string]agentListCacheEntry{}
)

func cachedAgentList(load func() ([]AgentInstanceMeta, error)) ([]AgentInstanceMeta, error) {
	key := agentInstancesRoot()
	rev := agentListRevision.Load()
	agentListCacheMu.Lock()
	if entry, ok := agentListCache[key]; ok && entry.rev == rev {
		out := append([]AgentInstanceMeta(nil), entry.items...)
		agentListCacheMu.Unlock()
		return out, nil
	}
	agentListCacheMu.Unlock()
	items, err := load()
	if err != nil {
		return nil, err
	}
	agentListCacheMu.Lock()
	if agentListRevision.Load() == rev {
		agentListCache[key] = agentListCacheEntry{rev: rev, items: append([]AgentInstanceMeta(nil), items...)}
	}
	agentListCacheMu.Unlock()
	return items, nil
}

type threadListCacheEntry struct {
	rev   uint64
	items []ThreadMeta
}

var (
	threadListCacheMu sync.Mutex
	threadListCache   = map[string]threadListCacheEntry{}
)

func cachedThreadList(workspaceID string, load func() ([]ThreadMeta, error)) ([]ThreadMeta, error) {
	key := workspaceThreadsDir(workspaceID)
	rev := threadListRevision.Load()
	threadListCacheMu.Lock()
	if entry, ok := threadListCache[key]; ok && entry.rev == rev {
		out := append([]ThreadMeta(nil), entry.items...)
		threadListCacheMu.Unlock()
		return out, nil
	}
	threadListCacheMu.Unlock()
	items, err := load()
	if err != nil {
		return nil, err
	}
	threadListCacheMu.Lock()
	if threadListRevision.Load() == rev {
		threadListCache[key] = threadListCacheEntry{rev: rev, items: append([]ThreadMeta(nil), items...)}
	}
	threadListCacheMu.Unlock()
	return items, nil
}

type workspaceListCacheEntry struct {
	rev   uint64
	items []WorkspaceMeta
}

var (
	workspaceListCacheMu sync.Mutex
	workspaceListCache   = map[string]workspaceListCacheEntry{}
)

func cachedWorkspaceList(load func() ([]WorkspaceMeta, error)) ([]WorkspaceMeta, error) {
	key := workspacesRoot()
	rev := workspaceListRevision.Load()
	workspaceListCacheMu.Lock()
	if entry, ok := workspaceListCache[key]; ok && entry.rev == rev {
		out := append([]WorkspaceMeta(nil), entry.items...)
		workspaceListCacheMu.Unlock()
		return out, nil
	}
	workspaceListCacheMu.Unlock()
	items, err := load()
	if err != nil {
		return nil, err
	}
	workspaceListCacheMu.Lock()
	if workspaceListRevision.Load() == rev {
		workspaceListCache[key] = workspaceListCacheEntry{rev: rev, items: append([]WorkspaceMeta(nil), items...)}
	}
	workspaceListCacheMu.Unlock()
	return items, nil
}
