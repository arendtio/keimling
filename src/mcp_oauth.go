package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	mcpOAuthLoopbackHost = "127.0.0.1:53682"
	mcpOAuthCallbackPath = "/oauth/callback"
	mcpOAuthMetaPath     = "/oauth/client-metadata.json"
)

func mcpLoopbackRedirect() string {
	return "http://" + mcpOAuthLoopbackHost + mcpOAuthCallbackPath
}

func (c MCPServerConfig) authKind() string {
	if c.OAuth != nil && (c.OAuth.AccessToken != "" || c.OAuth.RefreshToken != "") {
		return "oauth"
	}
	if len(c.Headers) > 0 {
		if _, ok := c.Headers["Authorization"]; ok && len(c.Headers) == 1 {
			return "bearer"
		}
		return "headers"
	}
	if len(c.Env) > 0 {
		return "env"
	}
	return ""
}

func (c MCPServerConfig) oauthState(now time.Time) string {
	if c.OAuth == nil {
		return ""
	}
	accessOK := c.OAuth.AccessToken != "" && (c.OAuth.ExpiresAt.IsZero() || now.Before(c.OAuth.ExpiresAt))
	if accessOK {
		return "signed_in"
	}
	// The access token is the short one. A refresh token is the grant the
	// user already gave, so the UI must not ask for a browser sign-in yet.
	if c.OAuth.RefreshToken != "" && c.OAuth.TokenURL != "" {
		return "signed_in"
	}
	if c.OAuth.RefreshToken != "" || c.OAuth.AccessToken != "" {
		return "expired"
	}
	return ""
}

// mcpOAuthRedirect picks the callback the browser can deliver to this process.
// A loopback page uses 127.0.0.1. A page on the server's own https address uses that address.
func mcpOAuthRedirect(pageOrigin, publicBase string) (string, error) {
	origin := strings.TrimSpace(pageOrigin)
	if origin == "" || origin == "null" || isLoopbackOrigin(origin) {
		return mcpLoopbackRedirect(), nil
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("sign-in needs the page address")
	}
	if u.Scheme == "https" {
		return strings.TrimRight(u.Scheme+"://"+u.Host, "/") + mcpOAuthCallbackPath, nil
	}
	pub, err := url.Parse(strings.TrimSpace(publicBase))
	if err == nil && pub.Scheme == "https" && strings.EqualFold(pub.Host, u.Host) {
		return strings.TrimRight(pub.Scheme+"://"+pub.Host, "/") + mcpOAuthCallbackPath, nil
	}
	return "", fmt.Errorf("sign-in from this address needs https on the server's own domain")
}

func isLoopbackOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	host := u.Hostname()
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
}

type mcpAuthServer struct {
	Issuer                string   `json:"issuer"`
	AuthorizationEndpoint string   `json:"authorization_endpoint"`
	TokenEndpoint         string   `json:"token_endpoint"`
	RegistrationEndpoint  string   `json:"registration_endpoint"`
	CodeChallengeMethods  []string `json:"code_challenge_methods_supported"`
	CIMDSupported         bool     `json:"client_id_metadata_document_supported"`
	ScopesSupported       []string `json:"scopes_supported"`
}

type mcpResourceMeta struct {
	Resource             string   `json:"resource"`
	AuthorizationServers []string `json:"authorization_servers"`
	Scopes               []string `json:"scopes_supported"`
	// ChallengeScope is the scope parameter of this attempt's 401 challenge.
	// It is not part of the metadata document.
	ChallengeScope string `json:"-"`
}

