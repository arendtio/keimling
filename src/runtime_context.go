package main

import (
	"strings"
)

type runtimeContextSeen struct {
	cred string
	jobs string
}

func (a *Agent) runtimeContextKey() string {
	if a == nil {
		return "main"
	}
	if key := strings.TrimSpace(a.Cfg.ThreadID); key != "" {
		return key
	}
	return "main"
}

// rememberRuntimeSeen records the vault/job snapshot that the model has seen,
// so a later model round only announces a real change.
func (a *Agent) rememberRuntimeSeen(cred, jobs string) {
	key := a.runtimeContextKey()
	a.runtimeSeenMu.Lock()
	if a.runtimeSeen == nil {
		a.runtimeSeen = map[string]runtimeContextSeen{}
	}
	a.runtimeSeen[key] = runtimeContextSeen{cred: cred, jobs: jobs}
	a.runtimeSeenMu.Unlock()
}

// runtimeSnapshot is the once-per-turn developer context. It is appended to
// the transcript before a new user message instead of being re-sent after every
// tool result.
func (a *Agent) runtimeSnapshot() string {
	if a == nil {
		return ""
	}
	cred := strings.TrimSpace(credentialStatusPrompt(a.Credentials))
	mcp := strings.TrimSpace(a.mcpStatusNotice())
	jobs := strings.TrimSpace(a.runningJobsNotice())
	a.rememberRuntimeSeen(cred, jobs)
	clock := strings.TrimSpace(a.timePrompt())
	var parts []string
	if cred != "" {
		parts = append(parts, cred)
	}
	if clock != "" {
		parts = append(parts, clock)
	}
	if jobs != "" {
		parts = append(parts, jobs)
	}
	if mcp != "" {
		parts = append(parts, mcp)
	}
	if len(parts) == 0 {
		return ""
	}
	return "Runtime context at this point:\n" + strings.Join(parts, "\n\n")
}

// runtimeChangeNotice reports vault, MCP and background-job changes since the
// last snapshot or change notice. Unchanged state is not repeated.
func (a *Agent) runtimeChangeNotice() string {
	if a == nil {
		return ""
	}
	cred := strings.TrimSpace(credentialStatusPrompt(a.Credentials))
	jobs := strings.TrimSpace(a.runningJobsNotice())
	key := a.runtimeContextKey()
	a.runtimeSeenMu.Lock()
	if a.runtimeSeen == nil {
		a.runtimeSeen = map[string]runtimeContextSeen{}
	}
	prev, had := a.runtimeSeen[key]
	a.runtimeSeen[key] = runtimeContextSeen{cred: cred, jobs: jobs}
	a.runtimeSeenMu.Unlock()

	var parts []string
	if had {
		if prev.cred != cred {
			if cred == "" {
				parts = append(parts, "Credential status is no longer available.")
			} else {
				parts = append(parts, "Credential status changed: "+cred)
			}
		}
		if prev.jobs != jobs {
			if jobs == "" {
				parts = append(parts, "Background exec jobs: none still running.")
			} else {
				parts = append(parts, jobs)
			}
		}
	}
	if mcp := strings.TrimSpace(a.mcpStatusNotice()); mcp != "" {
		parts = append(parts, mcp)
	}
	if len(parts) == 0 {
		return ""
	}
	return "Runtime context changed:\n" + strings.Join(parts, "\n\n")
}

// addRuntimeSnapshot appends the turn snapshot immediately before a new user
// message. It is append-only, so earlier snapshots remain part of the cached
// transcript prefix.
func (a *Agent) addRuntimeSnapshot() error {
	if a == nil {
		return nil
	}
	text := a.runtimeSnapshot()
	if text == "" {
		return nil
	}
	return a.add(map[string]string{"role": "developer", "content": text})
}

// injectRuntimeChangeNotice appends a developer notice only when vault, MCP or
// background-job state changed since the last model round.
func (a *Agent) injectRuntimeChangeNotice() error {
	if a == nil {
		return nil
	}
	text := a.runtimeChangeNotice()
	if text == "" {
		return nil
	}
	return a.add(map[string]string{"role": "developer", "content": text})
}
