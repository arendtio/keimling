package main

import (
	"path/filepath"
	"testing"
)

func writeMCPTestConfig(t *testing.T, configPath string, servers map[string]MCPServerConfig) {
	t.Helper()
	if err := updateConfiguration(configPath, func(fc *fileConfig) {
		fc.MCPServers = servers
	}); err != nil {
		t.Fatal(err)
	}
}

func TestMCPServerTurnsOffAndOnAgain(t *testing.T) {
	withTempAgentHomes(t)
	configPath := filepath.Join(keimlingConfigDir(), "config.json")
	writeMCPTestConfig(t, configPath, map[string]MCPServerConfig{"local": {Command: "true"}})

	if err := setMCPServerOn(configPath, "local", false); err != nil {
		t.Fatal(err)
	}
	cfg, ok := LoadMCPServerConfigs(configPath)["local"]
	if !ok || !cfg.Disabled {
		t.Fatalf("off server still on: %+v", cfg)
	}
	// The choice is in config.json, so another read finds it too.
	if prefs := readMCPPrefs(configPath); !prefs.off("local") {
		t.Fatalf("prefs: %+v", prefs)
	}

	if err := setMCPServerOn(configPath, "local", true); err != nil {
		t.Fatal(err)
	}
	cfg, ok = LoadMCPServerConfigs(configPath)["local"]
	if !ok || cfg.Disabled {
		t.Fatalf("on server still off: %+v", cfg)
	}
	if prefs := readMCPPrefs(configPath); prefs.off("local") || !prefs.on("local") {
		t.Fatalf("prefs: %+v", prefs)
	}
}

func TestMCPChoiceWinsOverTheEntryFlag(t *testing.T) {
	withTempAgentHomes(t)
	configPath := filepath.Join(keimlingConfigDir(), "config.json")
	writeMCPTestConfig(t, configPath, map[string]MCPServerConfig{"quiet": {Command: "true", Disabled: true}})

	if err := setMCPServerOn(configPath, "quiet", true); err != nil {
		t.Fatal(err)
	}
	if cfg := LoadMCPServerConfigs(configPath)["quiet"]; cfg.Disabled {
		t.Fatal("the user's on choice did not win over the entry flag")
	}
	if err := setMCPServerOn(configPath, "quiet", false); err != nil {
		t.Fatal(err)
	}
	if cfg := LoadMCPServerConfigs(configPath)["quiet"]; !cfg.Disabled {
		t.Fatal("the user's off choice did not win over the entry flag")
	}
}

func TestMCPChoiceAppliesToAPluginServer(t *testing.T) {
	withTempAgentHomes(t)
	root := t.TempDir()
	writePluginFixture(t, root)
	st, err := addPluginSource(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Servers) != 1 || st.Servers[0] != "review" {
		t.Fatalf("servers: %+v", st.Servers)
	}
	configPath := filepath.Join(keimlingConfigDir(), "config.json")
	if err := setMCPServerOn(configPath, "review", false); err != nil {
		t.Fatal(err)
	}
	if cfg := LoadMCPServerConfigs(configPath)["review"]; !cfg.Disabled {
		t.Fatalf("plugin server not off: %+v", cfg)
	}
	// The plugin's own files stay as they were shipped.
	if cfg, _ := pluginServers(st.ID, root); cfg["review"].Disabled {
		t.Fatal("the plugin's mcp.json was changed")
	}
	if err := setMCPServerOn(configPath, "review", true); err != nil {
		t.Fatal(err)
	}
	if cfg := LoadMCPServerConfigs(configPath)["review"]; cfg.Disabled {
		t.Fatal("plugin server did not turn on again")
	}
}

func TestMCPPrefsUnknownServerAndRemoval(t *testing.T) {
	withTempAgentHomes(t)
	configPath := filepath.Join(keimlingConfigDir(), "config.json")
	writeMCPTestConfig(t, configPath, map[string]MCPServerConfig{"gone": {Command: "true"}})
	if err := setMCPServerOn(configPath, "nope", false); err == nil {
		t.Fatal("an unknown server was accepted")
	}
	if err := setMCPServerOn(configPath, "gone", false); err != nil {
		t.Fatal(err)
	}
	if err := RemoveMCPServer("gone", configPath); err != nil {
		t.Fatal(err)
	}
	if prefs := readMCPPrefs(configPath); prefs.off("gone") {
		t.Fatalf("a removed server kept its choice: %+v", prefs)
	}
}
