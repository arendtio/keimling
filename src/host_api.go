package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
)

// hostAPIGrant is the tool grant used to filter host_api routes and docs for
// this caller. An agent instance uses its saved instance grant; a workspace
// chat uses the catalog tools a chat is offered.
func (a *Agent) hostAPIGrant() []string {
	if a == nil {
		return []string{}
	}
	if strings.TrimSpace(a.Cfg.AgentInstanceID) != "" {
		return a.instanceToolGrant()
	}
	return chatToolGrant()
}

// hostAPIRoutes lists the host API routes this caller may call. It is generated
// from the capability table and filtered to the caller's grants, so the
// allowlist and the description can never drift from HTTP authorization.
func (a *Agent) hostAPIRoutes() []apiRoute {
	return hostAPIRoutesForGrant(a.hostAPIGrant())
}

// hostAPIToolDef builds the host_api tool description from the capability
// table filtered to this caller's grants.
func (a *Agent) hostAPIToolDef() map[string]any {
	routes := a.hostAPIRoutes()
	var b strings.Builder
	b.WriteString("Call the Keimling host API in-process under this caller's identity. Only routes allowed by this caller's tool grants are listed and accepted; the host checks every call again. ")
	if len(routes) == 0 {
		b.WriteString("This caller has no API capability, so every call is refused. ")
	} else {
		b.WriteString("Allowed routes:\n")
		for _, r := range routes {
			fmt.Fprintf(&b, "- %s %s (%s) — %s", r.Method, r.Path, r.Effect, r.Desc)
			if strings.TrimSpace(r.Body) != "" {
				fmt.Fprintf(&b, "; body: %s", r.Body)
			}
			b.WriteString("\n")
		}
	}
	b.WriteString("Pass method and path exactly as listed, and body as a JSON object string (empty string when the route has no body). A route outside the list is refused with 401 or 403.")
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	return toolDef("host_api", strings.TrimSpace(b.String()), map[string]any{
		"method": str("HTTP method from the allowed route list, for example POST"),
		"path":   str("Route path from the allowed route list, for example /api/workspaces/hide"),
		"body":   str("Request body as a JSON object string, or empty string for no body"),
	}, "method", "path", "body")
}

// hostAPITool runs one host_api call in-process with the caller's own
// credential, through the same host handler a network client uses. A call the
// caller's grants do not cover fails exactly like the direct route (401/403).
func (a *Agent) hostAPITool(argsJSON string) string {
	var x struct {
		Method string `json:"method"`
		Path   string `json:"path"`
		Body   string `json:"body"`
	}
	if err := decodeArgs(argsJSON, &x); err != nil {
		return "host_api error: " + err.Error()
	}
	method := strings.ToUpper(strings.TrimSpace(x.Method))
	path := strings.TrimSpace(x.Path)
	if method == "" || path == "" {
		return "host_api error: method and path required"
	}
	if !strings.HasPrefix(path, "/api/") {
		return "host_api error: path must be a host API route starting with /api/"
	}
	token := ""
	if a != nil {
		token = strings.TrimSpace(a.HostToken)
	}
	if a == nil || token == "" || a.HostHandler == nil {
		return "host_api error: no host is attached to this caller"
	}
	body := strings.TrimSpace(x.Body)
	var reader io.Reader
	if body != "" {
		if !json.Valid([]byte(body)) {
			return "host_api error: body is not valid JSON"
		}
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set(agentTokenHeader, token)
	rec := httptest.NewRecorder()
	a.HostHandler.ServeHTTP(rec, req)
	res := rec.Result()
	defer res.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(res.Body, 256<<10))
	text := strings.TrimSpace(string(data))
	if res.StatusCode/100 != 2 {
		if text == "" {
			text = http.StatusText(res.StatusCode)
		}
		return fmt.Sprintf("host_api error: %s %s -> HTTP %d: %s", method, path, res.StatusCode, truncate(text, 4<<10))
	}
	if text == "" {
		return fmt.Sprintf("host_api %s %s -> HTTP %d", method, path, res.StatusCode)
	}
	return fmt.Sprintf("host_api %s %s -> HTTP %d\n%s", method, path, res.StatusCode, truncate(text, 32<<10))
}
