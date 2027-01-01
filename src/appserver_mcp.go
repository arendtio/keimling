package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

func (s *appServer) handleMCP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	m := s.agent.ensureMCP()
	configs, sources, names := loadMCPServers(s.agent.Cfg.ConfigPath)
	// A script holds the connect lock for minutes. Token refresh waits on
	// that lock, so the header poll would not learn that the script is running.
	if !m.ScriptBusy() {
		s.agent.refreshMCPTokens(r.Context())
	}
	w.Header().Set("Content-Type", "application/json")
	body := map[string]any{
		"servers": m.StatusWith(configs, sources, names),
		"path":    defaultUserMCPPath(),
		"start":   readMCPStart(s.agent.Cfg.ConfigPath),
	}
	if state, message := m.ScriptNotice(); state != "" {
		body["script"] = map[string]string{"state": state, "message": message}
	}
	_ = json.NewEncoder(w).Encode(body)
}

func (s *appServer) handleMCPStart(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Command string `json:"command"`
	}
	if !decodeJSONBody(w, r, &body, 1<<16) {
		return
	}
	command := strings.TrimSpace(body.Command)
	if err := updateConfiguration(s.agent.Cfg.ConfigPath, func(fc *fileConfig) {
		fc.MCPStart = command
	}); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	m := s.agent.ensureMCP()
	m.setStartScript(command)
	configs, sources, names := loadMCPServers(s.agent.Cfg.ConfigPath)
	m.setServerSources(sources, names)
	w.Header().Set("Content-Type", "application/json")
	if command != "" {
		if err := m.runStart(r.Context(), true); err != nil {
			// A failed start script blocks every enabled server. Unaffected
			// servers cannot stay connected in that case.
			m.setConfigured(configs, sources, names)
			m.Close()
			for name, cfg := range configs {
				if cfg.Disabled {
					m.connectOne(r.Context(), name, cfg)
					continue
				}
				m.noteBlocked(name, cfg, err)
			}
			m.rebuildIndex()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":      false,
				"error":   err.Error(),
				"start":   command,
				"servers": m.Status(),
			})
			return
		}
	}
	// Saving the start script touches only the servers affected by it: a
	// server blocked by the previous script is tried again, unchanged
	// connected servers keep their session.
	m.Reconcile(r.Context(), configs)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":      true,
		"start":   command,
		"servers": m.Status(),
	})
}

func (s *appServer) handleMCPBefore(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Name    string `json:"name"`
		Command string `json:"command"`
	}
	if !decodeJSONBody(w, r, &body, 1<<16) {
		return
	}
	name := strings.TrimSpace(body.Name)
	if err := setMCPBefore(name, body.Command, s.agent.Cfg.ConfigPath); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.agent.reconnectMCP(r.Context(), name)
	writeJSON(w, map[string]any{"ok": true, "servers": s.agent.ensureMCP().Status()})
}

func (s *appServer) handleMCPAdd(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Name    string             `json:"name"`
		Command string             `json:"command"`
		Args    []string           `json:"args"`
		Env     *map[string]string `json:"env"`
		URL     string             `json:"url"`
		Headers *map[string]string `json:"headers"`
		Bearer  string             `json:"bearer"`
		Type    string             `json:"type"`
		Auth    string             `json:"auth"`
		Cwd     string             `json:"cwd"`
		Before  *string            `json:"before"`
		Note    *string            `json:"note"`
		Update  bool               `json:"update"`
	}
	if !decodeJSONBody(w, r, &body, 1<<16) {
		return
	}
	var env, headers map[string]string
	if body.Env != nil {
		env = *body.Env
	}
	if body.Headers != nil {
		headers = *body.Headers
	}
	cfg := MCPServerConfig{
		Command: body.Command,
		Args:    body.Args,
		Env:     env,
		URL:     body.URL,
		Headers: headers,
		Type:    body.Type,
		Cwd:     strings.TrimSpace(body.Cwd),
	}
	if body.Before != nil {
		cfg.Before = strings.TrimSpace(*body.Before)
	}
	if body.Note != nil {
		cfg.Note = strings.TrimSpace(*body.Note)
	}
	cfg.setBearer(body.Bearer)
	switch body.Auth {
	case "none", "bearer", "headers":
		cfg.OAuth = nil
	}
	if body.Update {
		cfg = keepUserMCPFields(body.Name, cfg, body.Env != nil, body.Headers != nil || strings.TrimSpace(body.Bearer) != "", body.Before != nil, body.Note != nil)
	}
	if err := UpsertUserMCPServer(body.Name, cfg); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.agent.reconnectMCP(r.Context(), strings.TrimSpace(body.Name))
	writeJSON(w, map[string]any{"ok": true, "servers": s.agent.ensureMCP().Status()})
}

