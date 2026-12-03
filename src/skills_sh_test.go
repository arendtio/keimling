package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSearchSkillsShKeepsOnlyUsableHits(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/search" || r.URL.Query().Get("q") != "pdf" {
			t.Errorf("unexpected request %s", r.URL.String())
		}
		_, _ = w.Write([]byte(`{"skills":[
			{"source":"acme/skills","skillId":"pdf-forms","installs":42},
			{"source":"acme/skills","skillId":"Bad Name"},
			{"source":"not a repo","skillId":"pdf"},
			{"source":"","skillId":"pdf"}
		]}`))
	}))
	defer srv.Close()
	old := skillsShAPI
	skillsShAPI = srv.URL
	defer func() { skillsShAPI = old }()

	hits, err := searchSkillsSh(context.Background(), "pdf", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Skill != "pdf-forms" || hits[0].Installs != 42 {
		t.Fatalf("hits %+v", hits)
	}
	if out := formatSkillHits(hits); out != "acme/skills@pdf-forms (42 installs)" {
		t.Fatalf("out %q", out)
	}
}

func TestOrderSkillDirsPrefersTheSkillName(t *testing.T) {
	got := orderSkillDirs([]string{"tools/pdf/forms", "skills/pdf", "vendor/other/pdf-tools"}, "pdf")
	if len(got) != 3 || got[0] != "skills/pdf" {
		t.Fatalf("got %v", got)
	}
	if strings.Contains(got[0], "vendor") {
		t.Fatalf("got %v", got)
	}
}

func TestSkillsShSkillURLRejectsBadInput(t *testing.T) {
	if _, err := skillsShSkillURL(context.Background(), "acme/skills", "../etc"); err == nil {
		t.Fatal("expected invalid skill name to fail")
	}
	if _, err := skillsShSkillURL(context.Background(), "acme", "pdf"); err == nil {
		t.Fatal("expected invalid source to fail")
	}
}

// A skill install writes files from the web, so it always asks; a search is free.
func TestSkillSearchAndInstallGates(t *testing.T) {
	install := `{"preview_id":"abc","scope":"user"}`
	for _, mode := range []string{"ask", "auto"} {
		if g := gateToolCall(false, mode, "install_skill", install, false); !g.Ask {
			t.Fatalf("%s: install_skill should ask: %+v", mode, g)
		}
		// An agent in auto sends it to the reviewer, which is a question too.
		if g := gateToolCall(true, mode, "install_skill", install, false); g.Allow {
			t.Fatalf("%s agent: install_skill must not run unattended: %+v", mode, g)
		}
		if g := gateToolCall(false, mode, "preview_skill", `{"source":"acme/skills","skill":"pdf"}`, false); !g.Allow {
			t.Fatalf("%s: preview_skill only downloads into the cache: %+v", mode, g)
		}
		if g := gateToolCall(false, mode, "search_skills", `{"query":"pdf","limit":5}`, false); !g.Allow {
			t.Fatalf("%s: search_skills should run: %+v", mode, g)
		}
	}
}

// An installed skill must stay off: the user, not the model, turns it on.
func TestInstallSkillToolLeavesTheSkillOff(t *testing.T) {
	withTempAgentHomes(t)
	home := t.TempDir()
	setTestHome(t, home)

	mux := http.NewServeMux()
	mux.HandleFunc("/SKILL.md", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("---\nname: staged-skill\ndescription: Staged skill for the install-off test.\n---\nBody.\n"))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	hub := ensureCLISkillPreviews()
	prev, err := StageSkillPreview(context.Background(), hub, srv.URL+"/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{Cfg: Config{ConfigPath: filepath.Join(home, "config.json")}}
	if err := os.WriteFile(a.Cfg.ConfigPath, []byte(`{"skills":{"seeded":true,"auto_enable_new":true,"enabled":[]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	out := a.installSkillTool(context.Background(), `{"preview_id":"`+prev.ID+`","scope":"user"}`)
	if !strings.Contains(out, "NOT active") {
		t.Fatalf("out %q", out)
	}
	if a.skillEnabled("staged-skill") {
		t.Fatal("installed skill must stay off even with auto_enable_new on")
	}
	if !strings.Contains(a.installSkillTool(context.Background(), `{"preview_id":"nope","scope":"user"}`), "unknown preview_id") {
		t.Fatal("an unknown preview must not install anything")
	}
}

// Settings → Skills can turn the whole skills.sh feature off.
func TestSkillMarketToolsAreHiddenWhenOff(t *testing.T) {
	on := (&Agent{}).chatExtraTools()
	off := (&Agent{Cfg: Config{SkillsOff: true}}).chatExtraTools()
	has := func(tools []map[string]any) map[string]bool {
		names := map[string]bool{}
		for _, tool := range tools {
			if name, _ := tool["name"].(string); name != "" {
				names[name] = true
			}
		}
		return names
	}
	if !has(on)["search_skills"] || !has(on)["preview_skill"] || !has(on)["install_skill"] {
		t.Fatalf("tools missing while on: %v", has(on))
	}
	if has(off)["search_skills"] || has(off)["preview_skill"] || has(off)["install_skill"] {
		t.Fatalf("tools offered while off: %v", has(off))
	}
	if got := off[0]["name"]; got == nil {
		t.Fatal("the other extra tools must stay")
	}
	if out := (&Agent{Cfg: Config{SkillsOff: true}}).searchSkillsTool(`{"query":"pdf","limit":1}`); !strings.Contains(out, "off") {
		t.Fatalf("out %q", out)
	}
}