func mcpPKCE() (verifier, challenge string, err error) {
	buf := make([]byte, 32)
	if _, err = rand.Read(buf); err != nil {
		return "", "", err
	}
	verifier = base64.RawURLEncoding.EncodeToString(buf)
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

func mcpClientMetadata(publicBase string) ([]byte, error) {
	base := strings.TrimRight(strings.TrimSpace(publicBase), "/")
	id := base + mcpOAuthMetaPath
	redirects := []string{mcpLoopbackRedirect(), "http://localhost:53682" + mcpOAuthCallbackPath}
	if strings.HasPrefix(base, "https://") {
		redirects = append(redirects, base+mcpOAuthCallbackPath)
	}
	doc := map[string]any{
		"client_id":                  id,
		"client_name":                "Keimling",
		"redirect_uris":              redirects,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
	}
	return json.Marshal(doc)
}

func mcpApplicationType(redirect string) string {
	if isLoopbackOrigin(redirect) {
		return "native"
	}
	return "web"
}

type mcpOAuthFlow struct {
	Name        string
	RedirectURI string
	Verifier    string
	TokenURL    string
	ClientID    string
	Resource    string
	Scope       string
	Deadline    time.Time
}

var mcpOAuthFlows sync.Map

func mcpRememberFlow(state string, flow mcpOAuthFlow) {
	flow.Deadline = time.Now().Add(10 * time.Minute)
	mcpOAuthFlows.Store(state, flow)
}

func mcpTakeFlow(state string) (mcpOAuthFlow, bool) {
	v, ok := mcpOAuthFlows.LoadAndDelete(state)
	if !ok {
		return mcpOAuthFlow{}, false
	}
	flow := v.(mcpOAuthFlow)
	if time.Now().After(flow.Deadline) {
		return mcpOAuthFlow{}, false
	}
	return flow, true
}

func mcpFlowName(state string) string {
	v, ok := mcpOAuthFlows.Load(state)
	if !ok {
		return ""
	}
	return v.(mcpOAuthFlow).Name
}

func mcpDiscover(ctx context.Context, client *http.Client, resourceURL string) (mcpResourceMeta, mcpAuthServer, error) {
	var none mcpResourceMeta
	var as mcpAuthServer
	res, err := mcpFetchResourceMeta(ctx, client, resourceURL)
	if err != nil {
		return none, as, err
	}
	if len(res.AuthorizationServers) == 0 {
		return none, as, fmt.Errorf("the server did not name an authorization server")
	}
	var problems []string
	for _, issuer := range res.AuthorizationServers {
		cand, err := mcpFetchAuthServer(ctx, client, issuer)
		if err != nil {
			problems = append(problems, err.Error())
			continue
		}
		if !containsString(cand.CodeChallengeMethods, "S256") {
			problems = append(problems, issuer+": the authorization server does not advertise PKCE S256")
			continue
		}
		if cand.AuthorizationEndpoint == "" || cand.TokenEndpoint == "" {
			problems = append(problems, issuer+": the authorization server is missing an endpoint")
			continue
		}
		return res, cand, nil
	}
	return res, as, fmt.Errorf("no usable authorization server: %s", strings.Join(problems, "; "))
}

func mcpFetchResourceMeta(ctx context.Context, client *http.Client, resourceURL string) (mcpResourceMeta, error) {
	header, probeErr := mcpProbeResource(ctx, client, resourceURL)
	challengeScope := authParam(header, "scope")
	candidates := []string{}
	add := func(raw string) {
		if raw == "" {
			return
		}
		for _, existing := range candidates {
			if existing == raw {
				return
			}
		}
		candidates = append(candidates, raw)
	}
	if found := quotedParam(header, "resource_metadata"); found != "" {
		add(found)
	}
	// Path-based well-known URI, then the root well-known URI, per MCP spec.
	add(resourceMetadataURL("", resourceURL))
	add(resourceMetadataRootURL(resourceURL))
	var last error
	for _, raw := range candidates {
		meta, err := mcpGetJSON[mcpResourceMeta](ctx, client, raw)
		if err != nil {
			last = err
			continue
		}
		if len(meta.AuthorizationServers) == 0 {
			last = fmt.Errorf("metadata %s did not name an authorization server", raw)
			continue
		}
		meta.ChallengeScope = strings.TrimSpace(challengeScope)
		return meta, nil
	}
	if last == nil {
		last = probeErr
	}
	if last == nil {
		last = fmt.Errorf("no protected resource metadata")
	}
	return mcpResourceMeta{}, last
}

func candidatesFirst(list []string) string {
	if len(list) == 0 {
		return ""
	}
	return list[0]
}

func mcpProbeResource(ctx context.Context, client *http.Client, resourceURL string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, resourceURL, nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	return resp.Header.Get("WWW-Authenticate"), nil
}

// mcpSignInScope is the scope list for this sign-in attempt.
// A scope saved from an earlier sign-in is not used.
// The 401 challenge wins over scopes_supported, which can still name scopes the server no longer accepts.
func mcpSignInScope(res mcpResourceMeta, as mcpAuthServer) string {
	scope := strings.TrimSpace(res.ChallengeScope)
	if scope == "" {
		scope = strings.Join(res.Scopes, " ")
	}
	// Without offline_access most providers issue no refresh token, so the
	// sign-in would have to be repeated as soon as the access token expires.
	// Only asked for when the server lists it: an unknown scope is rejected.
	if !containsString(as.ScopesSupported, "offline_access") || containsString(strings.Fields(scope), "offline_access") {
		return scope
	}
	if scope == "" {
		return "offline_access"
	}
	return scope + " offline_access"
}

func resourceMetadataURL(wwwAuth, resourceURL string) string {
	if v := quotedParam(wwwAuth, "resource_metadata"); v != "" {
		return v
	}
	u, err := url.Parse(resourceURL)
	if err != nil {
		return resourceURL
	}
	path := strings.Trim(u.Path, "/")
	u.Path = "/.well-known/oauth-protected-resource"
	u.RawQuery = ""
	u.Fragment = ""
	if path != "" {
		u.Path += "/" + path
	}
	return u.String()
}

func resourceMetadataRootURL(resourceURL string) string {
	u, err := url.Parse(resourceURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	u.Path = "/.well-known/oauth-protected-resource"
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

func quotedParam(header, name string) string {
	key := strings.ToLower(name) + `="`
	lower := strings.ToLower(header)
	from := 0
	for {
		i := strings.Index(lower[from:], key)
		if i < 0 {
			return ""
		}
		i += from
		if i == 0 || !isNameChar(lower[i-1]) {
			rest := header[i+len(key):]
			j := strings.Index(rest, `"`)
			if j < 0 {
				return ""
			}
			return rest[:j]
		}
		from = i + len(key)
	}
}

func isNameChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

func authParam(header, name string) string {
	if v := quotedParam(header, name); v != "" {
		return v
	}
	key := strings.ToLower(name) + "="
	lower := strings.ToLower(header)
	from := 0
	for {
		i := strings.Index(lower[from:], key)
		if i < 0 {
			return ""
		}
		i += from
		if i == 0 || !isNameChar(lower[i-1]) {
			rest := strings.TrimSpace(header[i+len(key):])
			end := strings.IndexAny(rest, ", ")
			if end < 0 {
				return rest
			}
			return rest[:end]
		}
		from = i + len(key)
	}
}

// mcpAuthMetadataURLs follows the MCP authorization server discovery order:
// RFC 8414 path insertion, OIDC path insertion, then OIDC path appending.
func mcpAuthMetadataURLs(issuer string) []string {
	trimmed := strings.TrimRight(strings.TrimSpace(issuer), "/")
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return []string{
			trimmed + "/.well-known/oauth-authorization-server",
			trimmed + "/.well-known/openid-configuration",
		}
	}
	path := strings.TrimRight(u.Path, "/")
	if path == "" {
		return []string{
			trimmed + "/.well-known/oauth-authorization-server",
			trimmed + "/.well-known/openid-configuration",
		}
	}
	inserted := *u
	inserted.RawQuery = ""
	inserted.Fragment = ""
	inserted.Path = "/.well-known/oauth-authorization-server" + path
	oidcInserted := inserted
	oidcInserted.Path = "/.well-known/openid-configuration" + path
	return []string{
		inserted.String(),
		oidcInserted.String(),
		trimmed + "/.well-known/openid-configuration",
	}
}

func mcpFetchAuthServer(ctx context.Context, client *http.Client, issuer string) (mcpAuthServer, error) {
	raw := strings.TrimSpace(issuer)
	var problems []string
	for _, u := range mcpAuthMetadataURLs(raw) {
		as, err := mcpGetJSON[mcpAuthServer](ctx, client, u)
		if err != nil {
			problems = append(problems, err.Error())
			continue
		}
		if as.Issuer != raw {
			problems = append(problems, fmt.Sprintf("metadata %s has issuer %q, expected %q", u, as.Issuer, raw))
			continue
		}
		if as.AuthorizationEndpoint == "" {
			problems = append(problems, fmt.Sprintf("metadata %s did not name an authorization endpoint", u))
			continue
		}
		return as, nil
	}
	if len(problems) == 0 {
		return mcpAuthServer{}, fmt.Errorf("no authorization server metadata for %s", raw)
	}
	return mcpAuthServer{}, fmt.Errorf("authorization server metadata for %s: %s", raw, strings.Join(problems, "; "))
}

func mcpBodySnippet(b []byte) string {
	s := strings.Join(strings.Fields(string(b)), " ")
	r := []rune(s)
	if len(r) > 240 {
		return string(r[:240]) + "…"
	}
	return s
}

func mcpGetJSON[T any](ctx context.Context, client *http.Client, raw string) (T, error) {
	var out T
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return out, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return out, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return out, fmt.Errorf("metadata %s returned %d (%s): %s", raw, resp.StatusCode, resp.Header.Get("Content-Type"), mcpBodySnippet(body))
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return out, fmt.Errorf("metadata %s returned %s, not JSON (%s): %s", raw, resp.Header.Get("Content-Type"), err, mcpBodySnippet(body))
	}
	return out, nil
}

func mcpRegisterClient(ctx context.Context, client *http.Client, as mcpAuthServer, publicBase, redirect string, existingClient string) (string, error) {
	if strings.TrimSpace(existingClient) != "" {
		return existingClient, nil
	}
	pub := strings.TrimRight(strings.TrimSpace(publicBase), "/")
	if as.CIMDSupported && strings.HasPrefix(pub, "https://") {
		return pub + mcpOAuthMetaPath, nil
	}
	if as.RegistrationEndpoint == "" {
		return "", fmt.Errorf("this server has no way to register Keimling. Allow this callback URL: %s", redirect)
	}
	body := map[string]any{
		"client_name": "Keimling",
		"redirect_uris": []string{
			redirect,
		},
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
		"application_type":           mcpApplicationType(redirect),
	}
	if mcpApplicationType(redirect) == "native" {
		body["redirect_uris"] = []string{redirect, "http://localhost:53682" + mcpOAuthCallbackPath}
	}
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, as.RegistrationEndpoint, strings.NewReader(string(raw)))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("registration failed (%d): %s. Allow this callback URL: %s", resp.StatusCode, mcpBodySnippet(b), redirect)
	}
	var doc struct {
		ClientID string `json:"client_id"`
	}
	if err := json.Unmarshal(b, &doc); err != nil || doc.ClientID == "" {
		return "", fmt.Errorf("registration did not return a client id (%s): %s. Allow this callback URL: %s", resp.Header.Get("Content-Type"), mcpBodySnippet(b), redirect)
	}
	return doc.ClientID, nil
}

