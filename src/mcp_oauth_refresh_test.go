package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/server"
	"github.com/mark3labs/mcp-go/server/servertest"
)

// rotatingTokens revokes on reuse, as providers with rotation do.
func rotatingTokens(t *testing.T) (*httptest.Server, *int) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var mu sync.Mutex
	n, current := 0, "r0"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.FormValue("refresh_token") != current {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		n++
		current = "r1"
		_ = json.NewEncoder(w).Encode(mcpTokenSet{AccessToken: "fresh", RefreshToken: current, ExpiresIn: 3600})
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

func TestConcurrentStaleCallersRefreshOnce(t *testing.T) {
	tokens, n := rotatingTokens(t)
	cfg := MCPServerConfig{URL: "https://mcp.example/mcp", OAuth: &MCPOAuth{TokenURL: tokens.URL, RefreshToken: "r0"}}
	if err := UpsertUserMCPServer("demo", cfg); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := prepareMCPConnection(context.Background(), "demo", cfg)
			if err != nil || got.Headers["Authorization"] != "Bearer fresh" {
				t.Errorf("%v %v", got.Headers, err)
			}
		}()
	}
	wg.Wait()
	if *n != 1 {
		t.Fatalf("refreshes %d", *n)
	}
}

func TestRejectedAccessTokenIsRefreshedOnConnect(t *testing.T) {
	tokens, n := rotatingTokens(t)
	upstream := servertest.NewTestStreamableHTTPServer(server.NewMCPServer("auth", "1.0.0", server.WithToolCapabilities(true)))
	defer upstream.Close()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fresh" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mcpAuthProxy(upstream.URL, "Bearer fresh", nil).ServeHTTP(w, r)
	}))
	defer proxy.Close()
	cfg := MCPServerConfig{URL: proxy.URL, Type: "http", OAuth: &MCPOAuth{TokenURL: tokens.URL, RefreshToken: "r0", AccessToken: "revoked"}}
	if err := UpsertUserMCPServer("demo", cfg); err != nil {
		t.Fatal(err)
	}
	m := NewMCPManager()
	defer m.Close()
	m.ConnectAll(context.Background(), map[string]MCPServerConfig{"demo": cfg})
	if st := m.Status(); len(st) != 1 || st[0].Status != "connected" || *n != 1 {
		t.Fatalf("%+v refreshes %d", st, *n)
	}
}

func TestProjectEntryKeepsUserSignIn(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	t.Chdir(dir)
	url := "https://mcp.example/mcp"
	if err := UpsertUserMCPServer("demo", MCPServerConfig{URL: url, OAuth: &MCPOAuth{RefreshToken: "r"}}); err != nil {
		t.Fatal(err)
	}
	if err := writeMCPFile(filepath.Join(dir, ".keimling", "mcp.json"), map[string]MCPServerConfig{"demo": {URL: url}}); err != nil {
		t.Fatal(err)
	}
	if got := LoadMCPServerConfigs("")["demo"].OAuth; got == nil || got.RefreshToken != "r" {
		t.Fatalf("oauth %#v", got)
	}
	if _, err := os.Stat(defaultUserMCPPath() + ".lock"); !os.IsNotExist(err) {
		t.Fatal("lock file left behind")
	}
}

func TestRefreshResourceParameter(t *testing.T) {
	if got := mcpRefreshResource("https://login.microsoftonline.com/t/oauth2/v2.0/token", "r"); got != "" {
		t.Fatal(got)
	}
	if got := mcpRefreshResource("https://auth.example/token", "r"); got != "r" {
		t.Fatal(got)
	}
}

func TestOfflineAccessSurvivesRefreshAndAsksConsent(t *testing.T) {
	o := &MCPOAuth{Scope: "read offline_access"}
	applyTokenSet(o, mcpTokenSet{AccessToken: "a", Scope: "read"}, time.Now())
	if o.Scope != "read offline_access" {
		t.Fatal(o.Scope)
	}
	u := mcpAuthorizeURL(mcpAuthServer{}, "c", "r", "x", "s", "", o.Scope)
	if !strings.Contains(u, "prompt=consent") {
		t.Fatal(u)
	}
}
