package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

func (h *Host) handleAgentRecipes(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		list, err := scopeFor(h.focusWorkspaceID()).listRecipes()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"recipes": list, "tools": agentToolCatalog(), "groups": agentToolGroups(), "review_prompt_factory": defaultPolicy})
	case http.MethodPost:
		var body struct {
			Name              string           `json:"name"`
			Instructions      string           `json:"instructions"`
			Model             *string          `json:"model"`
			Tools             *[]string        `json:"tools"`
			Peers             *[]string        `json:"peers"`
			Mode              string           `json:"mode"`
			ReviewPrompt      *string          `json:"review_prompt"`
			ReviewPromptReset *bool            `json:"review_prompt_reset"`
			Storage           string           `json:"storage"`
			Tests             []DefinitionTest `json:"tests"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil && err != io.EOF {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		if body.Tools == nil {
			http.Error(w, "tools required: pass the tool names this definition may use (GET returns the catalog); an empty list grants no tools", http.StatusBadRequest)
			return
		}
		scope := scopeFor(h.focusWorkspaceID())
		rec := AgentRecipe{
			Name:         strings.TrimSpace(body.Name),
			Instructions: strings.TrimSpace(body.Instructions),
			Mode:         "auto",
			Storage:      strings.TrimSpace(body.Storage),
		}
		if rec.Name == "" {
			rec.Name = "Agent"
		}
		if rec.Instructions == "" {
			rec.Instructions = defaultAgentInstructions
		}
		if rec.Storage == "" {
			rec.Storage = storageGlobal
		}
		if rec.Storage == storageRepo {
			rec.ID = roleSlug(rec.Name)
			if _, err := readProjectAgentRecipe(scope.root, rec.ID); err == nil {
				http.Error(w, "a definition with this name already exists in .agents", http.StatusConflict)
				return
			}
		}
		if body.Model != nil {
			rec.Model = strings.TrimSpace(*body.Model)
		}
		if body.Tools != nil {
			tools, err := cleanToolNames(*body.Tools)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			rec.Tools = &tools
		}
		if body.Peers != nil {
			peers, err := recipeRefs(scope, *body.Peers)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			rec.Peers = peers
		}
		reset := body.ReviewPromptReset != nil && *body.ReviewPromptReset
		if body.Mode != "" || body.ReviewPrompt != nil || reset {
			mode, err := normalizeAgentMode(body.Mode)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			rec.Mode = mode
			if reset {
				rec.ReviewPrompt = ""
			} else if body.ReviewPrompt != nil {
				stored, err := normalizeReviewPrompt(*body.ReviewPrompt)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				rec.ReviewPrompt = stored
			}
		}
		for _, test := range body.Tests {
			test.LastRuns = nil
			test, err := normalizeDefinitionTest(test)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if test.ID == "" || strings.HasPrefix(test.ID, "draft-") {
				test.ID = newStampedID("deftest")
			}
			rec.Tests = append(rec.Tests, test)
		}
		rec, err := scope.saveRecipe(rec)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rec)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *Host) handleAgentInstances(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		var list []AgentInstanceMeta
		var err error
		if r.URL.Query().Get("all") == "1" {
			list, err = listAgentInstances()
		} else {
			ws := strings.TrimSpace(r.URL.Query().Get("workspace"))
			if ws == "" {
				ws = h.focusWorkspaceID()
			}
			list, err = listAgentInstancesForWorkspace(ws)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		h.mu.Lock()
		workers := map[string]*hostWorker{}
		attached := ""
		if strings.HasPrefix(h.attached, "agent:") {
			attached = strings.TrimPrefix(h.attached, "agent:")
		}
		for key, w := range h.workers {
			if strings.HasPrefix(key, "agent:") {
				workers[strings.TrimPrefix(key, "agent:")] = w
			}
		}
		h.mu.Unlock()
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		pulseBy := h.workersPulse(ctx, workers)
		recipeName := map[string]string{}
		if recipes, err := scopeFor(h.focusWorkspaceID()).listRecipes(); err == nil {
			for _, recipe := range recipes {
				recipeName[recipe.ID] = recipe.Name
			}
		}
		now := time.Now()
		out := make([]map[string]any, 0, len(list))
		for _, m := range list {
			pulse := pulseBy[m.ID]
			busy := pulse.Busy
			phase, wait := agentBoardPhase(m, busy, now)
			out = append(out, map[string]any{
				"id":                m.ID,
				"recipe_id":         m.RecipeID,
				"recipe_name":       recipeName[m.RecipeID],
				"name":              m.Name,
				"workspaces":        m.Workspaces,
				"tools":             m.Tools,
				"current_workspace": m.CurrentWorkspace,
				"status":            m.Status,
				"busy":              busy,
				"running":           busy, // alias: green only while executing
				"call":              pulse.Call,
				"phase":             phase,
				"waiting":           wait,
				"attached":          m.ID == attached,
				"updated_at":        m.UpdatedAt,
			})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"instances": out, "attached": attached})
	case http.MethodPost:
		var body struct {
			RecipeID         string   `json:"recipe_id"`
			Name             string   `json:"name"`
			Path             string   `json:"path"`
			WorkspaceID      string   `json:"workspace_id"`
			SpawnerID        string   `json:"spawner_id"`
			Peers            []string `json:"peers"`
			SpendLimitUSD    string   `json:"spend_limit_usd"`
			SpendLimitTokens string   `json:"spend_limit_tokens"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		wsID := strings.TrimSpace(body.WorkspaceID)
		if wsID == "" {
			wsID = h.focusWorkspaceID()
		}
		if wsID == "" {
			http.Error(w, "workspace_id required", http.StatusBadRequest)
			return
		}
		recipeID := strings.TrimSpace(body.RecipeID)
		if recipeID == "" {
			http.Error(w, "recipe_id (definition) required", http.StatusBadRequest)
			return
		}
		recipe, err := scopeFor(wsID).loadRecipe(recipeID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		inst, err := createAgentInstanceForPath(recipe, wsID, body.Path, body.Name, body.SpawnerID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		inst, err = finalizeSpawnSpend(inst, body.SpendLimitUSD, body.SpendLimitTokens)
		if err != nil {
			_ = deleteAgentInstance(inst.ID)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		// The spawning agent and the new instance reach each other. A contact
		// that cannot be written fails the spawn; the instance is not left
		// behind unable to answer.
		if err := linkSpawnedInstances(body.SpawnerID, []AgentInstanceMeta{inst}); err != nil {
			rollbackSpawn([]AgentInstanceMeta{inst})
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		// Definition contacts and the peers named for this spawn join the
		// spawner link. A missing contact fails the spawn instead of leaving an
		// instance that cannot reach the agents it was started with.
		if err := applySpawnContacts(inst, body.Peers); err != nil {
			rollbackSpawn([]AgentInstanceMeta{inst})
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		h.mu.Lock()
		h.focusWorkspace = wsID
		h.mu.Unlock()
		// A spawn does not move the client's view: the user keeps the chat they
		// are in, and the new instance appears in the sidebar. Its worker starts
		// when a queued task, a watch, or a message needs it.
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "instance": inst, "attached": false})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *Host) handleAgentAttach(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil || strings.TrimSpace(body.ID) == "" {
		http.Error(w, "id required", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if err := h.AttachAgent(ctx, strings.TrimSpace(body.ID)); err != nil {
		writeAttachErr(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "id": body.ID, "attached": true})
}

func (h *Host) handleAgentStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil || strings.TrimSpace(body.ID) == "" {
		http.Error(w, "id required", http.StatusBadRequest)
		return
	}
	id := strings.TrimSpace(body.ID)
	_ = setAgentWakesHeld(id, true)
	wkr, ok := h.liveAgentWorker(id)
	if !ok {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "id": id, "running": false})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	res, err := h.callWorker(ctx, wkr, http.MethodPost, "/api/stop", "")
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<16))
	running := res.StatusCode/100 == 2
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "id": id, "running": running})
}

