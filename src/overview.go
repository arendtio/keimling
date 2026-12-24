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
	"sync"
	"time"
)

// The overview looks back a selectable number of minutes (1 minute to a week),
// 48 hours by default. Older chats and agents drop out on their own, so the
// list stays short.
const (
	overviewDefaultMinutes = 48 * 60
	overviewMinMinutes     = 1
	overviewMaxMinutes     = 7 * 24 * 60
)

func parseOverviewMinutes(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return overviewDefaultMinutes, nil
	}
	minutes, err := strconv.Atoi(raw)
	if err != nil || minutes < overviewMinMinutes || minutes > overviewMaxMinutes {
		return 0, fmt.Errorf("minutes must be between %d and %d", overviewMinMinutes, overviewMaxMinutes)
	}
	return minutes, nil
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
	minutes, err := parseOverviewMinutes(r.URL.Query().Get("minutes"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(h.buildOverview(r.Context(), time.Now(), minutes))
}

// buildOverview gathers every open workspace's recent threads and every
// recent agent, with live run state and pending approvals. Worker queries and
// the disk scan run at the same time so one does not wait for the other.
func (h *Host) buildOverview(ctx context.Context, now time.Time, minutes int) map[string]any {
	cutoff := now.Add(-time.Duration(minutes) * time.Minute)
	list, err := listWorkspaces()
	if err != nil {
		list = nil
	}
	wsNames := map[string]string{}
	for _, ws := range list {
		wsNames[ws.ID] = ws.Name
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

	type workspaceThreads struct {
		ws    WorkspaceMeta
		items []ThreadMeta
	}
	rawThreads := make([]workspaceThreads, len(list))
	var (
		approvals  []approvalItem
		wsPulse    map[string]workerPulse
		agentPulse map[string]workerPulse
		instances  []AgentInstanceMeta
		wg         sync.WaitGroup
	)
	wg.Add(4)
	go func() { defer wg.Done(); approvals = h.listApprovals(callCtx) }()
	go func() {
		defer wg.Done()
		wsPulse = h.workersPulse(callCtx, wsWorkers)
		agentPulse = h.workersPulse(callCtx, agentWorkers)
	}()
	go func() {
		defer wg.Done()
		for i, ws := range list {
			if items, err := listThreads(ws.ID); err == nil {
				rawThreads[i] = workspaceThreads{ws: ws, items: items}
			}
		}
	}()
	go func() {
		defer wg.Done()
		instances, _ = listAgentInstances()
	}()
	wg.Wait()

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

	threads := []overviewThread{}
	for _, scan := range rawThreads {
		ws := scan.ws
		pulse := wsPulse[ws.ID]
		running := map[string]bool{}
		for _, id := range pulse.RunningThreads {
			running[id] = true
		}
		name := ws.Name
		if name == "" {
			name = ws.ID
		}
		for _, th := range scan.items {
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

	agents := []overviewAgent{}
	recipeIDs := []string{}
	recipeWanted := map[string]bool{}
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
		recipeIDs = append(recipeIDs, m.RecipeID)
		recipeWanted[wsID] = true
	}
	if len(agents) > 0 {
		recipeName := map[string]string{}
		for wsID := range recipeWanted {
			if recipes, err := scopeFor(wsID).listRecipes(); err == nil {
				for _, rec := range recipes {
					recipeName[rec.ID] = rec.Name
				}
			}
		}
		for i := range agents {
			agents[i].RecipeName = recipeName[recipeIDs[i]]
		}
	}

	sort.SliceStable(threads, func(i, j int) bool { return threads[i].UpdatedAt.After(threads[j].UpdatedAt) })
	sort.SliceStable(agents, func(i, j int) bool { return agents[i].UpdatedAt.After(agents[j].UpdatedAt) })
	return map[string]any{
		"minutes": minutes,
		"threads": threads,
		"agents":  agents,
	}
}
