package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

// A definition or a team lives in one of three places:
//
//	repo       <workspace>/.agents/<name>/AGENT.md (or TEAM.md), visible in that
//	           workspace only, versioned with the project
//	workspace  the config directory, marked with the workspace id, visible in
//	           that workspace only
//	global     the config directory, visible in every workspace
//
// The storage is not a saved preference but a fact about the file: the store
// derives it, and moving a definition means writing the new place and removing
// the old one.
const (
	storageRepo      = "repo"
	storageWorkspace = "workspace"
	storageGlobal    = "global"
)

// storeScope is the workspace a request works in.
type storeScope struct {
	root string
	wsID string
}

func scopeFor(wsID string) storeScope {
	return storeScope{root: workspaceRoot(wsID), wsID: strings.TrimSpace(wsID)}
}

// visibleInConfig reports whether a config-scope file belongs to this workspace.
func (s storeScope) visibleInConfig(r AgentRecipe) bool {
	switch strings.TrimSpace(r.WorkspaceID) {
	case "":
		return true
	case s.wsID:
		return true
	default:
		return false
	}
}

func (s storeScope) storageOfRecipe(r AgentRecipe) string {
	if s.root != "" {
		if _, err := os.Stat(filepath.Join(projectAgentsDir(s.root), r.ID, projectAgentFile)); err == nil {
			return storageRepo
		}
	}
	if strings.TrimSpace(r.WorkspaceID) != "" {
		return storageWorkspace
	}
	return storageGlobal
}

// loadRecipe resolves an id or a unique name in this scope, repository first.
func (s storeScope) loadRecipe(ref string) (AgentRecipe, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return AgentRecipe{}, fmt.Errorf("definition required")
	}
	if s.root != "" {
		if r, err := readProjectAgentRecipe(s.root, ref); err == nil {
			r.Storage = storageRepo
			return r, nil
		}
	}
	if r, err := readAgentRecipe(ref); err == nil {
		if s.visibleInConfig(r) {
			r.Storage = s.storageOfRecipe(r)
			return r, nil
		}
	}
	list, err := s.listRecipes()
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

// listRecipes returns what this workspace can use, repository first.
func (s storeScope) listRecipes() ([]AgentRecipe, error) {
	cfg, err := listAgentRecipes()
	if err != nil {
		return nil, err
	}
	var repo []AgentRecipe
	if s.root != "" {
		repo = listProjectAgentRecipes(s.root)
		for i := range repo {
			repo[i].Storage = storageRepo
		}
	}
	seen := map[string]bool{}
	for _, r := range repo {
		seen[strings.ToLower(r.ID)] = true
	}
	out := append([]AgentRecipe{}, repo...)
	for _, r := range cfg {
		if !s.visibleInConfig(r) || seen[strings.ToLower(r.ID)] {
			continue
		}
		r.Storage = s.storageOfRecipe(r)
		out = append(out, r)
	}
	return out, nil
}

// saveRecipe writes the definition where its Storage says and removes the copy
// it came from, which is how the GUI moves one between the three places.
func (s storeScope) saveRecipe(r AgentRecipe) (AgentRecipe, error) {
	storage := strings.TrimSpace(r.Storage)
	switch storage {
	case storageRepo:
		if s.root == "" {
			return AgentRecipe{}, fmt.Errorf("a workspace is needed to keep a definition in .agents")
		}
		// The role name is the directory name, so a rename also moves the role.
		was := strings.TrimSpace(r.ID)
		if slug := roleSlug(r.Name); slug != "" {
			r.ID = slug
		}
		if r.ID == "" {
			return AgentRecipe{}, fmt.Errorf("definition needs a name")
		}
		if was != "" && was != r.ID {
			_ = os.RemoveAll(filepath.Join(projectAgentsDir(s.root), was))
		}
		if err := writeProjectAgentRecipe(s.root, r); err != nil {
			return AgentRecipe{}, err
		}
		// Drop the config copy this role came from, including its old id.
		for _, id := range []string{r.ID, was} {
			if id != "" {
				_ = os.Remove(agentRecipePath(id))
			}
		}
		r.WorkspaceID = ""
		r.Storage = storageRepo
		return r, nil
	case storageWorkspace, storageGlobal:
		if storage == storageWorkspace && s.wsID == "" {
			return AgentRecipe{}, fmt.Errorf("a workspace is needed for a workspace definition")
		}
		if strings.TrimSpace(r.ID) == "" {
			r.ID = newRecipeID()
		}
		r.WorkspaceID = ""
		if storage == storageWorkspace {
			r.WorkspaceID = s.wsID
		}
		if err := writeAgentRecipe(r); err != nil {
			return AgentRecipe{}, err
		}
		if s.root != "" {
			_ = os.RemoveAll(filepath.Join(projectAgentsDir(s.root), r.ID))
		}
		r.Storage = storage
		return r, nil
	default:
		return AgentRecipe{}, fmt.Errorf("storage must be repo, workspace, or global")
	}
}