func mcpAuthorizeURL(as mcpAuthServer, clientID, redirect, challenge, state, resource, scope string) string {
	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", clientID)
	q.Set("redirect_uri", redirect)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	q.Set("state", state)
	if resource != "" {
		q.Set("resource", resource)
	}
	if scope != "" {
		q.Set("scope", scope)
	}
	// OpenID Connect Core 11: offline_access is ignored without consent.
	if containsString(strings.Fields(scope), "offline_access") {
		q.Set("prompt", "consent")
	}
	return as.AuthorizationEndpoint + "?" + q.Encode()
}

type mcpTokenSet struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	Scope        string `json:"scope"`
	Error        string `json:"error"`
	ErrorDesc    string `json:"error_description"`
}

func mcpExchangeCode(ctx context.Context, client *http.Client, tokenURL, clientID, redirect, verifier, code, resource string) (mcpTokenSet, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", redirect)
	form.Set("client_id", clientID)
	form.Set("code_verifier", verifier)
	if resource != "" {
		form.Set("resource", resource)
	}
	return mcpTokenPOST(ctx, client, tokenURL, form)
}

// mcpRefreshResource is the RFC 8707 resource of a refresh request. MCP wants
// it on every token request; Microsoft Entra v2 rejects it.
func mcpRefreshResource(tokenURL, resource string) string {
	if u, err := url.Parse(tokenURL); err == nil {
		switch u.Hostname() {
		case "login.microsoftonline.com", "login.microsoftonline.us", "login.partner.microsoftonline.cn":
			return ""
		}
		if strings.HasSuffix(u.Hostname(), ".ciamlogin.com") {
			return ""
		}
	}
	return resource
}

