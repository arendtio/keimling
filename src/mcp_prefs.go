package main

import (
	"fmt"
	"strings"
)

// mcpPrefsConfig remembers which MCP servers the user turned on or off.
// The choice is a server name, so it applies to a server from config.json, an
// mcp.json file, or a plugin alike.
type mcpPrefsConfig struct {
	Enabled  []string `json:"enabled,omitempty"`
	Disabled []string `json:"disabled,omitempty"`
}

func errUnknownMCPServer(name string) error {
	return fmt.Errorf("unknown MCP server %q", name)
}

func (p mcpPrefsConfig) off(name string) bool { return nameListed(p.Disabled, name) }
func (p mcpPrefsConfig) on(name string) bool  { return nameListed(p.Enabled, name) }

func readMCPPrefs(configPath string) mcpPrefsConfig {
	configPath = strings.TrimSpace(configPath)
	if configPath == "" {
		return mcpPrefsConfig{}
	}
	fc, err := readConfiguration(configPath)
	if err != nil {
		return mcpPrefsConfig{}
	}
	return fc.MCP
}

// applyMCPPrefs lets the user's choice win over the disabled flag the entry carried.
func applyMCPPrefs(configs map[string]MCPServerConfig, prefs mcpPrefsConfig) {
	for name, cfg := range configs {
		switch {
		case prefs.off(name):
			cfg.Disabled = true
		case prefs.on(name):
			cfg.Disabled = false
		default:
			continue
		}
		configs[name] = cfg
	}
}

// setMCPServerOn turns one server on or off, whatever source supplies it.
func setMCPServerOn(configPath, name string, on bool) error {
	name = strings.TrimSpace(name)
	if strings.TrimSpace(configPath) == "" {
		return errNoSkillConfig
	}
	if _, ok := LoadMCPServerConfigs(configPath)[name]; !ok {
		return errUnknownMCPServer(name)
	}
	return updateConfiguration(configPath, func(cfg *fileConfig) {
		cfg.MCP.Enabled = nameDrop(cfg.MCP.Enabled, name)
		cfg.MCP.Disabled = nameDrop(cfg.MCP.Disabled, name)
		if on {
			cfg.MCP.Enabled = append(cfg.MCP.Enabled, name)
			return
		}
		cfg.MCP.Disabled = append(cfg.MCP.Disabled, name)
	})
}

// forgetMCPServerPrefs drops the stored choice for a removed server, so a
// server added later under that name starts on.
func forgetMCPServerPrefs(configPath, name string) error {
	if strings.TrimSpace(configPath) == "" {
		return nil
	}
	return updateConfiguration(configPath, func(cfg *fileConfig) {
		cfg.MCP.Enabled = nameDrop(cfg.MCP.Enabled, name)
		cfg.MCP.Disabled = nameDrop(cfg.MCP.Disabled, name)
	})
}