func (s storeScope) removeRecipe(ref string) error {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return fmt.Errorf("definition id required")
	}
	rec, err := s.loadRecipe(ref)
	if err != nil {
		return err
	}
	used, err := instancesUsingRecipe(rec.ID)
	if err != nil {
		return err
	}
	if len(used) > 0 {
		return fmt.Errorf("definition still used by %d instance(s); delete them first", len(used))
	}
	switch rec.Storage {
	case storageRepo:
		return os.RemoveAll(filepath.Join(projectAgentsDir(s.root), rec.ID))
	default:
		return os.Remove(agentRecipePath(rec.ID))
	}
}

func (s storeScope) updateAgentRecipe(ref, name, instructions string) (AgentRecipe, error) {
	r, err := s.loadRecipe(ref)
	if err != nil {
		return AgentRecipe{}, err
	}
	if n := strings.TrimSpace(name); n != "" {
		r.Name = n
	}
	if instructions != "" {
		r.Instructions = strings.TrimSpace(instructions)
	}
	return s.saveRecipe(r)
}

func (s storeScope) setRecipeModel(ref, model string) (AgentRecipe, error) {
	r, err := s.loadRecipe(ref)
	if err != nil {
		return AgentRecipe{}, err
	}
	r.Model = strings.TrimSpace(model)
	return s.saveRecipe(r)
}

func (s storeScope) setRecipeTools(ref string, tools []string) (AgentRecipe, error) {
	r, err := s.loadRecipe(ref)
	if err != nil {
		return AgentRecipe{}, err
	}
	next, err := cleanToolNames(tools)
	if err != nil {
		return AgentRecipe{}, err
	}
	r.Tools = &next
	return s.saveRecipe(r)
}

func (s storeScope) setRecipePeers(ref string, peers []string) (AgentRecipe, error) {
	r, err := s.loadRecipe(ref)
	if err != nil {
		return AgentRecipe{}, err
	}
	next, err := resolveRecipeRefs(peers)
	if err != nil {
		return AgentRecipe{}, err
	}
	r.Peers = next
	return s.saveRecipe(r)
}

func (s storeScope) setRecipeApproval(ref, mode string, prompt *string, reset bool) (AgentRecipe, error) {
	r, err := s.loadRecipe(ref)
	if err != nil {
		return AgentRecipe{}, err
	}
	m, err := normalizeAgentMode(mode)
	if err != nil {
		return AgentRecipe{}, err
	}
	r.Mode = m
	if reset {
		r.ReviewPrompt = ""
	} else if prompt != nil {
		stored, err := normalizeReviewPrompt(*prompt)
		if err != nil {
			return AgentRecipe{}, err
		}
		r.ReviewPrompt = stored
	}
	return s.saveRecipe(r)
}

// writeProjectAgentRecipe writes one role directory, including its tests.
func writeProjectAgentRecipe(root string, r AgentRecipe) error {
	role := strings.TrimSpace(r.ID)
	if role == "" {
		role = roleSlug(r.Name)
	}
	if role == "" {
		return fmt.Errorf("definition needs a name")
	}
	dir := filepath.Join(projectAgentsDir(root), role)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, projectAgentFile), []byte(formatAgentFile(r)), 0o600); err != nil {
		return err
	}
	tests := filepath.Join(dir, "tests.json")
	if len(r.Tests) == 0 {
		_ = os.Remove(tests)
		return nil
	}
	b, err := json.MarshalIndent(r.Tests, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(tests, append(b, '\n'), 0o600)
}