func mcpRefreshAccess(ctx context.Context, client *http.Client, tokenURL, clientID, refresh, scope, resource string) (mcpTokenSet, error) {
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", refresh)
	form.Set("client_id", clientID)
	if r := mcpRefreshResource(tokenURL, resource); r != "" {
		form.Set("resource", r)
	}
	if scope != "" {
		form.Set("scope", scope)
	}
	set, err := mcpTokenPOST(ctx, client, tokenURL, form)
	if err != nil && form.Has("resource") && strings.Contains(err.Error(), "invalid_target") {
		form.Del("resource")
		set, err = mcpTokenPOST(ctx, client, tokenURL, form)
	}
	if err != nil && scope != "" && mcpRefreshScopeRejected(err) {
		// A stored scope can be stale or differ from the granted scope. RFC 6749
		// allows omitting it, which asks for the original grant's scopes.
		delete(form, "scope")
		return mcpTokenPOST(ctx, client, tokenURL, form)
	}
	return set, err
}

func mcpRefreshScopeRejected(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "invalid_scope") || strings.Contains(msg, "not provided by refresh token")
}

func mcpTokenPOST(ctx context.Context, client *http.Client, tokenURL string, form url.Values) (mcpTokenSet, error) {
	var set mcpTokenSet
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return set, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return set, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = json.Unmarshal(b, &set)
	if set.Error != "" {
		msg := set.Error
		if set.ErrorDesc != "" {
			msg += ": " + set.ErrorDesc
		}
		return set, fmt.Errorf("token request failed (%d): %s", resp.StatusCode, msg)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || set.AccessToken == "" {
		return set, fmt.Errorf("token request failed (%d, %s): %s", resp.StatusCode, resp.Header.Get("Content-Type"), mcpBodySnippet(b))
	}
	return set, nil
}

func applyTokenSet(oauth *MCPOAuth, set mcpTokenSet, now time.Time) {
	oauth.AccessToken = set.AccessToken
	if set.RefreshToken != "" {
		oauth.RefreshToken = set.RefreshToken
	}
	if s := strings.TrimSpace(set.Scope); s != "" {
		// offline_access asks for the refresh token and is often not echoed.
		// Leaving it out of the next refresh can end the rotation.
		if containsString(strings.Fields(oauth.Scope), "offline_access") && !containsString(strings.Fields(s), "offline_access") {
			s += " offline_access"
		}
		oauth.Scope = s
	}
	// No lifetime in the answer means unknown: use the token until a call is
	// rejected instead of keeping an expiry that is already past and would make
	// every call refresh again.
	if set.ExpiresIn > 0 {
		oauth.ExpiresAt = now.Add(time.Duration(set.ExpiresIn) * time.Second)
	} else {
		oauth.ExpiresAt = time.Time{}
	}
}

func dialMCPConfig(cfg MCPServerConfig) MCPServerConfig {
	if cfg.OAuth == nil || cfg.OAuth.AccessToken == "" {
		return cfg
	}
	cfg.Headers = cloneHeaderMap(cfg.Headers)
	cfg.setBearer(cfg.OAuth.AccessToken)
	return cfg
}

func cloneHeaderMap(in map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range in {
		out[k] = v
	}
	return out
}

// oauthAccessDue reports that the short-lived access token is missing or
// inside the minute before it expires. A zero expiry means the server did
// not say, so the token is used until a call is rejected.
func oauthAccessDue(o *MCPOAuth, now time.Time) bool {
	if o == nil || o.AccessToken == "" {
		return true
	}
	if o.ExpiresAt.IsZero() {
		return false
	}
	return !now.Before(o.ExpiresAt.Add(-time.Minute))
}

func oauthCanRefresh(o *MCPOAuth) bool {
	return o != nil && o.RefreshToken != "" && o.TokenURL != ""
}

func prepareMCPConnection(ctx context.Context, name string, cfg MCPServerConfig) (MCPServerConfig, error) {
	return prepareMCPConnectionMode(ctx, name, cfg, false)
}

// prepareMCPConnectionMode renews the access token when it is due. force
// renews even when the stored expiry is still in the future, which is how a
// rejected call is handled.
func prepareMCPConnectionMode(ctx context.Context, name string, cfg MCPServerConfig, force bool) (MCPServerConfig, error) {
	if cfg.OAuth == nil || (cfg.OAuth.AccessToken == "" && cfg.OAuth.RefreshToken == "") {
		return cfg, nil
	}
	if (force || oauthAccessDue(cfg.OAuth, time.Now())) && oauthCanRefresh(cfg.OAuth) {
		renewed, err := refreshMCPSignIn(ctx, name, cfg)
		if err != nil {
			return renewed, err
		}
		cfg = renewed
	}
	return dialMCPConfig(cfg), nil
}

// refreshMCPSignIn renews the tokens under the file lock. The caller's config
// may be older than the file: the stored tokens win, and a token that someone
// else just renewed is used as it is.
func refreshMCPSignIn(ctx context.Context, name string, cfg MCPServerConfig) (MCPServerConfig, error) {
	unlock, err := lockUserMCP()
	if err != nil {
		return cfg, err
	}
	defer unlock()
	servers, err := readMCPFile(defaultUserMCPPath())
	if err != nil {
		return cfg, err
	}
	stored, found := servers[name]
	found = found && stored.URL == cfg.URL
	had := *cfg.OAuth
	if found {
		if stored.OAuth == nil {
			cfg.OAuth = nil // signed out meanwhile
			return cfg, nil
		}
		had = *stored.OAuth
	}
	now := time.Now()
	newer := had.AccessToken != cfg.OAuth.AccessToken || had.RefreshToken != cfg.OAuth.RefreshToken
	oauth := had
	cfg.OAuth = &oauth
	if newer && !oauthAccessDue(&oauth, now) {
		return cfg, nil
	}
	if !oauthCanRefresh(&oauth) {
		return cfg, fmt.Errorf("sign-in expired")
	}
	// A cancelled request must not drop the answer: the provider has already
	// replaced the refresh token by then.
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mcpRefreshTimeout)
	defer cancel()
	set, err := mcpRefreshAccess(rctx, http.DefaultClient, oauth.TokenURL, oauth.ClientID, oauth.RefreshToken, oauth.Scope, oauth.Resource)
	if err != nil {
		return cfg, fmt.Errorf("sign-in expired: %w", err)
	}
	applyTokenSet(&oauth, set, now)
	save := cfg
	if found {
		save = stored
		save.OAuth = &oauth
	}
	if save.Headers != nil {
		save.Headers = cloneHeaderMap(save.Headers)
		delete(save.Headers, "Authorization")
	}
	if err := upsertUserMCPServerLocked(name, save); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if strings.EqualFold(s, want) {
			return true
		}
	}
	return false
}

