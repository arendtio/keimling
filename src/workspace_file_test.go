package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspaceFileTextPreview(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	content := "<b>file contents, not markup</b>\n"
	path := filepath.Join(outside, "source file.html")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, filepath.Join(root, "linked file.html")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "source file.html"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &appServer{secret: "test-auth", agent: &Agent{Cfg: Config{WorkspaceRoot: root, WorkspaceID: "ws"}}}
	handler := s.requireSecret(http.HandlerFunc(s.handleWorkspaceFile))
	for _, tc := range []struct {
		path, workspace string
		auth            bool
		want            int
	}{
		{"linked file.html", "ws", true, http.StatusOK},
		{filepath.Join(root, "source file.html"), "ws", true, http.StatusOK},
		{"linked file.html", "ws", false, http.StatusUnauthorized},
		{"linked file.html", "other", true, http.StatusConflict},
		{"../" + filepath.Base(outside) + "/source file.html", "ws", true, http.StatusForbidden},
		{path, "ws", true, http.StatusForbidden},
		{".", "ws", true, http.StatusNotFound},
		{"missing.go", "ws", true, http.StatusNotFound},
	} {
		t.Run(tc.path+"/"+tc.workspace+"/"+http.StatusText(tc.want), func(t *testing.T) {
			query := url.Values{"path": {tc.path}, "preview": {"1"}, "workspace": {tc.workspace}}
			req := httptest.NewRequest(http.MethodGet, "/api/workspace-file?"+query.Encode(), nil)
			if tc.auth {
				req.Header.Set("Authorization", "Bearer test-auth")
			}
			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, req)
			if rr.Code != tc.want {
				t.Fatalf("status %d, want %d: %s", rr.Code, tc.want, rr.Body.String())
			}
			if rr.Code == http.StatusOK && (rr.Header().Get("Content-Type") != "text/plain; charset=utf-8" || rr.Body.String() != content) {
				t.Fatalf("expected plain text preview, got %v: %s", rr.Header(), rr.Body.String())
			}
		})
	}
}

func TestWorkspaceFileServesInlineRangeAndDownload(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "generated", "audio.mp3")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	content := []byte("ID3hello-audio")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	s := &appServer{agent: &Agent{Cfg: Config{WorkspaceRoot: root}}}

	get := func(query string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/workspace-file?"+query, nil)
		rr := httptest.NewRecorder()
		s.handleWorkspaceFile(rr, req)
		return rr
	}

	rr := get("path=" + url.QueryEscape(path))
	if rr.Code != http.StatusOK {
		t.Fatalf("inline status %d: %s", rr.Code, rr.Body.String())
	}
	if rr.Body.String() != string(content) {
		t.Fatalf("body %q", rr.Body.String())
	}
	if got := rr.Header().Get("Content-Type"); !strings.HasPrefix(got, "audio/mpeg") {
		t.Fatalf("content type %q", got)
	}
	if got := rr.Header().Get("Content-Disposition"); !strings.HasPrefix(got, "inline") {
		t.Fatalf("disposition %q", got)
	}

	rr = get("path=" + url.QueryEscape(path) + "&download=1")
	if rr.Code != http.StatusOK {
		t.Fatalf("download status %d", rr.Code)
	}
	if got := rr.Header().Get("Content-Disposition"); !strings.HasPrefix(got, "attachment") || !strings.Contains(got, "audio.mp3") {
		t.Fatalf("download disposition %q", got)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/workspace-file?path="+url.QueryEscape(path), nil)
	req.Header.Set("Range", "bytes=0-2")
	rangeRR := httptest.NewRecorder()
	s.handleWorkspaceFile(rangeRR, req)
	if rangeRR.Code != http.StatusPartialContent {
		t.Fatalf("range status %d: %s", rangeRR.Code, rangeRR.Body.String())
	}
	if rangeRR.Body.String() != "ID3" {
		t.Fatalf("range body %q", rangeRR.Body.String())
	}
	if got := rangeRR.Header().Get("Content-Range"); !strings.HasPrefix(got, "bytes 0-2/") {
		t.Fatalf("content range %q", got)
	}

	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if rr := get("path=" + url.QueryEscape(outside)); rr.Code != http.StatusForbidden {
		t.Fatalf("outside path status %d", rr.Code)
	}
	if rr := get("path=" + url.QueryEscape(filepath.Join(root, "generated", "missing.png"))); rr.Code != http.StatusNotFound {
		t.Fatalf("missing status %d", rr.Code)
	}
	if rr := get("path="); rr.Code != http.StatusBadRequest {
		t.Fatalf("empty path status %d", rr.Code)
	}
}