func (h *Host) handleAgentReset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil || strings.TrimSpace(body.ID) == "" {
		http.Error(w, "id required", http.StatusBadRequest)
		return
	}
	id := strings.TrimSpace(body.ID)
	if _, err := readAgentInstanceMeta(id); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if wkr, ok := h.liveAgentWorker(id); ok {
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		res, err := h.callWorker(ctx, wkr, http.MethodPost, "/api/instance/reset", "")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer res.Body.Close()
		payload, _ := io.ReadAll(io.LimitReader(res.Body, 1<<16))
		if res.StatusCode/100 != 2 {
			http.Error(w, strings.TrimSpace(string(payload)), http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(res.StatusCode)
		_, _ = w.Write(payload)
		return
	}
	if err := resetAgentInstanceFiles(id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "id": id})
}

func resetAgentInstanceFiles(id string) error {
	id = strings.TrimSpace(id)
	session := agentInstanceSessionPath(id)
	if st, err := os.Stat(session); err == nil && st.Size() > 0 {
		archive := fmt.Sprintf("%s.%s.bak", session, time.Now().Format("20060102-150405.000000000"))
		if err := os.Rename(session, archive); err != nil {
			return err
		}
	}
	_ = os.Remove(charterPath(session))
	_ = os.Remove(indexPath(session))
	_ = os.Remove(agentInstanceQueuePath(id))
	return setAgentWakesHeld(id, false)
}

