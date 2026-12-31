package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// AgentTeam is a named set of definition ids under ~/.config/keimling/agent-teams/.
// Counts holds the initial instance count per definition id; a missing entry
// means one and zero keeps the definition in the team without spawning it.
type AgentTeam struct {
	ID            string         `json:"id"`
	Name          string         `json:"name"`
	DefinitionIDs []string       `json:"definition_ids"`
	Counts        map[string]int `json:"counts,omitempty"`
	WorkspaceID   string         `json:"workspace_id,omitempty"`
	Storage       string         `json:"storage,omitempty"`
	UpdatedAt     time.Time      `json:"updated_at"`
}

func (t AgentTeam) initialCount(defID string) int {
	if n, ok := t.Counts[defID]; ok {
		return n
	}
	return 1
}

// initialDefinitionIDs expands the team into the definitions that spawn starts,
// repeating a definition by its count and skipping those with count zero.
func (t AgentTeam) initialDefinitionIDs() []string {
	var out []string
	for _, id := range t.DefinitionIDs {
		n := t.initialCount(id)
		for i := 0; i < n; i++ {
			out = append(out, id)
		}
	}
	return out
}

// resolveSpawnTeam resolves the team parameter of a spawn: empty inherits the
// spawner's team, "none" starts without a team, anything else names a team.
func resolveSpawnTeam(scope storeScope, ref, spawnerID string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "none" {
		return "", nil
	}
	if ref != "" {
		team, err := scope.loadTeam(ref)
		if err != nil {
			return "", err
		}
		return team.ID, nil
	}
	spawnerID = strings.TrimSpace(spawnerID)
	if spawnerID == "" {
		return "", nil
	}
	m, err := readAgentInstanceMeta(spawnerID)
	if err != nil {
		return "", fmt.Errorf("spawner: %w", err)
	}
	return strings.TrimSpace(m.TeamID), nil
}

// cleanTeamCounts checks counts against the team's definition ids and drops
// entries equal to the default one so the stored team stays compact.
func cleanTeamCounts(counts map[string]int, ids []string) (map[string]int, error) {
	valid := map[string]bool{}
	for _, id := range ids {
		valid[id] = true
	}
	out := map[string]int{}
	for id, n := range counts {
		if !valid[id] {
			return nil, fmt.Errorf("counts names definition %s, which is not in the team", id)
		}
		if n < 0 {
			return nil, fmt.Errorf("initial count for %s must be zero or more", id)
		}
		if n != 1 {
			out[id] = n
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func agentTeamsDir() string {
	return filepath.Join(configHome(), "keimling", "agent-teams")
}

func agentTeamPath(id string) string {
	return filepath.Join(agentTeamsDir(), id+".json")
}

func ensureAgentTeamsDir() error {
	return os.MkdirAll(agentTeamsDir(), 0o700)
}

func writeAgentTeam(t AgentTeam) error {
	if err := ensureAgentTeamsDir(); err != nil {
		return err
	}
	t.ID = strings.TrimSpace(t.ID)
	if t.ID == "" {
		return fmt.Errorf("team id required")
	}
	if strings.TrimSpace(t.Name) == "" {
		t.Name = t.ID
	}
	t.UpdatedAt = time.Now().UTC()
	b, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	path := agentTeamPath(t.ID)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readAgentTeam(id string) (AgentTeam, error) {
	var t AgentTeam
	b, err := os.ReadFile(agentTeamPath(strings.TrimSpace(id)))
	if err != nil {
		return t, err
	}
	if err := json.Unmarshal(b, &t); err != nil {
		return t, err
	}
	return t, nil
}

func listAgentTeams() ([]AgentTeam, error) {
	if err := ensureAgentTeamsDir(); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(agentTeamsDir())
	if err != nil {
		return nil, err
	}
	out := make([]AgentTeam, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		t, err := readAgentTeam(strings.TrimSuffix(e.Name(), ".json"))
		if err != nil {
			continue
		}
		out = append(out, t)
	}
	return out, nil
}

func createAgentTeam(name string, definitionIDs []string, counts map[string]int) (AgentTeam, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return AgentTeam{}, fmt.Errorf("name required")
	}
	ids := uniqueNonEmpty(definitionIDs)
	if len(ids) == 0 {
		return AgentTeam{}, fmt.Errorf("at least one definition_id required")
	}
	for _, id := range ids {
		if _, err := readAgentRecipe(id); err != nil {
			return AgentTeam{}, fmt.Errorf("definition %s: %w", id, err)
		}
	}
	cleaned, err := cleanTeamCounts(counts, ids)
	if err != nil {
		return AgentTeam{}, err
	}
	t := AgentTeam{
		ID:            newStampedID("team"),
		Name:          name,
		DefinitionIDs: ids,
		Counts:        cleaned,
	}
	if err := writeAgentTeam(t); err != nil {
		return AgentTeam{}, err
	}
	return t, nil
}

func updateAgentTeam(id, name string, definitionIDs []string, counts map[string]int, replaceIDs bool) (AgentTeam, error) {
	t, err := readAgentTeam(id)
	if err != nil {
		return AgentTeam{}, err
	}
	if n := strings.TrimSpace(name); n != "" {
		t.Name = n
	}
	if replaceIDs {
		ids := uniqueNonEmpty(definitionIDs)
		if len(ids) == 0 {
			return AgentTeam{}, fmt.Errorf("at least one definition_id required")
		}
		for _, defID := range ids {
			if _, err := readAgentRecipe(defID); err != nil {
				return AgentTeam{}, fmt.Errorf("definition %s: %w", defID, err)
			}
		}
		t.DefinitionIDs = ids
	}
	if counts != nil {
		t.Counts = counts
	}
	if len(t.Counts) > 0 {
		kept := map[string]int{}
		if counts == nil {
			// An update that only replaces definitions drops counts for
			// definitions the team no longer contains.
			member := map[string]bool{}
			for _, id := range t.DefinitionIDs {
				member[id] = true
			}
			for id, n := range t.Counts {
				if member[id] {
					kept[id] = n
				}
			}
		} else {
			kept = t.Counts
		}
		cleaned, err := cleanTeamCounts(kept, t.DefinitionIDs)
		if err != nil {
			return AgentTeam{}, err
		}
		t.Counts = cleaned
	}
	if err := writeAgentTeam(t); err != nil {
		return AgentTeam{}, err
	}
	return t, nil
}

func deleteAgentTeam(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("team id required")
	}
	path := agentTeamPath(id)
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("unknown team %q", id)
		}
		return err
	}
	return os.Remove(path)
}

func uniqueNonEmpty(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}
