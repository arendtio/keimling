package main

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strings"
)

// agentTokenHeader carries the per-caller credential the host issues for one
// agent instance or one workspace worker. The human/UI/ops keeps the access
// secret (Authorization: Bearer … / X-Keimling-Access-Secret); the agent token
// travels in its own header so the two can never be confused.
const agentTokenHeader = "X-Keimling-Agent-Token"

// agentTokenEnv is reserved for a per-instance token variable. The host never
// exports a token to the process environment; commandEnv strips this name from
// every child process so a deployment that set it cannot leak it.
const agentTokenEnv = "KEIMLING_AGENT_TOKEN"

// hostCredential is what a token resolves to: one agent instance or one
// workspace worker. The live grants are resolved per request.
type hostCredential struct {
	Key         string // agent:<instance-id> or ws:<workspace-id>
	Kind        string // "agent" or "workspace"
	InstanceID  string
	WorkspaceID string
}

// resolvedCaller is a token's live identity: instance id, definition, team and
// workspaces plus the grant computed from the definition and instance choice.
type resolvedCaller struct {
	Cred       hostCredential
	Grant      []string
	Definition string
	TeamID     string
	Workspaces []string
}

func randomAgentToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "kat_" + hex.EncodeToString(b), nil
}

// issueCredential returns the stable token for key, issuing a fresh random one
// on first use. The token is only held by this host process and handed to the
// worker directly, never through the process environment.
func (h *Host) issueCredential(key string, cred hostCredential) string {
	if h == nil || strings.TrimSpace(key) == "" {
		return ""
	}
	h.credMu.Lock()
	defer h.credMu.Unlock()
	if h.credByToken == nil {
		h.credByToken = map[string]hostCredential{}
		h.tokenByKey = map[string]string{}
	}
	cred.Key = key
	if tok := h.tokenByKey[key]; tok != "" {
		h.credByToken[tok] = cred
		return tok
	}
	tok, err := randomAgentToken()
	if err != nil {
		return ""
	}
	h.credByToken[tok] = cred
	h.tokenByKey[key] = tok
	return tok
}

// revokeCredential drops the token of a removed worker, so an old credential
// stops working immediately.
func (h *Host) revokeCredential(key string) {
	if h == nil {
		return
	}
	h.credMu.Lock()
	defer h.credMu.Unlock()
	if tok := h.tokenByKey[key]; tok != "" {
		delete(h.credByToken, tok)
		delete(h.tokenByKey, key)
	}
}

func (h *Host) lookupCredential(token string) (hostCredential, bool) {
	token = strings.TrimSpace(token)
	if h == nil || token == "" {
		return hostCredential{}, false
	}
	h.credMu.Lock()
	defer h.credMu.Unlock()
	cred, ok := h.credByToken[token]
	return cred, ok
}

// bindWorkerCredential hands one worker its credential and the in-process host
// handler. Nothing is written to the process environment.
func (h *Host) bindWorkerCredential(agent *Agent, key string, cred hostCredential) {
	if h == nil || agent == nil {
		return
	}
	agent.HostToken = h.issueCredential(key, cred)
	agent.HostURL = strings.TrimRight(strings.TrimSpace(h.baseURL), "/")
	agent.HostHandler = h.Handler()
}

// resolveCredential turns a token into the caller's live identity and grants.
// An agent token resolves against the instance metadata on every request, so a
// changed definition or instance choice takes effect at once; a deleted or
// unknown instance makes the token invalid.
func (h *Host) resolveCredential(token string) (resolvedCaller, bool) {
	cred, ok := h.lookupCredential(token)
	if !ok {
		return resolvedCaller{}, false
	}
	switch cred.Kind {
	case "agent":
		meta, err := readAgentInstanceMeta(cred.InstanceID)
		if err != nil {
			return resolvedCaller{}, false
		}
		return resolvedCaller{
			Cred:       cred,
			Grant:      effectiveInstanceTools(meta),
			Definition: meta.RecipeID,
			TeamID:     meta.TeamID,
			Workspaces: append([]string(nil), meta.Workspaces...),
		}, true
	case "workspace":
		if _, err := readWorkspaceMeta(cred.WorkspaceID); err != nil {
			return resolvedCaller{}, false
		}
		return resolvedCaller{Cred: cred, Grant: chatToolGrant()}, true
	default:
		return resolvedCaller{}, false
	}
}

// callerAllowsRoute reports whether the caller's grants cover one of the tool
// names mapped to the route by the capability table.
func callerAllowsRoute(caller resolvedCaller, caps []string) bool {
	for _, name := range caps {
		if toolNameGranted(caller.Grant, name) {
			return true
		}
	}
	return false
}

// requireHostAuth guards the host API: the human access secret gives full
// rights, an agent token gives exactly the routes its instance grant covers.
// Missing or unknown tokens are 401; a valid token without the capability is 403.
func (h *Host) requireHostAuth(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.secretMatchesRequest(r) {
			next(w, r)
			return
		}
		token := strings.TrimSpace(r.Header.Get(agentTokenHeader))
		if token == "" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		caller, ok := h.resolveCredential(token)
		if !ok {
			http.Error(w, "unauthorized: unknown agent credential", http.StatusUnauthorized)
			return
		}
		caps, known := apiCapabilityForRoute(r.Method, r.URL.Path)
		if !known {
			http.Error(w, "forbidden: route not allowed for agent credentials", http.StatusForbidden)
			return
		}
		if !callerAllowsRoute(caller, caps) {
			http.Error(w, "forbidden: missing tool grant for this route", http.StatusForbidden)
			return
		}
		next(w, r)
	})
}
