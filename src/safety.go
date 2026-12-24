package main

import (
	"context"
	"regexp"
	"strings"
	"time"
)

// safetyRiskyCommand matches actions the user should see a short cancelable
// pause before, because they send something or destroy state permanently.
var safetyRiskyCommand = regexp.MustCompile(`(?i)(\brm\s+(-\S+\s+)*\S|\brmdir\b|\btruncate\b|\bshred\b|\bmkfs(\.[\w]+)?\b|\bdd\b|\bwipefs\b|\bgit\s+(reset\s+--hard|clean\s+-[a-z]*f|push\s+--force)|\bdel\b|\bRemove-Item\b)`)

func riskyActionLabel(item Item) (string, bool) {
	switch item.Name {
	case "message_agent":
		return "Sending a message to an agent", true
	case "remove_workspace":
		return "Removing a workspace", true
	case "delete_agent":
		return "Deleting an agent", true
	case "exec":
		var a struct {
			Command string `json:"command"`
		}
		if decodeArgs(item.Arguments, &a) == nil {
			if safetyRiskyCommand.MatchString(scrubCriticalNoise(a.Command)) {
				return "Running a destructive command", true
			}
		}
	}
	if strings.EqualFold(item.Name, "message_agent") {
		return "Sending a message to an agent", true
	}
	return "", false
}

// safetyCountdown shows a visible, cancelable warning before a risky tool
// call. Stopping the run cancels its context and ends the countdown.
func (a *Agent) safetyCountdown(ctx context.Context, item Item) error {
	if a == nil || a.Cfg.SafetyPauseSeconds <= 0 {
		return nil
	}
	label, risky := riskyActionLabel(item)
	if !risky {
		return nil
	}
	secs := a.Cfg.SafetyPauseSeconds
	if secs > 10 {
		secs = 10
	}
	for remaining := secs; remaining > 0; remaining-- {
		a.emitJSON("safety_countdown", map[string]any{
			"tool": item.Name, "label": label, "seconds": remaining,
		})
		select {
		case <-ctx.Done():
			a.emitJSON("safety_countdown", map[string]any{"clear": true})
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	a.emitJSON("safety_countdown", map[string]any{"clear": true})
	return nil
}