func (h *Host) handleAgentDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil || strings.TrimSpace(body.ID) == "" {
		http.Error(w, "id required", http.StatusBadRequest)
		return
	}
	id := strings.TrimSpace(body.ID)
	h.StopWorker(agentWorkerKey(id))
	if err := deleteAgentInstance(id); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// A workspace a developer had for a worktree is a leftover once the folder
	// and the instance are gone; drop it with the instance.
	keep := map[string]bool{}
	if focus := strings.TrimSpace(h.focusWorkspaceID()); focus != "" {
		keep[focus] = true
	}
	pruneMissingWorkspaces(keep)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "id": id})
}

func (h *Host) handleAgentRecipeUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodPut {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ID                string    `json:"id"`
		Name              string    `json:"name"`
		Instructions      string    `json:"instructions"`
		Model             *string   `json:"model"`
		Tools             *[]string `json:"tools"`
		Peers             *[]string `json:"peers"`
		Mode              string    `json:"mode"`
		ReviewPrompt      *string   `json:"review_prompt"`
		ReviewPromptReset *bool     `json:"review_prompt_reset"`
		Storage           string    `json:"storage"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil || strings.TrimSpace(body.ID) == "" {
		http.Error(w, "id required", http.StatusBadRequest)
		return
	}
	wsID := strings.TrimSpace(r.URL.Query().Get("workspace"))
	if wsID == "" {
		wsID = h.focusWorkspaceID()
	}
	scope := scopeFor(wsID)
	rec, err := scope.loadRecipe(body.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if n := strings.TrimSpace(body.Name); n != "" {
		rec.Name = n
	}
	if body.Instructions != "" {
		rec.Instructions = strings.TrimSpace(body.Instructions)
	}
	if body.Model != nil {
		rec.Model = strings.TrimSpace(*body.Model)
	}
	if body.Tools != nil {
		tools, err := cleanToolNames(*body.Tools)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		rec.Tools = &tools
	}
	if body.Peers != nil {
		peers, err := recipeRefs(scope, *body.Peers)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		rec.Peers = peers
	}
	reset := body.ReviewPromptReset != nil && *body.ReviewPromptReset
	if body.Mode != "" || body.ReviewPrompt != nil || reset {
		mode, err := normalizeAgentMode(body.Mode)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		rec.Mode = mode
		if reset {
			rec.ReviewPrompt = ""
		} else if body.ReviewPrompt != nil {
			stored, err := normalizeReviewPrompt(*body.ReviewPrompt)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			rec.ReviewPrompt = stored
		}
	}
	if storage := strings.TrimSpace(body.Storage); storage != "" {
		rec.Storage = storage
	}
	// Moving a definition keeps its id; the repository file is named after it.
	if rec.Storage == storageRepo {
		rec.ID = roleSlug(rec.Name)
	}
	rec, err = scope.saveRecipe(rec)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(rec)
}

func (h *Host) handleAgentRecipeDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil || strings.TrimSpace(body.ID) == "" {
		http.Error(w, "id required", http.StatusBadRequest)
		return
	}
	if err := scopeFor(h.focusWorkspaceID()).removeRecipe(body.ID); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "id": body.ID})
}

func (h *Host) handleAgentInstanceMessage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ID        string `json:"id"`
		Text      string `json:"text"`
		From      string `json:"from"`
		FromName  string `json:"from_name"`
		Workspace string `json:"workspace"`
		Kind      string `json:"kind"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	id := strings.TrimSpace(body.ID)
	text := strings.TrimSpace(body.Text)
	if id == "" || text == "" {
		http.Error(w, "id and text required", http.StatusBadRequest)
		return
	}
	kind := strings.TrimSpace(body.Kind)
	if kind == "" {
		kind = "message"
	}
	if kind == "message" || kind == "thread" {
		_ = setAgentWakesHeld(id, false)
	}
	if err := enqueueAgentQueueItem(id, AgentQueueItem{
		Text:      text,
		From:      body.From,
		FromName:  body.FromName,
		Workspace: body.Workspace,
		Kind:      kind,
	}); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if _, err := h.EnsureAgentWorker(ctx, id); err != nil {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "queued": true, "worker": false, "error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "queued": true, "worker": true})
}

func (h *Host) handleAgentInstanceAccess(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		id := strings.TrimSpace(r.URL.Query().Get("id"))
		m, err := readAgentInstanceMeta(id)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		ws, err := listWorkspaces()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		grantedWS := map[string]bool{}
		for _, id := range m.Workspaces {
			grantedWS[id] = true
		}
		workspaces := make([]map[string]any, 0, len(ws))
		for _, one := range ws {
			workspaces = append(workspaces, map[string]any{
				"id": one.ID, "name": one.Name, "root": one.Root, "granted": grantedWS[one.ID],
			})
		}
		rec, _ := recipeForInstance(m)
		defAll := rec.ID == ""
		defAllow := map[string]bool{}
		if rec.Tools != nil {
			for _, name := range *rec.Tools {
				defAllow[name] = true
			}
		}
		follows := m.Tools == nil
		instAllow := map[string]bool{}
		if m.Tools != nil {
			for _, name := range *m.Tools {
				instAllow[name] = true
			}
		}
		tools := make([]map[string]any, 0, len(agentToolCatalog()))
		for _, t := range agentToolCatalog() {
			allowed := defAll || defAllow[t.Name]
			granted := allowed && (follows || instAllow[t.Name])
			tools = append(tools, map[string]any{
				"name": t.Name, "label": t.Label, "granted": granted, "allowed": allowed,
			})
		}
		var defTools *[]string
		if rec.ID != "" {
			defTools = rec.Tools
		}
		defAllMCP, defIDs := mcpGrantIDs(defTools)
		grantedAll, grantedIDs := defAllMCP, append([]string(nil), defIDs...)
		if !follows {
			grantedAll, grantedIDs = mcpGrantIDs(m.Tools)
			if grantedAll && !defAllMCP {
				grantedAll = false
				grantedIDs = append([]string(nil), defIDs...)
			}
			if !defAllMCP {
				allow := map[string]bool{}
				for _, id := range defIDs {
					allow[id] = true
				}
				kept := make([]string, 0, len(grantedIDs))
				for _, id := range grantedIDs {
					if allow[id] {
						kept = append(kept, id)
					}
				}
				grantedIDs = kept
			}
		}
		others, err := listAgentInstances()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		peers := make([]map[string]any, 0, len(others))
		for _, other := range others {
			if other.ID == m.ID {
				continue
			}
			fixed := definitionPeersAllow(m, other)
			peers = append(peers, map[string]any{
				"id": other.ID, "name": other.Name, "granted": agentsMayContact(m, other), "fixed": fixed,
			})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": m.ID, "name": m.Name, "follows": follows, "workspaces": workspaces, "tools": tools, "groups": agentToolGroups(),
			"peers":              peers,
			"model":              strings.TrimSpace(m.Model),
			"definition_model":   strings.TrimSpace(rec.Model),
			"spend_limit_usd":    m.SpendLimitUSD,
			"spend_limit_tokens": m.SpendLimitTokens,
			"mcp": map[string]any{
				"allowed_all": defAllMCP,
				"allowed":     defIDs,
				"granted_all": grantedAll,
				"granted":     grantedIDs,
			},
		})
	case http.MethodPost:
		var body struct {
			ID               string    `json:"id"`
			Workspaces       []string  `json:"workspaces"`
			Tools            *[]string `json:"tools"`
			Peers            *[]string `json:"peers"`
			Model            *string   `json:"model"`
			SpendLimitUSD    *string   `json:"spend_limit_usd"`
			SpendLimitTokens *string   `json:"spend_limit_tokens"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil || strings.TrimSpace(body.ID) == "" {
			http.Error(w, "id required", http.StatusBadRequest)
			return
		}
		if body.Model != nil {
			if err := validateKnownModel(h.config, *body.Model); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		m, err := setAgentInstanceAccess(body.ID, body.Workspaces, body.Tools)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if body.Peers != nil {
			m, err = setAgentInstancePeers(body.ID, *body.Peers)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if body.Model != nil {
			m, err = setAgentInstanceModel(body.ID, *body.Model)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if body.SpendLimitUSD != nil || body.SpendLimitTokens != nil {
			usd, tokens := "", ""
			if body.SpendLimitUSD != nil {
				usd = *body.SpendLimitUSD
			} else if m.SpendLimitUSD != nil {
				usd = strconv.FormatFloat(*m.SpendLimitUSD, 'f', -1, 64)
			}
			if body.SpendLimitTokens != nil {
				tokens = *body.SpendLimitTokens
			} else if m.SpendLimitTokens != nil {
				tokens = strconv.FormatInt(*m.SpendLimitTokens, 10)
			}
			m, err = setAgentInstanceSpend(body.ID, usd, tokens)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "instance": m})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *Host) wakeQueuedAgentsLoop(stop <-chan struct{}) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			h.wakeQueuedAgentsOnce()
			h.wakeDueThreadWatchesOnce()
		}
	}
}

// wakeDueThreadWatchesOnce starts the worker of a workspace whose thread holds
// a due watch. Without it a thread watch fires only after somebody opens that
// chat again.
func (h *Host) wakeDueThreadWatchesOnce() {
	now := time.Now()
	all, err := listWorkspaces()
	if err != nil {
		return
	}
	var ids []string
	h.mu.Lock()
	if h.waking == nil {
		h.waking = map[string]bool{}
	}
	for _, ws := range all {
		key := workspaceWorkerKey(ws.ID)
		if h.waking[key] {
			continue
		}
		due := false
		for _, th := range threadsWithWatches(ws.ID) {
			if threadWakeDue(ws.ID, th, now) || threadQueueHasItems(ws.ID, th) {
				due = true
				break
			}
		}
		if !due {
			continue
		}
		h.waking[key] = true
		ids = append(ids, ws.ID)
	}
	h.mu.Unlock()
	for _, id := range ids {
		go func(id string) {
			defer func() {
				h.mu.Lock()
				delete(h.waking, workspaceWorkerKey(id))
				h.mu.Unlock()
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			_, _ = h.EnsureWorker(ctx, id)
		}(id)
	}
}

// threadsWithWatches lists the thread ids of one workspace that still hold a
// watch or a queued wake. Reading the directory is cheaper than an agent for
// every thread.
func threadsWithWatches(workspaceID string) []string {
	entries, err := os.ReadDir(workspaceThreadsDir(workspaceID))
	if err != nil {
		return nil
	}
	var ids []string
	for _, e := range entries {
		if !e.IsDir() || !isWorkspaceThreadID(e.Name()) {
			continue
		}
		if _, err := os.Stat(threadWatchesPath(workspaceID, e.Name())); err == nil {
			ids = append(ids, e.Name())
			continue
		}
		if threadQueueHasItems(workspaceID, e.Name()) {
			ids = append(ids, e.Name())
			continue
		}
		// A run this process lost leaves a marker, so its worker starts and
		// resumes the thread instead of waiting for the human.
		if _, err := os.Stat(threadRunMarkerPath(workspaceID, e.Name())); err == nil {
			ids = append(ids, e.Name())
		}
	}
	return ids
}

// threadQueueHasItems reports a queued wake a restart left behind.
func threadQueueHasItems(workspaceID, threadID string) bool {
	st, err := os.Stat(threadQueuePath(workspaceID, threadID))
	return err == nil && st.Size() > 0
}

func (h *Host) wakeQueuedAgentsOnce() {
	list, err := listAgentInstances()
	if err != nil {
		return
	}
	var ids []string
	h.mu.Lock()
	if h.waking == nil {
		h.waking = map[string]bool{}
	}
	for _, m := range list {
		if h.waking[m.ID] || m.WakesHeld || (!agentQueuePending(m.ID) && !agentAlarmDue(m.ID, time.Now()) && !agentWatchNeedsProcess(m.ID)) {
			continue
		}
		h.waking[m.ID] = true
		ids = append(ids, m.ID)
	}
	h.mu.Unlock()
	for _, id := range ids {
		go func(id string) {
			defer func() {
				h.mu.Lock()
				delete(h.waking, id)
				h.mu.Unlock()
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			_, _ = h.EnsureAgentWorker(ctx, id)
		}(id)
	}
}

func agentBoardPhase(m AgentInstanceMeta, busy bool, now time.Time) (phase, waiting string) {
	if busy {
		return "running", ""
	}
	if m.WakesHeld {
		return "paused", ""
	}
	if agentQueuePending(m.ID) {
		return "waiting", "message"
	}
	if agentAlarmDue(m.ID, now) {
		return "waiting", "alarm"
	}
	if agentWatchNeedsProcess(m.ID) {
		return "waiting", "watch"
	}
	return "idle", ""
}

func agentQueuePending(id string) bool {
	st, err := os.Stat(agentInstanceQueuePath(id))
	return err == nil && st.Size() > 0
}

func (h *Host) handleAgentTeams(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		list, err := scopeFor(h.focusWorkspaceID()).listTeams()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"teams": list})
	case http.MethodPost:
		var body struct {
			Name          string   `json:"name"`
			DefinitionIDs []string `json:"definition_ids"`
			DefinitionIds []string `json:"definitionIds"`
			Storage       string   `json:"storage"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		ids := body.DefinitionIDs
		if len(ids) == 0 {
			ids = body.DefinitionIds
		}
		team, err := scopeFor(h.focusWorkspaceID()).createTeam(body.Name, ids, body.Storage)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(team)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *Host) handleAgentTeamDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil || strings.TrimSpace(body.ID) == "" {
		http.Error(w, "id required", http.StatusBadRequest)
		return
	}
	if err := scopeFor(h.focusWorkspaceID()).removeTeam(body.ID); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "id": body.ID})
}

