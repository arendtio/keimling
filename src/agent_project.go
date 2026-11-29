package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// A project keeps its agent definitions in the repository:
//
//	.agents/<role>/AGENT.md    YAML frontmatter plus the instructions as body
//	.agents/<role>/tests.json  optional, a []DefinitionTest
//
// The directory name is the definition id and the role name, so peers and teams
// can refer to it from outside without a generated id. A definition under
// .agents/ wins over one with the same id under the user config directory.
func projectAgentsDir(root string) string {
	root = strings.TrimSpace(root)
	if root == "" {
		return ""
	}
	return filepath.Join(root, ".agents")
}

const projectAgentFile = "AGENT.md"

// agentFileFront is the machine part of a project definition. The Markdown body
// below the frontmatter is the instruction text.
type agentFileFront struct {
	Name          string   `yaml:"name"`
	Description   string   `yaml:"description"`
	Model         string   `yaml:"model"`
	Mode          string   `yaml:"mode"`
	ReviewPrompt  string   `yaml:"review_prompt"`
	SpendLimitUSD *float64 `yaml:"spend_limit_usd"`
	// Tools absent grants every tool, as a saved definition with no choice does.
	Tools      *[]string `yaml:"tools"`
	Peers      []string  `yaml:"peers"`
	Skills     []string  `yaml:"skills"`
	MCPServers []string  `yaml:"mcp_servers"`
}

// splitAgentFile returns the frontmatter text and the body.
func splitAgentFile(raw string) (front, body string, err error) {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	rest := strings.TrimSpace(raw)
	if !strings.HasPrefix(rest, "---") {
		return "", "", fmt.Errorf("%s needs YAML frontmatter", projectAgentFile)
	}
	rest = strings.TrimPrefix(rest, "---")
	rest = strings.TrimPrefix(rest, "\n")
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return "", "", fmt.Errorf("%s frontmatter is not closed", projectAgentFile)
	}
	return rest[:end], rest[end+len("\n---"):], nil
}

// readProjectAgentRecipe reads one role from the repository.
func readProjectAgentRecipe(root, role string) (AgentRecipe, error) {
	role = strings.TrimSpace(role)
	var r AgentRecipe
	if role == "" {
		return r, fmt.Errorf("agent role required")
	}
	dir := filepath.Join(projectAgentsDir(root), role)
	b, err := os.ReadFile(filepath.Join(dir, projectAgentFile))
	if err != nil {
		return r, err
	}
	front, body, err := splitAgentFile(string(b))
	if err != nil {
		return r, fmt.Errorf("%s: %w", filepath.Join(dir, projectAgentFile), err)
	}
	var f agentFileFront
	if err := yaml.Unmarshal([]byte(front), &f); err != nil {
		return r, fmt.Errorf("%s: %w", filepath.Join(dir, projectAgentFile), err)
	}
	mode, err := normalizeAgentMode(f.Mode)
	if err != nil {
		return r, fmt.Errorf("%s: %w", filepath.Join(dir, projectAgentFile), err)
	}
	instructions := strings.TrimSpace(body)
	if instructions == "" {
		instructions = defaultAgentInstructions
	}
	name := strings.TrimSpace(f.Name)
	if name == "" {
		name = role
	}
	r = AgentRecipe{
		ID:            role,
		Name:          name,
		Instructions:  instructions,
		Model:         strings.TrimSpace(f.Model),
		Mode:          mode,
		ReviewPrompt:  strings.TrimSpace(f.ReviewPrompt),
		SpendLimitUSD: f.SpendLimitUSD,
		Tools:         f.Tools,
		Peers:         cleanList(f.Peers),
		Skills:        cleanList(f.Skills),
		MCPServers:    cleanList(f.MCPServers),
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "tests.json")); err == nil {
		var tests []DefinitionTest
		if err := json.Unmarshal(raw, &tests); err != nil {
			return r, fmt.Errorf("%s: %w", filepath.Join(dir, "tests.json"), err)
		}
		r.Tests = tests
	}
	return r, nil
}