var (
	mcpLoopbackOnce sync.Once
	mcpLoopbackErr  error
)

func startMCPSignIn(ctx context.Context, client *http.Client, name, resourceURL, pageOrigin, publicBase string, existing *MCPOAuth) (string, error) {
	redirect, err := mcpOAuthRedirect(pageOrigin, publicBase)
	if err != nil {
		return "", err
	}
	res, as, err := mcpDiscover(ctx, client, resourceURL)
	if err != nil {
		return "", err
	}
	prev := ""
	if existing != nil {
		prev = existing.ClientID
	}
	clientID, err := mcpRegisterClient(ctx, client, as, publicBase, redirect, prev)
	if err != nil {
		return "", err
	}
	verifier, challenge, err := mcpPKCE()
	if err != nil {
		return "", err
	}
	stateBuf := make([]byte, 32)
	if _, err := rand.Read(stateBuf); err != nil {
		return "", err
	}
	state := base64.RawURLEncoding.EncodeToString(stateBuf)
	scope := mcpSignInScope(res, as)
	resource := res.Resource
	if resource == "" {
		resource = resourceURL
	}
	mcpRememberFlow(state, mcpOAuthFlow{
		Name:        name,
		RedirectURI: redirect,
		Verifier:    verifier,
		TokenURL:    as.TokenEndpoint,
		ClientID:    clientID,
		Resource:    resource,
		Scope:       scope,
	})
	return mcpAuthorizeURL(as, clientID, redirect, challenge, state, resource, scope), nil
}

