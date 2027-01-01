package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
)

const (
	agentStatusIdle    = "idle"
	agentStatusRunning = "running"
	agentStatusStopped = "stopped"
)

// AgentInstanceMeta is persisted under ~/.local/share/keimling/agent-instances/<id>/.
type AgentInstanceMeta struct {
	ID       string `json:"id"`
	RecipeID string `json:"recipe_id"`
	// TeamID is the team this instance belongs to. Empty means no team.
	TeamID     string   `json:"team_id,omitempty"`
	Name       string   `json:"name"`
	Workspaces []string `json:"workspaces"` // workspace ids this instance may use
	// Tools is nil until the user saves a tool choice. Nil grants every tool.
	// A non-nil slice, including empty, is the saved choice.
	Tools *[]string `json:"tools,omitempty"`
	Peers []string  `json:"peers,omitempty"` // instance ids this agent may message
	// Spawner is the instance that started this one. Whoever instantiates an
	// instance controls it: the spawner may stop and delete it, and each side
	// may contact the other.
	Spawner string `json:"spawner,omitempty"`
	// Model overrides the definition. Empty follows the definition.
	Model string `json:"model,omitempty"`
	// SpendLimitUSD and SpendLimitTokens cap this instance for its whole life.
	// Nil or zero means that unit has no cap. A child's spend is not included.
	SpendLimitUSD    *float64  `json:"spend_limit_usd,omitempty"`
	SpendLimitTokens *int64    `json:"spend_limit_tokens,omitempty"`
	CurrentWorkspace string    `json:"current_workspace"`
	Status           string    `json:"status"`
	WakesHeld        bool      `json:"wakes_held,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

func setAgentWakesHeld(id string, held bool) error {
	m, err := readAgentInstanceMeta(id)
	if err != nil {
		return err
	}
	if m.WakesHeld == held {
		return nil
	}
	m.WakesHeld = held
	m.UpdatedAt = time.Now().UTC()
	return writeAgentInstanceMeta(m)
}

func agentWakesHeld(id string) bool {
	m, err := readAgentInstanceMeta(id)
	return err == nil && m.WakesHeld
}

func agentInstancesRoot() string {
	return filepath.Join(dataHome(), "keimling", "agent-instances")
}

func agentInstanceDir(id string) string {
	return filepath.Join(agentInstancesRoot(), id)
}

func agentInstanceMetaPath(id string) string {
	return filepath.Join(agentInstanceDir(id), "meta.json")
}

func agentInstanceThreadDir(id string) string {
	return filepath.Join(agentInstanceDir(id), "thread")
}

func agentInstanceSessionPath(id string) string {
	return filepath.Join(agentInstanceThreadDir(id), "session.jsonl")
}

// newStampedID is prefix-date-time-nanoseconds. A dash separates the fraction so a
// model does not treat the id as ending at a full stop.
func newStampedID(prefix string) string {
	now := time.Now().UTC()
	return fmt.Sprintf("%s-%s-%09d", prefix, now.Format("20060102-150405"), now.Nanosecond())
}

func newAgentInstanceID() string {
	return newStampedID("agent")
}

func writeAgentInstanceMeta(m AgentInstanceMeta) error {
	if err := os.MkdirAll(agentInstanceDir(m.ID), 0o700); err != nil {
		return err
	}
	m.UpdatedAt = time.Now().UTC()
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	path := agentInstanceMetaPath(m.ID)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	bumpAgentListRevision()
	return nil
}

func readAgentInstanceMeta(id string) (AgentInstanceMeta, error) {
	var m AgentInstanceMeta
	b, err := os.ReadFile(agentInstanceMetaPath(strings.TrimSpace(id)))
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return m, err
	}
	return m, nil
}

func listAgentInstances() ([]AgentInstanceMeta, error) {
	return cachedAgentList(loadAgentInstances)
}

func loadAgentInstances() ([]AgentInstanceMeta, error) {
	entries, err := os.ReadDir(agentInstancesRoot())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	out := make([]AgentInstanceMeta, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		m, err := readAgentInstanceMeta(e.Name())
		if err != nil {
			continue
		}
		out = append(out, m)
	}
	return out, nil
}

func listAgentInstancesForWorkspace(workspaceID string) ([]AgentInstanceMeta, error) {
	all, err := listAgentInstances()
	if err != nil {
		return nil, err
	}
	workspaceID = strings.TrimSpace(workspaceID)
	if workspaceID == "" {
		return all, nil
	}
	out := make([]AgentInstanceMeta, 0, len(all))
	for _, m := range all {
		if agentInstanceAllowsWorkspace(m, workspaceID) {
			out = append(out, m)
		}
	}
	return out, nil
}

// agentMentionPick is an instance the user chose while typing a name.
type agentMentionPick struct {
	ID   string
	Name string
}

type resolvedAgentMention struct {
	ID   string
	Name string
}

// resolveWorkspaceAgentMentions finds @Name tokens in text. Name is an instance
// that may use workspaceID. A name shared by several instances is resolved only
// when picks names the id. ambiguous is true when at least one token still needs a choice.
func resolveWorkspaceAgentMentions(workspaceID, text string, picks []agentMentionPick) ([]resolvedAgentMention, bool, error) {
	if !strings.Contains(text, "@") {
		return nil, false, nil
	}
	agents, err := listAgentInstancesForWorkspace(workspaceID)
	if err != nil {
		return nil, false, err
	}
	byName := map[string][]AgentInstanceMeta{}
	var names []string
	seen := map[string]bool{}
	for _, m := range agents {
		name := strings.TrimSpace(m.Name)
		key := strings.ToLower(name)
		if key == "" || strings.TrimSpace(m.ID) == "" {
			continue
		}
		if !seen[key] {
			seen[key] = true
			names = append(names, name)
		}
		byName[key] = append(byName[key], m)
	}
	sort.Slice(names, func(i, j int) bool { return len([]rune(names[i])) > len([]rune(names[j])) })
	used := make([]bool, len(picks))
	var out []resolvedAgentMention
	ambiguous := false
	runes := []rune(text)
	for i := 0; i < len(runes); i++ {
		if runes[i] != '@' {
			continue
		}
		if i > 0 && !unicode.IsSpace(runes[i-1]) {
			continue
		}
		rest := string(runes[i+1:])
		matched := ""
		for _, name := range names {
			if mentionNamePrefix(rest, name) {
				matched = name
				break
			}
		}
		if matched == "" {
			continue
		}
		cands := byName[strings.ToLower(matched)]
		if len(cands) == 1 {
			out = append(out, resolvedAgentMention{ID: cands[0].ID, Name: strings.TrimSpace(cands[0].Name)})
		} else {
			found := false
			for pi, p := range picks {
				if used[pi] {
					continue
				}
				id := strings.TrimSpace(p.ID)
				for _, c := range cands {
					if c.ID == id {
						out = append(out, resolvedAgentMention{ID: c.ID, Name: strings.TrimSpace(c.Name)})
						used[pi] = true
						found = true
						break
					}
				}
				if found {
					break
				}
			}
			if !found {
				ambiguous = true
			}
		}
		i += len([]rune(matched))
	}
	return out, ambiguous, nil
}

// stripResolvedMentions removes the @Name tokens that selected those instances.
func stripResolvedMentions(text string, mentions []resolvedAgentMention) string {
	names := make([]string, 0, len(mentions))
	seen := map[string]bool{}
	for _, m := range mentions {
		name := strings.TrimSpace(m.Name)
		key := strings.ToLower(name)
		if name == "" || seen[key] {
			continue
		}
		seen[key] = true
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool { return len([]rune(names[i])) > len([]rune(names[j])) })
	runes := []rune(text)
	var b strings.Builder
	for i := 0; i < len(runes); i++ {
		if runes[i] == '@' && (i == 0 || unicode.IsSpace(runes[i-1])) {
			rest := string(runes[i+1:])
			matched := ""
			for _, name := range names {
				if mentionNamePrefix(rest, name) {
					matched = name
					break
				}
			}
			if matched != "" {
				i += len([]rune(matched))
				continue
			}
		}
		b.WriteRune(runes[i])
	}
	return strings.TrimSpace(b.String())
}

func mentionNamePrefix(rest, name string) bool {
	rr := []rune(rest)
	nn := []rune(name)
	if len(nn) == 0 || len(rr) < len(nn) {
		return false
	}
	if !strings.EqualFold(string(rr[:len(nn)]), name) {
		return false
	}
	if len(rr) == len(nn) {
		return true
	}
	return unicode.IsSpace(rr[len(nn)])
}

func agentInstanceAllowsWorkspace(m AgentInstanceMeta, workspaceID string) bool {
	for _, id := range m.Workspaces {
		if id == workspaceID {
			return true
		}
	}
	return false
}

func createAgentInstance(recipe AgentRecipe, workspaceID, name string) (AgentInstanceMeta, error) {
	workspaceID = strings.TrimSpace(workspaceID)
	if workspaceID == "" {
		return AgentInstanceMeta{}, fmt.Errorf("workspace_id required")
	}
	if _, err := readOpenWorkspaceMeta(workspaceID); err != nil {
		return AgentInstanceMeta{}, fmt.Errorf("workspace: %w", err)
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = recipe.Name
	}
	// A name has to identify one instance in its workspace: list_agents and
	// message_agent accept names, and "matches more than one instance" on a
	// duplicate is a dead end. A taken name gets the next free number instead
	// of turning the start into an error.
	if same, err := listAgentInstancesForWorkspace(workspaceID); err == nil {
		taken := map[string]bool{}
		for _, m := range same {
			taken[strings.ToLower(strings.TrimSpace(m.Name))] = true
		}
		if taken[strings.ToLower(name)] {
			base := name
			for n := 2; n < 100; n++ {
				candidate := fmt.Sprintf("%s %d", base, n)
				if !taken[strings.ToLower(candidate)] {
					name = candidate
					break
				}
			}
		}
	}
	id := newAgentInstanceID()
	if err := os.MkdirAll(agentInstanceThreadDir(id), 0o700); err != nil {
		return AgentInstanceMeta{}, err
	}
	_ = writeThreadMetaForPath(agentInstanceThreadDir(id), ThreadMeta{
		ID:    "main",
		Title: name,
	})
	m := AgentInstanceMeta{
		ID:               id,
		RecipeID:         recipe.ID,
		Name:             name,
		Workspaces:       []string{workspaceID},
		CurrentWorkspace: workspaceID,
		Status:           agentStatusIdle,
		CreatedAt:        time.Now().UTC(),
	}
	if recipe.SpendLimitUSD != nil && *recipe.SpendLimitUSD > 0 {
		v := *recipe.SpendLimitUSD
		m.SpendLimitUSD = &v
	}
	if err := writeAgentInstanceMeta(m); err != nil {
		_ = os.RemoveAll(agentInstanceDir(id))
		return AgentInstanceMeta{}, err
	}
	return m, nil
}

// spawnPathWorkspace resolves the optional path argument of a spawn into a
// workspace id. An empty path means the workspace of the calling process.
func spawnPathWorkspace(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", nil
	}
	meta, err := ensureWorkspaceForRoot(path)
	if err != nil {
		return "", err
	}
	return meta.ID, nil
}

// createAgentInstanceForPath starts an instance in workspaceID. A non-empty
// path is the directory the instance should work in, for example a git
// worktree: it becomes a second workspace of the instance and its current
// workspace, so the file tools write there. The workspace of the caller stays
// in the ACL, so the sidebar entry and contact discovery keep working.
// spawnerID is the instance that started this one; it stays the parent for
// contact and control. teamID is the team the new instance belongs to, empty
// for none.
func createAgentInstanceForPath(recipe AgentRecipe, workspaceID, path, name, spawnerID, teamID string) (AgentInstanceMeta, error) {
	pathWS, err := spawnPathWorkspace(path)
	if err != nil {
		return AgentInstanceMeta{}, err
	}
	inst, err := createAgentInstance(recipe, workspaceID, name)
	if err != nil {
		return AgentInstanceMeta{}, err
	}
	inst.Spawner = strings.TrimSpace(spawnerID)
	if inst.Spawner == inst.ID {
		inst.Spawner = ""
	}
	inst.TeamID = strings.TrimSpace(teamID)
	if pathWS != "" && pathWS != workspaceID {
		inst.Workspaces = append(inst.Workspaces, pathWS)
		inst.CurrentWorkspace = pathWS
	}
	if err := writeAgentInstanceMeta(inst); err != nil {
		_ = deleteAgentInstance(inst.ID)
		return AgentInstanceMeta{}, err
	}
	return inst, nil
}

// ownThreadDir is where this process stores thread.json. An agent instance
// uses its own directory. A workspace thread uses the workspace. The agent
// placeholder id is never a workspace thread path.
func (a *Agent) ownThreadDir() (dir, id string, ok bool) {
	if a == nil {
		return "", "", false
	}
	if inst := strings.TrimSpace(a.Cfg.AgentInstanceID); inst != "" {
		return agentInstanceThreadDir(inst), agentThreadID, true
	}
	if a.Cfg.WorkspaceID == "" || !isWorkspaceThreadID(a.Cfg.ThreadID) {
		return "", "", false
	}
	return threadDir(a.Cfg.WorkspaceID, a.Cfg.ThreadID), a.Cfg.ThreadID, true
}

func (a *Agent) readOwnThreadMeta() (ThreadMeta, error) {
	dir, id, ok := a.ownThreadDir()
	if !ok {
		return ThreadMeta{Title: defaultThreadTitle}, fmt.Errorf("no thread")
	}
	m, err := readThreadMetaFile(filepath.Join(dir, threadMetaFile))
	m.ID = id
	if strings.TrimSpace(m.Title) == "" {
		m.Title = defaultThreadTitle
	}
	return m, err
}

func (a *Agent) writeOwnThreadMeta(m ThreadMeta) error {
	threadMetaMu.Lock()
	defer threadMetaMu.Unlock()
	return a.writeOwnThreadMetaUnlocked(m)
}

func (a *Agent) writeOwnThreadMetaUnlocked(m ThreadMeta) error {
	dir, id, ok := a.ownThreadDir()
	if !ok {
		return fmt.Errorf("no thread")
	}
	m.ID = id
	return writeThreadMetaForPath(dir, m)
}

func (a *Agent) updateOwnThreadMeta(fn func(*ThreadMeta) error) error {
	if a == nil {
		return fmt.Errorf("no thread")
	}
	threadMetaMu.Lock()
	defer threadMetaMu.Unlock()
	meta, err := a.readOwnThreadMeta()
	if err != nil && meta.ID == "" {
		return fmt.Errorf("no thread")
	}
	if err := fn(&meta); err != nil {
		if errors.Is(err, errThreadMetaSkip) {
			return nil
		}
		return err
	}
	return a.writeOwnThreadMetaUnlocked(meta)
}

func writeThreadMetaForPath(threadDir string, m ThreadMeta) error {
	if err := os.MkdirAll(threadDir, 0o700); err != nil {
		return err
	}
	m.UpdatedAt = time.Now().UTC()
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	path := filepath.Join(threadDir, threadMetaFile)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func deleteAgentInstance(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("instance id required")
	}
	dir := agentInstanceDir(id)
	if _, err := os.Stat(dir); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("unknown agent instance %q", id)
		}
		return err
	}
	stopInstanceWatches(id)
	// A deleted instance leaves no dangling line: nobody lists it as a contact,
	// and no child points at it as its spawner.
	dropAgentInstancePeers([]string{id})
	if all, err := listAgentInstances(); err == nil {
		for _, m := range all {
			if m.Spawner != id {
				continue
			}
			m.Spawner = ""
			_ = writeAgentInstanceMeta(m)
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	bumpAgentListRevision()
	return nil
}

func setAgentInstanceWorkspace(id, workspaceID string) error {
	m, err := readAgentInstanceMeta(id)
	if err != nil {
		return err
	}
	if !agentInstanceAllowsWorkspace(m, workspaceID) {
		return fmt.Errorf("workspace %q not allowed for this agent", workspaceID)
	}
	if _, err := readOpenWorkspaceMeta(workspaceID); err != nil {
		return err
	}
	m.CurrentWorkspace = workspaceID
	return writeAgentInstanceMeta(m)
}

func agentInstanceAllowsPeer(m AgentInstanceMeta, peerID string) bool {
	peerID = strings.TrimSpace(peerID)
	for _, id := range m.Peers {
		if id == peerID {
			return true
		}
	}
	return false
}

func resolveAgentInstance(ref string) (AgentInstanceMeta, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return AgentInstanceMeta{}, fmt.Errorf("agent id required")
	}
	if m, err := readAgentInstanceMeta(ref); err == nil {
		return m, nil
	}
	all, err := listAgentInstances()
	if err != nil {
		return AgentInstanceMeta{}, err
	}
	var matches []AgentInstanceMeta
	for _, m := range all {
		if strings.EqualFold(m.Name, ref) {
			matches = append(matches, m)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	return AgentInstanceMeta{}, fmt.Errorf("unknown agent %q", ref)
}

func peersContain(list []string, id string) bool {
	id = strings.TrimSpace(id)
	for _, one := range list {
		if one == id {
			return true
		}
	}
	return false
}

// definitionPeersAllow reports a contact declared by either definition. It is
// read at call time, so editing a definition changes existing instances too.
// The two instances must share a workspace.
func definitionPeersAllow(a, b AgentInstanceMeta) bool {
	if !workspacesOverlap(a.Workspaces, b.Workspaces) {
		return false
	}
	if rec, err := recipeForInstance(a); err == nil && peersContain(rec.Peers, b.RecipeID) {
		return true
	}
	if rec, err := recipeForInstance(b); err == nil && peersContain(rec.Peers, a.RecipeID) {
		return true
	}
	return false
}

// agentsMayContact is true when either instance lists the other, their
// definitions declare the contact, one is an ancestor or descendant of the
// other through the spawner chain, or both belong to the same team. A saved
// link works in both directions so the receiver can reply.
func agentsMayContact(a, b AgentInstanceMeta) bool {
	if a.ID == "" || b.ID == "" || a.ID == b.ID {
		return false
	}
	// Lineage is contact: a spawner and its descendants reach each other even
	// when the peer link was never written. Walking both chains keeps it
	// bidirectional.
	if lineageRelated(a, b) {
		return true
	}
	if sameAgentTeam(a, b) {
		return true
	}
	if peersContain(a.Peers, b.ID) || peersContain(b.Peers, a.ID) {
		return true
	}
	return definitionPeersAllow(a, b)
}

// lineageRelated reports whether one instance is an ancestor or descendant of
// the other. The visited set stops a corrupt metadata cycle.
func lineageRelated(a, b AgentInstanceMeta) bool {
	return hasAncestor(a, b.ID) || hasAncestor(b, a.ID)
}

func hasAncestor(start AgentInstanceMeta, ancestorID string) bool {
	ancestorID = strings.TrimSpace(ancestorID)
	if ancestorID == "" {
		return false
	}
	seen := map[string]bool{strings.TrimSpace(start.ID): true}
	for id := strings.TrimSpace(start.Spawner); id != "" && !seen[id]; {
		if id == ancestorID {
			return true
		}
		seen[id] = true
		meta, err := readAgentInstanceMeta(id)
		if err != nil {
			return false
		}
		id = strings.TrimSpace(meta.Spawner)
	}
	return false
}

func sameAgentTeam(a, b AgentInstanceMeta) bool {
	ta, tb := strings.TrimSpace(a.TeamID), strings.TrimSpace(b.TeamID)
	return ta != "" && ta == tb
}

// setAgentInstancePeers stores the instances id may contact and writes the
// same link on each of them. Instances left out lose the link in both directions.
func setAgentInstanceModel(id, model string) (AgentInstanceMeta, error) {
	m, err := readAgentInstanceMeta(id)
	if err != nil {
		return AgentInstanceMeta{}, err
	}
	m.Model = strings.TrimSpace(model)
	if err := writeAgentInstanceMeta(m); err != nil {
		return AgentInstanceMeta{}, err
	}
	return m, nil
}

func setAgentInstancePeers(id string, peerIDs []string) (AgentInstanceMeta, error) {
	id = strings.TrimSpace(id)
	self, err := readAgentInstanceMeta(id)
	if err != nil {
		return AgentInstanceMeta{}, err
	}
	want := map[string]bool{}
	clean := make([]string, 0, len(peerIDs))
	for _, p := range peerIDs {
		p = strings.TrimSpace(p)
		if p == "" || p == id || want[p] {
			continue
		}
		if _, err := readAgentInstanceMeta(p); err != nil {
			return AgentInstanceMeta{}, fmt.Errorf("unknown agent %q", p)
		}
		want[p] = true
		clean = append(clean, p)
	}
	all, err := listAgentInstances()
	if err != nil {
		return AgentInstanceMeta{}, err
	}
	self.Peers = clean
	if err := writeAgentInstanceMeta(self); err != nil {
		return AgentInstanceMeta{}, err
	}
	for _, other := range all {
		if other.ID == id {
			continue
		}
		next := make([]string, 0, len(other.Peers)+1)
		for _, p := range other.Peers {
			if p != id && strings.TrimSpace(p) != "" {
				next = append(next, p)
			}
		}
		if want[other.ID] {
			next = append(next, id)
		}
		if sameToolSet(next, other.Peers) {
			continue
		}
		other.Peers = next
		if err := writeAgentInstanceMeta(other); err != nil {
			return AgentInstanceMeta{}, err
		}
	}
	return readAgentInstanceMeta(id)
}

func addAgentInstancePeer(id, peerID string) error {
	id = strings.TrimSpace(id)
	peerID = strings.TrimSpace(peerID)
	if id == "" || peerID == "" {
		return fmt.Errorf("instance and peer id required")
	}
	if id == peerID {
		return fmt.Errorf("cannot add self as peer")
	}
	if _, err := readAgentInstanceMeta(peerID); err != nil {
		return fmt.Errorf("peer: %w", err)
	}
	m, err := readAgentInstanceMeta(id)
	if err != nil {
		return err
	}
	if agentInstanceAllowsPeer(m, peerID) {
		return nil
	}
	m.Peers = append(m.Peers, peerID)
	return writeAgentInstanceMeta(m)
}

// writeSpawnPeerLink writes one direction of a spawn contact. A test replaces
// it to check that a contact which cannot be written fails the spawn instead of
// being lost.
var writeSpawnPeerLink = addAgentInstancePeer

// linkAgentInstances makes two instances contacts of each other. Both sides
// list the other, so the user sees the link on either instance and removes it
// there.
func linkAgentInstances(a, b string) error {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" || b == "" {
		return fmt.Errorf("instance and peer id required")
	}
	if a == b {
		return fmt.Errorf("cannot link an instance to itself")
	}
	if err := writeSpawnPeerLink(a, b); err != nil {
		return err
	}
	return writeSpawnPeerLink(b, a)
}

func workspacesOverlap(a, b []string) bool {
	for _, one := range a {
		for _, two := range b {
			if strings.TrimSpace(one) != "" && strings.TrimSpace(one) == strings.TrimSpace(two) {
				return true
			}
		}
	}
	return false
}

// linkExplicitPeers connects a new instance with the instances a spawn names.
func linkExplicitPeers(instID string, refs []string) error {
	for _, ref := range refs {
		if strings.TrimSpace(ref) == "" {
			continue
		}
		peer, err := resolveAgentInstance(ref)
		if err != nil {
			return err
		}
		if peer.ID == instID {
			continue
		}
		if err := linkAgentInstances(instID, peer.ID); err != nil {
			return fmt.Errorf("contact %s and %s: %w", instID, peer.ID, err)
		}
	}
	return nil
}

// applySpawnContacts writes the contacts a spawn asked for explicitly. Contacts
// declared by a definition are not copied into the instance: agentsMayContact
// reads them from the definition, so editing the definition reaches every
// existing instance.
func applySpawnContacts(inst AgentInstanceMeta, explicit []string) error {
	return linkExplicitPeers(inst.ID, explicit)
}

// dropAgentInstancePeers removes ids from the contacts of every instance that
// is left. A failed spawn uses it, so nobody keeps a link to a deleted instance.
func dropAgentInstancePeers(ids []string) {
	drop := map[string]bool{}
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" {
			drop[id] = true
		}
	}
	if len(drop) == 0 {
		return
	}
	all, err := listAgentInstances()
	if err != nil {
		return
	}
	for _, m := range all {
		next := make([]string, 0, len(m.Peers))
		for _, p := range m.Peers {
			if !drop[p] {
				next = append(next, p)
			}
		}
		if len(next) == len(m.Peers) {
			continue
		}
		m.Peers = next
		_ = writeAgentInstanceMeta(m)
	}
}

// rollbackSpawn removes the instances a spawn created after that spawn failed,
// together with any contact already written for them. A failed spawn leaves no
// half crew and no stale link behind.
func rollbackSpawn(created []AgentInstanceMeta) {
	ids := make([]string, 0, len(created))
	for _, inst := range created {
		ids = append(ids, inst.ID)
	}
	dropAgentInstancePeers(ids)
	for _, id := range ids {
		_ = deleteAgentInstance(id)
	}
}

func instancesUsingRecipe(recipeID string) ([]AgentInstanceMeta, error) {
	recipeID = strings.TrimSpace(recipeID)
	all, err := listAgentInstances()
	if err != nil {
		return nil, err
	}
	out := make([]AgentInstanceMeta, 0)
	for _, m := range all {
		if m.RecipeID == recipeID {
			out = append(out, m)
		}
	}
	return out, nil
}
