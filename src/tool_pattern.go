package main

import (
	"fmt"
	"strings"
)

// toolAllowed is the one matcher behind every place that grants tools: a
// credential's allowed_tools, an agent definition or instance, an MCP server's
// allow_tools and the credential prompt.
//
//	name                one tool, exact (legacy aliases via canonicalTool)
//	mcp                 every MCP tool (older shorthand)
//	mcp__server         every tool of that server
//	mcp__server__read_* wildcard: * is any run of characters, ? is one
func toolAllowed(pattern, tool string) bool {
	pattern = strings.TrimSpace(pattern)
	tool = strings.TrimSpace(tool)
	if pattern == "" || tool == "" {
		return false
	}
	if pattern == "mcp" {
		return strings.HasPrefix(tool, "mcp__")
	}
	if isMCPServerGrant(pattern) {
		return strings.HasPrefix(tool, pattern+"__")
	}
	if strings.ContainsAny(pattern, "*?") {
		return toolGlob(pattern, tool)
	}
	return canonicalTool(pattern) == canonicalTool(tool)
}

// toolGlob matches * and ? against the whole name. A * spans segments, so
// mcp__*__read_* works as written.
func toolGlob(pattern, s string) bool {
	p, i := 0, 0
	star, mark := -1, 0
	for i < len(s) {
		switch {
		case p < len(pattern) && (pattern[p] == '?' || pattern[p] == s[i]):
			p++
			i++
		case p < len(pattern) && pattern[p] == '*':
			star = p
			mark = i
			p++
		case star >= 0:
			p = star + 1
			mark++
			i = mark
		default:
			return false
		}
	}
	for p < len(pattern) && pattern[p] == '*' {
		p++
	}
	return p == len(pattern)
}

// validateToolPattern rejects a grant that could never match a tool name.
// A wildcard is allowed wherever a name is.
func validateToolPattern(pattern string) error {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return fmt.Errorf("tool name required")
	}
	if pattern == "mcp" || isMCPServerGrant(pattern) {
		return nil
	}
	for _, r := range pattern {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '_' || r == '-' || r == '*' || r == '?':
		default:
			return fmt.Errorf("invalid tool name %q", pattern)
		}
	}
	return nil
}

// isToolPattern reports whether this grant is a wildcard rather than one name.
func isToolPattern(grant string) bool {
	grant = strings.TrimSpace(grant)
	return grant == "mcp" || isMCPServerGrant(grant) || strings.ContainsAny(grant, "*?")
}