func (h *Host) handleAgentTeamSpawn(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ID          string `json:"id"`
		Path        string `json:"path"`
		WorkspaceID string `json:"workspace_id"`
		SpawnerID   string `json:"spawner_id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil || strings.TrimSpace(body.ID) == "" {
		http.Error(w, "id required", http.StatusBadRequest)
		return
	}
	wsID := strings.TrimSpace(body.WorkspaceID)
	if wsID == "" {
		wsID = h.focusWorkspaceID()
	}
	if wsID == "" {
		http.Error(w, "workspace_id required", http.StatusBadRequest)
		return
	}
	team, err := scopeFor(wsID).loadTeam(body.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	created := make([]AgentInstanceMeta, 0, len(team.DefinitionIDs))
	for _, defID := range team.DefinitionIDs {
		recipe, err := scopeFor(wsID).loadRecipe(defID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		inst, err := createAgentInstanceForPath(recipe, wsID, body.Path, recipe.Name, body.SpawnerID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		created = append(created, inst)
	}
	// The members of one spawn reach each other, and the spawning agent reaches
	// every member. A contact that cannot be written fails the spawn instead of
	// leaving a crew that cannot answer.
	if err := linkSpawnedInstances(body.SpawnerID, created); err != nil {
		rollbackSpawn(created)
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// A member also reaches the instances its definition names as contacts.
	for _, inst := range created {
		if err := applySpawnContacts(inst, nil); err != nil {
			rollbackSpawn(created)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	h.mu.Lock()
	h.focusWorkspace = wsID
	h.mu.Unlock()
	// Same as a single spawn: no attach, so the user keeps the chat they are in.
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "instances": created, "attached": false})
}

func (h *Host) handleDefinitionTests(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ID   string         `json:"id"`
		Test DefinitionTest `json:"test"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil || strings.TrimSpace(body.ID) == "" {
		http.Error(w, "id required", http.StatusBadRequest)
		return
	}
	rec, err := saveDefinitionTest(body.ID, body.Test)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(rec)
}