// roleSlug turns a definition name into a directory name, keeping letters of any
// script so an umlaut stays readable.
func roleSlug(name string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.TrimSpace(name) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_':
			b.WriteRune(unicode.ToLower(r))
			lastDash = false
		case r == '-' || unicode.IsSpace(r) || r == '.':
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}

// Project teams live beside the roles: .agents/<team>/TEAM.md with the member
// names in the frontmatter.
const projectTeamFile = "TEAM.md"

type teamFileFront struct {
	Name        string         `yaml:"name"`
	Definitions []string       `yaml:"definitions"`
	Counts      map[string]int `yaml:"counts,omitempty"`
}

func projectTeamsDir(root string) string {
	if strings.TrimSpace(root) == "" {
		return ""
	}
	return filepath.Join(root, ".agents")
}

func readProjectAgentTeam(root, id string) (AgentTeam, error) {
	var t AgentTeam
	id = strings.TrimSpace(id)
	if id == "" {
		return t, fmt.Errorf("team name required")
	}
	dir := filepath.Join(projectTeamsDir(root), id)
	b, err := os.ReadFile(filepath.Join(dir, projectTeamFile))
	if err != nil {
		return t, err
	}
	front, _, err := splitAgentFile(string(b))
	if err != nil {
		return t, err
	}
	var f teamFileFront
	if err := yamlUnmarshal(front, &f); err != nil {
		return t, err
	}
	name := strings.TrimSpace(f.Name)
	if name == "" {
		name = id
	}
	t = AgentTeam{ID: id, Name: name, DefinitionIDs: cleanList(f.Definitions), Storage: storageRepo}
	if len(f.Counts) > 0 {
		counts, err := cleanTeamCounts(f.Counts, t.DefinitionIDs)
		if err != nil {
			return t, err
		}
		t.Counts = counts
	}
	return t, nil
}

func listProjectAgentTeams(root string) []AgentTeam {
	dir := projectTeamsDir(root)
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []AgentTeam
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		t, err := readProjectAgentTeam(root, e.Name())
		if err != nil {
			continue
		}
		out = append(out, t)
	}
	return out
}

func writeProjectAgentTeam(root string, t AgentTeam) error {
	id := strings.TrimSpace(t.ID)
	if id == "" {
		id = roleSlug(t.Name)
	}
	if id == "" {
		return fmt.Errorf("team needs a name")
	}
	dir := filepath.Join(projectTeamsDir(root), id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "name: %s\n", t.Name)
	b.WriteString("definitions:\n")
	for _, d := range t.DefinitionIDs {
		fmt.Fprintf(&b, "  - %s\n", d)
	}
	if len(t.Counts) > 0 {
		ids := make([]string, 0, len(t.Counts))
		for id := range t.Counts {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		b.WriteString("counts:\n")
		for _, id := range ids {
			fmt.Fprintf(&b, "  %s: %d\n", id, t.Counts[id])
		}
	}
	b.WriteString("---\n")
	return os.WriteFile(filepath.Join(dir, projectTeamFile), []byte(b.String()), 0o600)
}

func (s storeScope) listTeams() ([]AgentTeam, error) {
	cfg, err := listAgentTeams()
	if err != nil {
		return nil, err
	}
	repo := listProjectAgentTeams(s.root)
	seen := map[string]bool{}
	for _, t := range repo {
		seen[strings.ToLower(t.ID)] = true
	}
	out := append([]AgentTeam{}, repo...)
	for _, t := range cfg {
		if t.WorkspaceID != "" && t.WorkspaceID != s.wsID {
			continue
		}
		if seen[strings.ToLower(t.ID)] {
			continue
		}
		t.Storage = teamStorage(t)
		out = append(out, t)
	}
	return out, nil
}

func teamStorage(t AgentTeam) string {
	if t.Storage == storageRepo {
		return storageRepo
	}
	if strings.TrimSpace(t.WorkspaceID) != "" {
		return storageWorkspace
	}
	return storageGlobal
}

func (s storeScope) loadTeam(ref string) (AgentTeam, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return AgentTeam{}, fmt.Errorf("team required")
	}
	if s.root != "" {
		if t, err := readProjectAgentTeam(s.root, ref); err == nil {
			return t, nil
		}
	}
	t, err := readAgentTeam(ref)
	if err != nil {
		return AgentTeam{}, err
	}
	if t.WorkspaceID != "" && t.WorkspaceID != s.wsID {
		return AgentTeam{}, fmt.Errorf("no team named %q", ref)
	}
	t.Storage = teamStorage(t)
	return t, nil
}

