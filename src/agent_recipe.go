package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// AgentRecipe is a reusable agent definition under ~/.config/keimling/agents/.
type AgentRecipe struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Instructions string `json:"instructions"`
	Model        string `json:"model,omitempty"`
	// Mode is ask, auto, or yolo. Empty means auto.
	Mode string `json:"mode,omitempty"`
	// ReviewPrompt replaces the factory review prompt when set.
	ReviewPrompt string `json:"review_prompt,omitempty"`
	// SpendLimitUSD caps what one instance of this definition may spend per UTC
	// day. Nil or zero means no cap.
	SpendLimitUSD *float64 `json:"spend_limit_usd,omitempty"`
	// Tools is nil until the definition saves a tool choice. Nil grants every tool.
	Tools *[]string `json:"tools,omitempty"`
	// Peers lists definition ids this kind of agent may contact. Every instance
	// of the definition reads this list at call time, so an edit reaches
	// instances that already exist.
	Peers      []string         `json:"peers,omitempty"`
	Tests      []DefinitionTest `json:"tests,omitempty"`
	Skills     []string         `json:"skills,omitempty"`
	MCPServers []string         `json:"mcp_servers,omitempty"`
	// WorkspaceID marks a definition that belongs to one workspace. Empty means
	// every workspace sees it.
	WorkspaceID string `json:"workspace_id,omitempty"`
	// Storage is derived from where the file lives: repo, workspace, or global.
	Storage   string    `json:"storage,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

func configHome() string {
	if runtime.GOOS == "windows" {
		if d, err := os.UserConfigDir(); err == nil && strings.TrimSpace(d) != "" {
			return d
		}
	}
	if x := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); x != "" {
		return x
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config")
}

func keimlingConfigDir() string {
	return filepath.Join(configHome(), "keimling")
}

func agentRecipesDir() string {
	return filepath.Join(configHome(), "keimling", "agents")
}

func agentRecipePath(id string) string {
	return filepath.Join(agentRecipesDir(), id+".json")
}

func newRecipeID() string {
	return newStampedID("recipe")
}

func ensureAgentRecipesDir() error {
	return os.MkdirAll(agentRecipesDir(), 0o700)
}

func writeAgentRecipe(r AgentRecipe) error {
	if err := ensureAgentRecipesDir(); err != nil {
		return err
	}
	r.ID = strings.TrimSpace(r.ID)
	if r.ID == "" {
		return fmt.Errorf("recipe id required")
	}
	if strings.TrimSpace(r.Name) == "" {
		r.Name = r.ID
	}
	r.UpdatedAt = time.Now().UTC()
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	path := agentRecipePath(r.ID)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readAgentRecipe(id string) (AgentRecipe, error) {
	var r AgentRecipe
	b, err := os.ReadFile(agentRecipePath(strings.TrimSpace(id)))
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return r, err
	}
	return r, nil
}

func listAgentRecipes() ([]AgentRecipe, error) {
	if err := ensureAgentRecipesDir(); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(agentRecipesDir())
	if err != nil {
		return nil, err
	}
	out := make([]AgentRecipe, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".json")
		r, err := readAgentRecipe(id)
		if err != nil {
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

// defaultAgentInstructions is the job text a new definition starts from.
// The harness still wraps identity and tool rules around it at run time.
const defaultAgentInstructions = "You are a focused Keimling agent. Work carefully in the workspaces you can access. Use change_workspace before touching files outside the current directory."

func createAgentRecipe(name, instructions string) (AgentRecipe, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "Agent"
	}
	instr := strings.TrimSpace(instructions)
	if instr == "" {
		instr = defaultAgentInstructions
	}
	// A definition never starts with every tool. No choice means no tools; the
	// caller has to name them (see setRecipeTools and the create routes).
	none := []string{}
	r := AgentRecipe{
		ID:           newRecipeID(),
		Name:         name,
		Instructions: instr,
		Mode:         "auto",
		Tools:        &none,
	}
	if err := writeAgentRecipe(r); err != nil {
		return AgentRecipe{}, err
	}
	return r, nil
}

func updateAgentRecipe(id, name, instructions string, updateInstructions bool) (AgentRecipe, error) {
	r, err := readAgentRecipe(id)
	if err != nil {
		return AgentRecipe{}, err
	}
	if n := strings.TrimSpace(name); n != "" {
		r.Name = n
	}
	if updateInstructions {
		r.Instructions = strings.TrimSpace(instructions)
	}
	if err := writeAgentRecipe(r); err != nil {
		return AgentRecipe{}, err
	}
	return r, nil
}

func normalizeAgentMode(mode string) (string, error) {
	switch strings.TrimSpace(mode) {
	case "", "auto":
		return "auto", nil
	case "ask", "yolo":
		return strings.TrimSpace(mode), nil
	default:
		return "", fmt.Errorf("mode must be ask, auto, or yolo")
	}
}

// normalizeReviewPrompt stores a replacement prompt. The factory text stores
// as empty so the definition stays bound to it. Empty input is refused.
func normalizeReviewPrompt(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", fmt.Errorf("review prompt cannot be empty; reset to use the built-in prompt")
	}
	if text == strings.TrimSpace(defaultPolicy) {
		return "", nil
	}
	return text, nil
}

func (c Config) storedMode() string {
	switch c.ConversationMode {
	case "ask", "auto", "yolo":
		return c.ConversationMode
	default:
		return c.Mode
	}
}

// applyDefinitionApproval loads the instance's definition mode and review prompt.
// An empty mode is auto. An empty prompt uses the factory review text.
func (a *Agent) applyDefinitionApproval() {
	if a == nil || strings.TrimSpace(a.Cfg.AgentInstanceID) == "" {
		return
	}
	inst, err := readAgentInstanceMeta(a.Cfg.AgentInstanceID)
	if err != nil {
		return
	}
	rec, err := recipeForInstance(inst)
	if err != nil {
		return
	}
	if !a.Cfg.OverrideAgentMode {
		mode, err := normalizeAgentMode(rec.Mode)
		if err != nil {
			mode = "auto"
		}
		a.Cfg.Mode = mode
	}
	if strings.TrimSpace(rec.ReviewPrompt) != "" {
		a.Cfg.ApprovalPolicy = rec.ReviewPrompt
		a.Cfg.ApprovalPolicyReplace = true
		return
	}
	a.Cfg.ApprovalPolicy = ""
	a.Cfg.ApprovalPolicyReplace = false
}
