package main

import (
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	// A token request is bounded by mcpRefreshTimeout, so an older lock file
	// belongs to a process that died.
	mcpRefreshTimeout = 30 * time.Second
	mcpLockStale      = 2 * mcpRefreshTimeout
)

var mcpFileMu sync.Mutex

// lockUserMCP serialises every read-modify-write of the user's mcp.json, and
// with it the token refresh, across managers and processes. A rotating refresh
// token that is sent twice makes the provider revoke the whole sign-in.
func lockUserMCP() (func(), error) {
	mcpFileMu.Lock()
	path := defaultUserMCPPath() + ".lock"
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		mcpFileMu.Unlock()
		return nil, err
	}
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_ = f.Close()
			return func() {
				_ = os.Remove(path)
				mcpFileMu.Unlock()
			}, nil
		}
		info, statErr := os.Stat(path)
		if statErr == nil && time.Since(info.ModTime()) > mcpLockStale {
			_ = os.Remove(path)
			continue
		}
		// Windows reports a lock that is being removed as access denied.
		if !os.IsExist(err) && statErr != nil {
			mcpFileMu.Unlock()
			return nil, err
		}
		time.Sleep(50 * time.Millisecond)
	}
}
