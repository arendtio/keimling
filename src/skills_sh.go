package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
)

// skills.sh is a public Agent Skills directory. Its search API needs no key;
// an install goes through the skill's GitHub repository.
var skillsShAPI = "https://skills.sh"

var githubRepoRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// skillMarketToolDefs are the skills.sh tools. Settings can turn the whole
// market off, so they are not part of the base definitions.
func skillMarketToolDefs() []map[string]any {
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	return []map[string]any{
		toolDef("search_skills", "Search the public skills.sh directory for Agent Skills by keyword. Use before installing one when the user asks for a skill by topic. Each hit is \"owner/repo@skill\"; pass those two parts to preview_skill. Installs counts say how widely a skill is used.", map[string]any{"query": str("Search words, for example react performance or pdf"), "limit": map[string]any{"type": "integer", "description": "How many hits to return, 1-25; 0 means 10"}}, "query", "limit"),
		toolDef("preview_skill", "Download one skills.sh skill into the preview cache without installing it and return its SKILL.md, file list, and an advisory AI safety review. Show the user that content and get their agreement before install_skill.", map[string]any{"source": str("GitHub repository from search_skills, owner/repo"), "skill": str("Skill directory name from search_skills")}, "source", "skill"),
		toolDef("install_skill", "Install a skill that preview_skill staged (preview_id). It stays turned off: the user reads it and turns it on in Settings → Skills. The call needs the user's approval and writes files, so never install a skill the user did not ask for.", map[string]any{"preview_id": str("preview_id from preview_skill"), "scope": str("user or project; empty means user")}, "preview_id", "scope"),
	}
}

// skillsShHit is one search result: owner/repo plus the skill directory name.
type skillsShHit struct {
	Source   string `json:"source"`
	Skill    string `json:"skillId"`
	Installs int    `json:"installs"`
}