func (h *Host) handleDefinitionTestDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ID     string `json:"id"`
		TestID string `json:"test_id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil || strings.TrimSpace(body.ID) == "" || strings.TrimSpace(body.TestID) == "" {
		http.Error(w, "id and test_id required", http.StatusBadRequest)
		return
	}
	rec, err := deleteDefinitionTest(body.ID, body.TestID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(rec)
}

func (h *Host) definitionTestWorkspace() (string, error) {
	if id := strings.TrimSpace(h.focusWorkspaceID()); id != "" {
		if _, err := readWorkspaceMeta(id); err == nil {
			return id, nil
		}
	}
	list, err := listWorkspaces()
	if err != nil {
		return "", err
	}
	for _, ws := range list {
		if strings.TrimSpace(ws.ID) != "" {
			return ws.ID, nil
		}
	}
	dir, err := os.MkdirTemp("", "keimling-definition-test-")
	if err != nil {
		return "", err
	}
	ws, err := ensureWorkspaceForRoot(dir)
	if err != nil {
		return "", err
	}
	return ws.ID, nil
}

func (h *Host) handleDefinitionTestRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ID     string `json:"id"`
		TestID string `json:"test_id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil || strings.TrimSpace(body.ID) == "" || strings.TrimSpace(body.TestID) == "" {
		http.Error(w, "id and test_id required", http.StatusBadRequest)
		return
	}
	rec, err := readAgentRecipe(body.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var test DefinitionTest
	found := false
	for _, one := range rec.Tests {
		if one.ID == strings.TrimSpace(body.TestID) {
			test = one
			found = true
			break
		}
	}
	if !found {
		http.Error(w, "test not found", http.StatusNotFound)
		return
	}
	wsID, err := h.definitionTestWorkspace()
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	inst, err := createAgentInstance(rec, wsID, "Test "+test.Name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	defer func() { _ = deleteAgentInstance(inst.ID) }()
	agent, cancel, err := openRuntimeAgent(h.config, "", inst.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	defer cancel()
	updated, err := agent.runDefinitionTest(r.Context(), test)
	rec, readErr := readAgentRecipe(rec.ID)
	if readErr == nil {
		for i := range rec.Tests {
			if rec.Tests[i].ID == test.ID {
				rec.Tests[i].LastRuns = updated.LastRuns
			}
		}
		if writeErr := writeAgentRecipe(rec); writeErr == nil {
			rec, _ = readAgentRecipe(rec.ID)
		}
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"pass":   definitionTestPassed(updated.LastRuns),
		"runs":   updated.LastRuns,
		"recipe": rec,
	})
}