func (s *appServer) handleMCPAllow(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Name  string `json:"name"`
		Tool  string `json:"tool"`
		Allow *bool  `json:"allow"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil || body.Allow == nil {
		http.Error(w, "name, tool, and allow required", http.StatusBadRequest)
		return
	}
	tools, err := setMCPToolAllow(body.Name, body.Tool, *body.Allow, s.agent.Cfg.ConfigPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.agent.ensureMCP().noteAllow(body.Name, tools)
	writeJSON(w, map[string]any{"ok": true, "servers": s.agent.ensureMCP().Status()})
}

func (s *appServer) handleMCPRemove(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if !decodeJSONBody(w, r, &body, 1<<16) {
		return
	}
	name := strings.TrimSpace(body.Name)
	if err := RemoveMCPServer(name, s.agent.Cfg.ConfigPath); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.agent.reconcileMCP(r.Context())
	var warning string
	for _, st := range s.agent.ensureMCP().Status() {
		if st.Name == name && st.Source == "plugin" {
			label := st.SourceName
			if label == "" {
				label = "a plugin"
			}
			warning = name + " is still provided by plugin " + label
		}
	}
	writeJSON(w, map[string]any{"ok": true, "warning": warning, "servers": s.agent.ensureMCP().Status()})
}

func (s *appServer) handleMCPEnabled(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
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
	name := strings.TrimSpace(body.Name)
	if err := setMCPServerOn(s.agent.Cfg.ConfigPath, name, body.Enabled); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.agent.reconnectMCP(r.Context(), name)
	writeJSON(w, map[string]any{
		"ok":      true,
		"name":    name,
		"enabled": body.Enabled,
		"servers": s.agent.ensureMCP().Status(),
	})
}

func (s *appServer) handleMCPSignIn(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Name   string  `json:"name"`
		URL    string  `json:"url"`
		Origin string  `json:"origin"`
		Before *string `json:"before"`
	}
	if !decodeJSONBody(w, r, &body, 1<<16) {
		return
	}
	name := strings.TrimSpace(body.Name)
	rawURL := strings.TrimSpace(body.URL)
	if name == "" || rawURL == "" {
		http.Error(w, "name and url required", http.StatusBadRequest)
		return
	}
	cfg := LoadMCPServerConfigs(s.agent.Cfg.ConfigPath)[name]
	cfg.URL = rawURL
	if body.Before != nil {
		cfg.Before = strings.TrimSpace(*body.Before)
	}
	if err := UpsertUserMCPServer(name, cfg); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	authURL, err := startMCPSignIn(r.Context(), http.DefaultClient, name, rawURL, body.Origin, s.agent.Cfg.PublicURL, cfg.OAuth)
	if err != nil {
		s.agent.ensureMCP().logLine(name, "sign-in failed: "+err.Error())
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	redirect, _ := mcpOAuthRedirect(body.Origin, s.agent.Cfg.PublicURL)
	s.agent.ensureMCP().logLine(name, "sign-in started: "+rawURL+" (callback "+redirect+")")
	if strings.HasPrefix(redirect, "http://127.0.0.1:") {
		if err := ensureMCPLoopback(http.HandlerFunc(s.handleOAuthCallback)); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	opened := false
	if isLoopbackOrigin(body.Origin) || strings.TrimSpace(body.Origin) == "" {
		opened = openExternalURL(authURL) == nil
	}
	writeJSON(w, map[string]any{"authorize_url": authURL, "opened": opened})
}

func (s *appServer) handleOAuthCallback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	state := r.URL.Query().Get("state")
	flowName := mcpFlowName(state)
	if msg := r.URL.Query().Get("error"); msg != "" {
		if s.agent != nil && flowName != "" {
			s.agent.ensureMCP().logLine(flowName, "sign-in failed: "+msg)
		}
		writeOAuthCallbackPage(w, "Sign-in failed: "+msg, true)
		return
	}
	configPath := ""
	if s.agent != nil {
		configPath = s.agent.Cfg.ConfigPath
	}
	name, err := finishMCPSignIn(r.Context(), http.DefaultClient, state, r.URL.Query().Get("code"), configPath)
	if err != nil {
		if s.agent != nil && name != "" {
			s.agent.ensureMCP().logLine(name, "sign-in failed: "+err.Error())
		}
		writeOAuthCallbackPage(w, "Sign-in failed: "+err.Error(), true)
		return
	}
	if s.agent != nil {
		s.agent.ensureMCP().logLine(name, "signed in")
		s.agent.reconnectMCP(r.Context(), name)
	}
	writeOAuthCallbackPage(w, "Signed in to "+name+". You can close this window.", false)
}

func (s *appServer) handleOAuthClientMetadata(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	base := ""
	if s.agent != nil {
		base = s.agent.Cfg.PublicURL
	}
	if !strings.HasPrefix(base, "https://") {
		http.Error(w, "no https public url", http.StatusNotFound)
		return
	}
	b, err := mcpClientMetadata(base)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(b)
}

func (s *appServer) handleMCPReload(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	s.agent.reloadMCP(r.Context())
	writeJSON(w, map[string]any{"ok": true, "servers": s.agent.ensureMCP().Status()})
}

func (s *appServer) handleMCPReloadOne(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if !decodeJSONBody(w, r, &body, 1<<16) {
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		http.Error(w, "name required", http.StatusBadRequest)
		return
	}
	s.agent.reconnectMCP(r.Context(), name)
	writeJSON(w, map[string]any{"ok": true, "servers": s.agent.ensureMCP().Status()})
}

func (s *appServer) handleMCPLog(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		http.Error(w, "name required", http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]string{"log": s.agent.ensureMCP().Log(name)})
}
