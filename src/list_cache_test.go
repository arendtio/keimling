package main

import "testing"

func TestAgentListCacheInvalidatesOnWrites(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	meta := AgentInstanceMeta{ID: newAgentInstanceID(), Name: "Ada", RecipeID: "r", CurrentWorkspace: "ws"}
	if err := writeAgentInstanceMeta(meta); err != nil {
		t.Fatal(err)
	}
	list, err := listAgentInstances()
	if err != nil || len(list) != 1 || list[0].Name != "Ada" {
		t.Fatalf("after write: %#v %v", list, err)
	}
	// Returned slices are copies; callers cannot poison the cache.
	list[0].Name = "Mutated"
	again, err := listAgentInstances()
	if err != nil || len(again) != 1 || again[0].Name != "Ada" {
		t.Fatalf("cache mutated: %#v %v", again, err)
	}
	meta.Name = "Grace"
	if err := writeAgentInstanceMeta(meta); err != nil {
		t.Fatal(err)
	}
	if list, _ := listAgentInstances(); len(list) != 1 || list[0].Name != "Grace" {
		t.Fatalf("stale cache after update: %#v", list)
	}
	if err := deleteAgentInstance(meta.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := listAgentInstances(); len(list) != 0 {
		t.Fatalf("stale cache after delete: %#v", list)
	}
}

func TestThreadListCacheInvalidatesOnWritesAndDeletes(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	list, err := listThreads(ws.ID)
	if err != nil || len(list) != 1 || list[0].ID != th.ID {
		t.Fatalf("after create: %#v %v", list, err)
	}
	if err := writeThreadMeta(ws.ID, ThreadMeta{ID: th.ID, Title: "Renamed"}); err != nil {
		t.Fatal(err)
	}
	list, _ = listThreads(ws.ID)
	if len(list) != 1 || list[0].Title != "Renamed" {
		t.Fatalf("stale cache after rename: %#v", list)
	}
	if err := deleteThreadDir(ws.ID, th.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := listThreads(ws.ID); len(list) != 0 {
		t.Fatalf("stale cache after delete: %#v", list)
	}
}

func TestWorkspaceListCacheInvalidatesOnWrites(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if list, _ := listWorkspaces(); len(list) == 0 {
		t.Fatal("workspace missing after create")
	}
	ws.Name = "Renamed Workspace"
	if err := writeWorkspaceMeta(ws); err != nil {
		t.Fatal(err)
	}
	list, err := listWorkspaces()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range list {
		if m.ID == ws.ID && m.Name == "Renamed Workspace" {
			found = true
		}
	}
	if !found {
		t.Fatalf("stale workspace cache: %#v", list)
	}
	// Keep hidden workspaces out of the list cache until they are restored.
	if err := hideWorkspace(ws.ID); err != nil {
		t.Fatal(err)
	}
	list, _ = listWorkspaces()
	for _, m := range list {
		if m.ID == ws.ID {
			t.Fatalf("hidden workspace stayed in cache: %#v", list)
		}
	}
}
