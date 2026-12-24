package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The overview looks back a selectable number of hours. Older chats and
// agents drop out on their own, so the list stays short.
const overviewDefaultHours = 48

var overviewHoursOptions = map[int]bool{1: true, 6: true, 12: true, 24: true, 48: true}

func parseOverviewHours(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return overviewDefaultHours, nil
	}
	hours, err := strconv.Atoi(raw)
	if err != nil || !overviewHoursOptions[hours] {
		return 0, fmt.Errorf("hours must be 1, 6, 12, 24, or 48")
	}
	return hours, nil
}

type overviewThread struct {
	ID            string    `json:"id"`
	Title         string    `json:"title"`
	WorkspaceID   string    `json:"workspace_id"`
	WorkspaceName string    `json:"workspace_name"`
	UpdatedAt     time.Time `json:"updated_at"`
	Running       bool      `json:"running,omitempty"`
	NeedsYou      bool      `json:"needs_you,omitempty"`
	ApprovalTool  string    `json:"approval_tool,omitempty"`
}

type overviewAgent struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	RecipeName    string    `json:"recipe_name,omitempty"`
	WorkspaceID   string    `json:"workspace_id"`
	WorkspaceName string    `json:"workspace_name"`
	UpdatedAt     time.Time `json:"updated_at"`
	Phase         string    `json:"phase"`
	Waiting       string    `json:"waiting,omitempty"`
	Call          bool      `json:"call,omitempty"`
	NeedsYou      bool      `json:"needs_you,omitempty"`
	ApprovalTool  string    `json:"approval_tool,omitempty"`
	Attached      bool      `json:"attached,omitempty"`
}

func lastActivity(updated time.Time, sessionPath string) time.Time {
	if st, err := os.Stat(sessionPath); err == nil {
		if mod := st.ModTime().UTC(); mod.After(updated) {
			return mod
		}
	}
	return updated
}

func (h *Host) handleOverview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	hours, err := parseOverviewHours(r.URL.Query().Get("hours"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(h.buildOverview(r.Context(), time.Now(), hours))
}

// buildOverview gathers every open workspace's recent threads and every
// recent agent, with live run state and pending approvals.
func (h *Host) buildOverview(ctx context.Context, now time.Time, hours int) map[string]any {
	cutoff := now.Add(-time.Duration(hours) * time.Hour)
	list, err := listWorkspaces()
	if err != nil {
		list = nil
	}
	wsNames := map[string]string{}
	for _, ws := range list {
		wsNames[ws.ID] = ws.Name
	}

	approvals := h.listApprovals(ctx)
	threadApproval := map[string]string{}
	agentApproval := map[string]string{}
	for _, a := range approvals {
		switch a.Kind {
		case "workspace":
			if a.Ref != "" && a.ThreadID != "" {
				threadApproval[a.Ref+"/"+a.ThreadID] = a.Tool
			}
		case "agent":
			if a.Ref != "" {
				agentApproval[a.Ref] = a.Tool
			}
		}
	}

	h.mu.Lock()
	wsWorkers := map[string]*hostWorker{}
	agentWorkers := map[string]*hostWorker{}
	attached := ""
	if strings.HasPrefix(h.attached, "agent:") {
		attached = strings.TrimPrefix(h.attached, "agent:")
	}
	for key, wk := range h.workers {
		if strings.HasPrefix(key, "ws:") {
			wsWorkers[strings.TrimPrefix(key, "ws:")] = wk
		} else if strings.HasPrefix(key, "agent:") {
			agentWorkers[strings.TrimPrefix(key, "agent:")] = wk
		}
	}
	h.mu.Unlock()
	callCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	wsPulse := h.workersPulse(callCtx, wsWorkers)
	agentPulse := h.workersPulse(callCtx, agentWorkers)

	recipeName := map[string]string{}
	scopes := append([]WorkspaceMeta{}, list...)
	seenWs := map[string]bool{}
	for _, ws := range scopes {
		seenWs[ws.ID] = true
		if recipes, err := scopeFor(ws.ID).listRecipes(); err == nil {
			for _, rec := range recipes {
				recipeName[rec.ID] = rec.Name
			}
		}
	}
	if !seenWs[""] {
		if recipes, err := scopeFor("").listRecipes(); err == nil {
			for _, rec := range recipes {
				recipeName[rec.ID] = rec.Name
			}
		}
	}

	threads := []overviewThread{}
	for _, ws := range list {
		items, err := listThreads(ws.ID)
		if err != nil {
			continue
		}
		pulse := wsPulse[ws.ID]
		running := map[string]bool{}
		for _, id := range pulse.RunningThreads {
			running[id] = true
		}
		name := ws.Name
		if name == "" {
			name = ws.ID
		}
		for _, th := range items {
			updated := lastActivity(th.UpdatedAt, threadSessionPath(ws.ID, th.ID))
			run := running[th.ID]
			tool := threadApproval[ws.ID+"/"+th.ID]
			if updated.Before(cutoff) && !run && tool == "" {
				continue
			}
			threads = append(threads, overviewThread{
				ID:            th.ID,
				Title:         th.Title,
				WorkspaceID:   ws.ID,
				WorkspaceName: name,
				UpdatedAt:     updated,
				Running:       run,
				NeedsYou:      tool != "",
				ApprovalTool:  tool,
			})
		}
	}

	instances, err := listAgentInstances()
	if err != nil {
		instances = nil
	}
	agents := []overviewAgent{}
	for _, m := range instances {
		updated := lastActivity(m.UpdatedAt, agentInstanceSessionPath(m.ID))
		pulse := agentPulse[m.ID]
		phase, waiting := agentBoardPhase(m, pulse.Busy, now)
		tool := agentApproval[m.ID]
		active := pulse.Busy || pulse.Call || phase == "waiting"
		if updated.Before(cutoff) && !active && tool == "" {
			continue
		}
		wsID := strings.TrimSpace(m.CurrentWorkspace)
		wsName := wsNames[wsID]
		if wsName == "" {
			wsName = wsID
		}
		agents = append(agents, overviewAgent{
			ID:            m.ID,
			Name:          m.Name,
			RecipeName:    recipeName[m.RecipeID],
			WorkspaceID:   wsID,
			WorkspaceName: wsName,
			UpdatedAt:     updated,
			Phase:         phase,
			Waiting:       waiting,
			Call:          pulse.Call,
			NeedsYou:      tool != "",
			ApprovalTool:  tool,
			Attached:      m.ID == attached,
		})
	}
	sort.SliceStable(threads, func(i, j int) bool { return threads[i].UpdatedAt.After(threads[j].UpdatedAt) })
	sort.SliceStable(agents, func(i, j int) bool { return agents[i].UpdatedAt.After(agents[j].UpdatedAt) })
	return map[string]any{
		"hours":   hours,
		"threads": threads,
		"agents":  agents,
	}
}