func searchSkillsSh(ctx context.Context, query string, limit int) ([]skillsShHit, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, fmt.Errorf("empty query")
	}
	if limit < 1 || limit > 25 {
		limit = 10
	}
	endpoint := fmt.Sprintf("%s/api/search?q=%s&limit=%d", skillsShAPI, url.QueryEscape(query), limit)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "keimling-skills/1.0")
	client := &http.Client{Timeout: 20 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 2<<20))
	if res.StatusCode/100 != 2 {
		return nil, fmt.Errorf("skills.sh HTTP %d: %s", res.StatusCode, truncate(string(body), 200))
	}
	var payload struct {
		Skills []skillsShHit `json:"skills"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	out := make([]skillsShHit, 0, len(payload.Skills))
	for _, hit := range payload.Skills {
		// A hit is usable only when both halves form a safe GitHub path.
		hit.Source = strings.TrimSpace(hit.Source)
		hit.Skill = strings.TrimSpace(hit.Skill)
		if !githubRepoRe.MatchString(hit.Source) || !skillNameRe.MatchString(hit.Skill) {
			continue
		}
		out = append(out, hit)
	}
	return out, nil
}

// skillsShSkillURL turns a skills.sh hit into the raw SKILL.md URL of the
// skill directory named like the skill, so preview and install share one path.
func skillsShSkillURL(ctx context.Context, source, skill string) (string, error) {
	source = strings.TrimSpace(source)
	skill = strings.TrimSpace(skill)
	if !githubRepoRe.MatchString(source) {
		return "", fmt.Errorf("source must be owner/repo, got %q", source)
	}
	if !skillNameRe.MatchString(skill) {
		return "", fmt.Errorf("invalid skill name %q", skill)
	}
	owner, repo, _ := strings.Cut(source, "/")
	dirs, err := githubSkillDirs(ctx, githubSkillLoc{Owner: owner, Repo: repo, Ref: "HEAD"})
	if err != nil {
		return "", err
	}
	if len(dirs) == 0 {
		return "", fmt.Errorf("no SKILL.md in %s", source)
	}
	for _, dir := range orderSkillDirs(dirs, skill) {
		if dir == skill || strings.HasSuffix(dir, "/"+skill) {
			return githubSkillLoc{Owner: owner, Repo: repo, Ref: "HEAD", Dir: dir}.rawFile("SKILL.md"), nil
		}
	}
	return "", fmt.Errorf("no skill directory %q in %s (have %s)", skill, source, strings.Join(orderSkillDirs(dirs, skill), ", "))
}

// orderSkillDirs tries the directory named like the skill first, then the
// shortest paths, so one repository with many skills stays cheap to search.
func orderSkillDirs(dirs []string, skill string) []string {
	out := append([]string(nil), dirs...)
	sort.SliceStable(out, func(i, j int) bool {
		mi := out[i] == skill || strings.HasSuffix(out[i], "/"+skill)
		mj := out[j] == skill || strings.HasSuffix(out[j], "/"+skill)
		if mi != mj {
			return mi
		}
		return len(out[i]) < len(out[j])
	})
	if len(out) > 8 {
		out = out[:8]
	}
	return out
}

func formatSkillHits(hits []skillsShHit) string {
	if len(hits) == 0 {
		return "no skills.sh result"
	}
	var b strings.Builder
	for _, hit := range hits {
		fmt.Fprintf(&b, "%s@%s (%d installs)\n", hit.Source, hit.Skill, hit.Installs)
	}
	return strings.TrimRight(b.String(), "\n")
}

func (a *Agent) searchSkillsTool(argsJSON string) string {
	if a.Cfg.SkillsOff {
		return "skills.sh is off in Settings"
	}
	var x struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if err := decodeArgs(argsJSON, &x); err != nil {
		return "search_skills: " + err.Error()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	hits, err := searchSkillsSh(ctx, x.Query, x.Limit)
	if err != nil {
		return "search_skills: " + err.Error()
	}
	a.println("⌕ skills.sh: " + strings.TrimSpace(x.Query))
	return formatSkillHits(hits)
}

// previewSkillTool stages a skills.sh skill in the preview cache and returns
// what the user must see before anything is written into a skill directory.
func (a *Agent) previewSkillTool(ctx context.Context, argsJSON string) string {
	if a.Cfg.SkillsOff {
		return "skills.sh is off in Settings"
	}
	var x struct {
		Source string `json:"source"`
		Skill  string `json:"skill"`
	}
	if err := decodeArgs(argsJSON, &x); err != nil {
		return "preview_skill: " + err.Error()
	}
	rawURL, err := skillsShSkillURL(ctx, x.Source, x.Skill)
	if err != nil {
		return "preview_skill: " + err.Error()
	}
	prev, err := StageSkillPreview(ctx, ensureCLISkillPreviews(), rawURL)
	if err != nil {
		return "preview_skill: " + err.Error()
	}
	a.println("\033[35m◇ Skill preview\033[0m " + prev.Skill.Name)
	body, _ := ReadSkillPreviewFile(prev, "SKILL.md", 12_000)
	return fmt.Sprintf("preview_id: %s\nskill %q from %s@%s (nothing installed yet)\n%s\n%s\n\nShow the user this SKILL.md and the file list, then install with install_skill once they agree.\n\n--- SKILL.md ---\n%s",
		prev.ID, prev.Skill.Name, x.Source, x.Skill,
		a.reviewStagedSkill(ctx, prev), skillFileList(prev), body)
}

// installSkillTool installs one staged preview and leaves it turned off: only
// the user turns a skill on, after reading it.
func (a *Agent) installSkillTool(ctx context.Context, argsJSON string) string {
	if a.Cfg.SkillsOff {
		return "skills.sh is off in Settings"
	}
	var x struct {
		PreviewID string `json:"preview_id"`
		Scope     string `json:"scope"`
	}
	if err := decodeArgs(argsJSON, &x); err != nil {
		return "install_skill: " + err.Error()
	}
	prev := ensureCLISkillPreviews().Get(x.PreviewID)
	if prev == nil {
		return "install_skill: unknown preview_id; call preview_skill first"
	}
	scope := SkillScopeUser
	if x.Scope == "project" {
		scope = SkillScopeProject
	}
	cwd, _ := os.Getwd()
	sk, err := InstallSkillFromPreview(prev, scope, cwd)
	if err != nil {
		return "install_skill: " + err.Error()
	}
	a.refreshSkills()
	note := ""
	if err := a.setSkillEnabled(sk.Name, false); err != nil {
		note = " (" + err.Error() + ")"
	}
	a.println("\033[35m◇ Skill installed (off)\033[0m " + sk.Name)
	return fmt.Sprintf("installed skill %q -> %s, NOT active%s\nIt stays out of the prompt until the user turns it on in Settings → Skills.", sk.Name, sk.Root, note)
}

// reviewStagedSkill runs the advisory review when a review model is available.
func (a *Agent) reviewStagedSkill(ctx context.Context, prev *SkillPreview) string {
	if a == nil {
		return "no AI review: no model client"
	}
	model := a.auxiliaryModel(auxReview)
	client := a.sideClient(model)
	if client == nil {
		return "no AI review: no model client"
	}
	rev, err := ReviewSkillPreview(ctx, client, model, prev)
	if err != nil {
		return "no AI review: " + err.Error()
	}
	var b strings.Builder
	fmt.Fprintf(&b, "AI review: risk %s, ok_to_install=%v\n%s", rev.RiskLevel, rev.OKToInstall, rev.Summary)
	for _, c := range rev.Concerns {
		b.WriteString("\n- concern: " + c)
	}
	for _, d := range rev.Dependencies {
		b.WriteString("\n- needs: " + d)
	}
	return b.String()
}

func skillFileList(prev *SkillPreview) string {
	var b strings.Builder
	fmt.Fprintf(&b, "files (%d):", len(prev.Files))
	for _, f := range prev.Files {
		fmt.Fprintf(&b, "\n- %s (%d bytes)", f.Path, f.Size)
	}
	return b.String()
}
