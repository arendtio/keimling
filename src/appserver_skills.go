package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

func (s *appServer) handleSkills(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.requireAgent(w) {
		return
	}
	s.agent.refreshSkills()
	prefs := s.agent.syncSkillPrefs()
	list := s.agent.ensureSkills().List()
	skills := make([]map[string]any, 0, len(list))
	for _, sk := range list {
		if sk == nil {
			continue
		}
		skills = append(skills, map[string]any{
			"name":        sk.Name,
			"description": sk.Description,
			"source":      sk.Source,
			"writable":    sk.Writable,
			"origin_url":  sk.OriginURL,
			"enabled":     s.agent.skillEnabled(sk.Name),
		})
	}
	writeJSON(w, map[string]any{"skills": skills, "auto_enable_new": prefs.AutoEnableNew})
}

func (s *appServer) handleSkillEnabled(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) || !s.requireAgent(w) {
		return
	}
	var body struct {
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil || strings.TrimSpace(body.Name) == "" {
		http.Error(w, "name required", http.StatusBadRequest)
		return
	}
	s.agent.refreshSkills()
	s.agent.syncSkillPrefs()
	if err := s.agent.setSkillEnabled(body.Name, body.Enabled); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "name": body.Name, "enabled": body.Enabled})
}

func (s *appServer) handleSkillPolicy(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) || !s.requireAgent(w) {
		return
	}
	var body struct {
		AutoEnableNew bool `json:"auto_enable_new"`
	}
	if !decodeJSONBody(w, r, &body, 1<<16) {
		return
	}
	if err := s.agent.setSkillAutoEnable(body.AutoEnableNew); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "auto_enable_new": body.AutoEnableNew})
}

func (s *appServer) handleSkillsAdd(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) || !s.requireAgent(w) {
		return
	}
	var body struct {
		Path  string `json:"path"`
		Scope string `json:"scope"`
	}
	if !decodeJSONBody(w, r, &body, 1<<16) {
		return
	}
	scope := SkillScopeUser
	if body.Scope == "project" {
		scope = SkillScopeProject
	}
	cwd := s.agent.skillCwd()
	sk, err := InstallSkillFromPath(body.Path, scope, cwd)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.agent.refreshSkills()
	writeJSON(w, map[string]any{"ok": true, "skill": sk})
}

func (s *appServer) handleSkillsSearch(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) || !s.requireAgent(w) {
		return
	}
	var body struct {
		Query string `json:"query"`
	}
	if !decodeJSONBody(w, r, &body, 1<<16) {
		return
	}
	if !s.agent.Cfg.Web || !s.agent.Cfg.Search.enabled() {
		http.Error(w, "web search is off", http.StatusServiceUnavailable)
		return
	}
	cands, raw, err := SearchSkillsOnline(r.Context(), s.agent.Cfg.Search, body.Query)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	s.mu.Lock()
	s.skillCandidates = cands
	s.mu.Unlock()
	lastSkillSearch = cands
	writeJSON(w, map[string]any{"candidates": cands, "raw": raw})
}

func (s *appServer) resolveSkillCandidateURL(candidateID, fallbackURL string) string {
	installURL := strings.TrimSpace(fallbackURL)
	if installURL == "" && candidateID != "" {
		s.mu.Lock()
		cands := s.skillCandidates
		s.mu.Unlock()
		for _, c := range cands {
			if c.ID == candidateID {
				return c.SourceURL
			}
		}
	}
	return installURL
}

func (s *appServer) handleSkillsPreview(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) || !s.requireAgent(w) {
		return
	}
	var body struct {
		URL         string `json:"url"`
		CandidateID string `json:"candidate_id"`
	}
	if !decodeJSONBody(w, r, &body, 1<<16) {
		return
	}
	sourceURL := s.resolveSkillCandidateURL(body.CandidateID, body.URL)
	if sourceURL == "" {
		http.Error(w, "url or candidate_id required", http.StatusBadRequest)
		return
	}
	prev, err := StageSkillPreview(r.Context(), s.skillPreviews, sourceURL)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]any{"preview": prev})
}

func (s *appServer) handleSkillsPreviewFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	path := strings.TrimSpace(r.URL.Query().Get("path"))
	prev := s.skillPreviews.Get(id)
	if prev == nil {
		http.Error(w, "preview not found", http.StatusNotFound)
		return
	}
	text, err := ReadSkillPreviewFile(prev, path, skillFileCap)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]any{"path": path, "content": text})
}

func (s *appServer) handleSkillsReview(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) || !s.requireAgent(w) {
		return
	}
	var body struct {
		PreviewID string `json:"preview_id"`
	}
	if !decodeJSONBody(w, r, &body, 1<<16) {
		return
	}
	prev := s.skillPreviews.Get(body.PreviewID)
	if prev == nil {
		http.Error(w, "preview not found", http.StatusNotFound)
		return
	}
	client := s.agent.sideClient(s.agent.auxiliaryModel(auxReview))
	if client == nil {
		http.Error(w, "model client unavailable", http.StatusServiceUnavailable)
		return
	}
	model := s.agent.auxiliaryModel(auxReview)
	review, err := ReviewSkillPreview(r.Context(), client, model, prev)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]any{"review": review, "preview": prev})
}

func (s *appServer) handleSkillsInstall(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) || !s.requireAgent(w) {
		return
	}
	var body struct {
		URL         string `json:"url"`
		CandidateID string `json:"candidate_id"`
		PreviewID   string `json:"preview_id"`
		Scope       string `json:"scope"`
	}
	if !decodeJSONBody(w, r, &body, 1<<16) {
		return
	}
	scope := SkillScopeUser
	if body.Scope == "project" {
		scope = SkillScopeProject
	}
	cwd := s.agent.skillCwd()
	var sk *SkillMeta
	var err error
	if pid := strings.TrimSpace(body.PreviewID); pid != "" {
		prev := s.skillPreviews.Get(pid)
		if prev == nil {
			http.Error(w, "preview not found", http.StatusNotFound)
			return
		}
		sk, err = InstallSkillFromPreview(prev, scope, cwd)
	} else {
		installURL := s.resolveSkillCandidateURL(body.CandidateID, body.URL)
		if installURL == "" {
			http.Error(w, "preview_id, url, or candidate_id required", http.StatusBadRequest)
			return
		}
		sk, err = InstallSkillFromURL(installURL, scope, cwd)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.agent.refreshSkills()
	writeJSON(w, map[string]any{"ok": true, "skill": sk})
}

func (s *appServer) handleSkillsRemove(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) || !s.requireAgent(w) {
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if !decodeJSONBody(w, r, &body, 1<<16) {
		return
	}
	cwd := s.agent.skillCwd()
	if err := DeleteSkill(body.Name, cwd); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.agent.refreshSkills()
	writeJSON(w, map[string]any{"ok": true, "skills": s.agent.ensureSkills().List()})
}

func (s *appServer) handleSkillsCheckUpdate(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) || !s.requireAgent(w) {
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if !decodeJSONBody(w, r, &body, 1<<16) {
		return
	}
	cwd := s.agent.skillCwd()
	st, err := CheckSkillUpdate(r.Context(), body.Name, cwd)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]any{"check": st})
}

func (s *appServer) handleSkillsUpdate(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) || !s.requireAgent(w) {
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if !decodeJSONBody(w, r, &body, 1<<16) {
		return
	}
	cwd := s.agent.skillCwd()
	sk, st, err := UpdateSkill(r.Context(), body.Name, cwd)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.agent.refreshSkills()
	writeJSON(w, map[string]any{"ok": true, "skill": sk, "check": st, "skills": s.agent.ensureSkills().List()})
}