func cleanList(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// listProjectAgentRecipes reads every role directory. A directory without a
// readable AGENT.md is skipped, not fatal: a half-written role must not hide the
// other roles.
func listProjectAgentRecipes(root string) []AgentRecipe {
	dir := projectAgentsDir(root)
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []AgentRecipe
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		r, err := readProjectAgentRecipe(root, e.Name())
		if err != nil {
			continue
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// listAgentRecipesFor merges both scopes, the repository winning on an id clash.
func listAgentRecipesFor(root string) ([]AgentRecipe, error) {
	cfg, err := listAgentRecipes()
	if err != nil {
		return nil, err
	}
	project := listProjectAgentRecipes(root)
	if len(project) == 0 {
		return cfg, nil
	}
	seen := map[string]bool{}
	for _, r := range project {
		seen[strings.ToLower(r.ID)] = true
	}
	out := append([]AgentRecipe{}, project...)
	for _, r := range cfg {
		if seen[strings.ToLower(r.ID)] {
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

// resolveAgentRecipeFor resolves an id or a unique name across both scopes.
func resolveAgentRecipeFor(root, ref string) (AgentRecipe, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return AgentRecipe{}, fmt.Errorf("definition required")
	}
	if projectAgentsDir(root) != "" {
		if r, err := readProjectAgentRecipe(root, ref); err == nil {
			return r, nil
		}
	}
	if r, err := readAgentRecipe(ref); err == nil {
		return r, nil
	}
	list, err := listAgentRecipesFor(root)
	if err != nil {
		return AgentRecipe{}, err
	}
	var hits []AgentRecipe
	for _, r := range list {
		if r.Name == ref {
			hits = append(hits, r)
		}
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return AgentRecipe{}, fmt.Errorf("no definition named %q", ref)
	default:
		return AgentRecipe{}, fmt.Errorf("%q matches %d definitions; use the id", ref, len(hits))
	}
}

// workspaceRoot returns the workspace root directory, or "" when unknown.
func workspaceRoot(wsID string) string {
	wsID = strings.TrimSpace(wsID)
	if wsID == "" {
		return ""
	}
	meta, err := readWorkspaceMeta(wsID)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(meta.Root)
}

// recipeForInstance resolves the definition of an instance, repository scope
// first, so a role that lives in the repository also drives its instances.
func recipeForInstance(inst AgentInstanceMeta) (AgentRecipe, error) {
	return resolveAgentRecipeFor(workspaceRoot(inst.CurrentWorkspace), inst.RecipeID)
}

// exportAgentRecipes writes every saved definition into dir as a role directory.
// It never overwrites an existing AGENT.md, so an exported team can be edited
// and re-exported without losing the edits.
func exportAgentRecipes(dir string) (int, error) {
	list, err := listAgentRecipes()
	if err != nil {
		return 0, err
	}
	written := 0
	for _, r := range list {
		role := roleSlug(r.Name)
		if role == "" {
			role = roleSlug(r.ID)
		}
		if role == "" {
			continue
		}
		target := filepath.Join(dir, role)
		if err := os.MkdirAll(target, 0o700); err != nil {
			return written, err
		}
		path := filepath.Join(target, projectAgentFile)
		if _, err := os.Stat(path); err == nil {
			continue
		}
		if err := os.WriteFile(path, []byte(formatAgentFile(r)), 0o600); err != nil {
			return written, err
		}
		if len(r.Tests) > 0 {
			b, err := json.MarshalIndent(r.Tests, "", "  ")
			if err != nil {
				return written, err
			}
			if err := os.WriteFile(filepath.Join(target, "tests.json"), append(b, '\n'), 0o600); err != nil {
				return written, err
			}
		}
		written++
	}
	return written, nil
}

// roleSlug turns a definition name into a directory name.
func roleSlug(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
			dash = false
		case r == ' ' || r == '.':
			if !dash && b.Len() > 0 {
				b.WriteByte('-')
				dash = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}

// formatAgentFile renders a definition as AGENT.md.
func formatAgentFile(r AgentRecipe) string {
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "name: %s\n", r.Name)
	if r.Model != "" {
		fmt.Fprintf(&b, "model: %s\n", r.Model)
	}
	if r.Mode != "" {
		fmt.Fprintf(&b, "mode: %s\n", r.Mode)
	}
	if r.SpendLimitUSD != nil {
		fmt.Fprintf(&b, "spend_limit_usd: %v\n", *r.SpendLimitUSD)
	}
	if r.Tools != nil {
		b.WriteString("tools:\n")
		for _, t := range *r.Tools {
			fmt.Fprintf(&b, "  - %s\n", t)
		}
		if len(*r.Tools) == 0 {
			b.WriteString("  []\n")
		}
	}
	list := func(key string, values []string) {
		if len(values) == 0 {
			return
		}
		fmt.Fprintf(&b, "%s:\n", key)
		for _, v := range values {
			fmt.Fprintf(&b, "  - %s\n", v)
		}
	}
	list("peers", r.Peers)
	list("skills", r.Skills)
	list("mcp_servers", r.MCPServers)
	if r.ReviewPrompt != "" {
		b.WriteString("review_prompt: |\n")
		for _, line := range strings.Split(r.ReviewPrompt, "\n") {
			fmt.Fprintf(&b, "  %s\n", line)
		}
	}
	b.WriteString("---\n\n")
	b.WriteString(strings.TrimSpace(r.Instructions))
	b.WriteString("\n")
	return b.String()
}