func finishMCPSignIn(ctx context.Context, client *http.Client, state, code, configPath string) (string, error) {
	flow, ok := mcpTakeFlow(state)
	if !ok {
		return "", fmt.Errorf("sign-in expired")
	}
	set, err := mcpExchangeCode(ctx, client, flow.TokenURL, flow.ClientID, flow.RedirectURI, flow.Verifier, code, flow.Resource)
	if err != nil {
		return flow.Name, err
	}
	servers := LoadMCPServerConfigs(configPath)
	base := servers[flow.Name]
	if strings.TrimSpace(base.URL) == "" {
		return flow.Name, fmt.Errorf("server %q was not saved", flow.Name)
	}
	if base.OAuth == nil {
		base.OAuth = &MCPOAuth{}
	}
	base.OAuth.ClientID = flow.ClientID
	base.OAuth.TokenURL = flow.TokenURL
	base.OAuth.Resource = flow.Resource
	base.OAuth.Scope = flow.Scope
	applyTokenSet(base.OAuth, set, time.Now())
	if err := UpsertUserMCPServer(flow.Name, base); err != nil {
		return flow.Name, err
	}
	return flow.Name, nil
}

func ensureMCPLoopback(handler http.Handler) error {
	mcpLoopbackOnce.Do(func() {
		ln, err := net.Listen("tcp", mcpOAuthLoopbackHost)
		if err != nil {
			mcpLoopbackErr = fmt.Errorf("oauth callback port 53682 is in use")
			return
		}
		srv := &http.Server{Handler: handler}
		go func() { _ = srv.Serve(ln) }()
	})
	return mcpLoopbackErr
}