func (s storeScope) saveTeam(t AgentTeam) (AgentTeam, error) {
	switch strings.TrimSpace(t.Storage) {
	case storageRepo:
		if s.root == "" {
			return AgentTeam{}, fmt.Errorf("a workspace is needed to keep a team in .agents")
		}
		if err := writeProjectAgentTeam(s.root, t); err != nil {
			return AgentTeam{}, err
		}
		_ = os.Remove(agentTeamPath(t.ID))
		t.WorkspaceID = ""
		return t, nil
	case storageWorkspace, storageGlobal:
		t.WorkspaceID = ""
		if t.Storage == storageWorkspace {
			if s.wsID == "" {
				return AgentTeam{}, fmt.Errorf("a workspace is needed for a workspace team")
			}
			t.WorkspaceID = s.wsID
		}
		if err := writeAgentTeam(t); err != nil {
			return AgentTeam{}, err
		}
		if s.root != "" {
			_ = os.RemoveAll(filepath.Join(projectTeamsDir(s.root), t.ID))
		}
		return t, nil
	default:
		return AgentTeam{}, fmt.Errorf("storage must be repo, workspace, or global")
	}
}

func (s storeScope) removeTeam(ref string) error {
	t, err := s.loadTeam(ref)
	if err != nil {
		return err
	}
	if t.Storage == storageRepo {
		return os.RemoveAll(filepath.Join(projectTeamsDir(s.root), t.ID))
	}
	return deleteAgentTeam(t.ID)
}

// createTeam adds a team in the requested storage, resolving member names in
// this workspace scope. counts is keyed by definition id or unique name and
// gives the initial instance count per definition; missing means one.
func (s storeScope) createTeam(name string, definitions []string, counts map[string]int, storage string) (AgentTeam, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return AgentTeam{}, fmt.Errorf("name required")
	}
	ids := make([]string, 0, len(definitions))
	seen := map[string]bool{}
	for _, ref := range definitions {
		if strings.TrimSpace(ref) == "" {
			continue
		}
		rec, err := s.loadRecipe(ref)
		if err != nil {
			return AgentTeam{}, fmt.Errorf("definition %s: %w", ref, err)
		}
		if seen[rec.ID] {
			continue
		}
		seen[rec.ID] = true
		ids = append(ids, rec.ID)
	}
	if len(ids) == 0 {
		return AgentTeam{}, fmt.Errorf("at least one definition_id required")
	}
	resolved := map[string]int{}
	for ref, n := range counts {
		rec, err := s.loadRecipe(ref)
		if err != nil {
			return AgentTeam{}, fmt.Errorf("counts %s: %w", ref, err)
		}
		if _, dup := resolved[rec.ID]; dup {
			return AgentTeam{}, fmt.Errorf("counts names definition %s more than once", rec.ID)
		}
		resolved[rec.ID] = n
	}
	cleaned, err := cleanTeamCounts(resolved, ids)
	if err != nil {
		return AgentTeam{}, err
	}
	t := AgentTeam{Name: name, DefinitionIDs: ids, Counts: cleaned, Storage: strings.TrimSpace(storage)}
	if t.Storage == "" {
		t.Storage = storageGlobal
	}
	if t.Storage == storageRepo {
		t.ID = roleSlug(name)
		if _, err := readProjectAgentTeam(s.root, t.ID); err == nil {
			return AgentTeam{}, fmt.Errorf("a team with this name already exists in .agents")
		}
	} else {
		t.ID = newStampedID("team")
	}
	return s.saveTeam(t)
}
