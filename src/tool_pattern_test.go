package main

import "testing"

func TestToolAllowedPatterns(t *testing.T) {
	cases := []struct {
		pattern, tool string
		want          bool
	}{
		// one exact tool
		{"exec", "exec", true},
		{"exec", "read_file", false},
		{"read_file", "exec", false},
		// legacy aliases still match
		{"create_watch", "set_alarm", true},
		{"set_alarm", "create_watch", true},
		// every MCP tool
		{"mcp", "mcp__Operations__compose_file", true},
		{"mcp", "exec", false},
		// one whole server
		{"mcp__Operations", "mcp__Operations__compose_file", true},
		{"mcp__Operations", "mcp__Operations__get_template", true},
		{"mcp__Operations", "mcp__XMPP_MCP__send_message", false},
		{"mcp__Operations", "mcp__OperationsX__y", false},
		// wildcards
		{"mcp__Operations__*", "mcp__Operations__compose_file", true},
		{"mcp__Operations__*", "mcp__XMPP_MCP__send_message", false},
		{"mcp__*__read_*", "mcp__Operations__read_file", true},
		{"mcp__*__read_*", "mcp__Operations__write_file", false},
		{"mcp__XMPP_MCP__*message", "mcp__XMPP_MCP__send_message", true},
		{"*", "anything", true},
		{"exe?", "exec", true},
		{"exe?", "exe", false},
		// empty never matches
		{"", "exec", false},
		{"exec", "", false},
		// a star spans segments, as written
		{"mcp__Operations*", "mcp__Operations__compose_file", true},
	}
	for _, c := range cases {
		if got := toolAllowed(c.pattern, c.tool); got != c.want {
			t.Errorf("toolAllowed(%q, %q) = %v, want %v", c.pattern, c.tool, got, c.want)
		}
	}
}

func TestValidateToolPattern(t *testing.T) {
	good := []string{"exec", "mcp", "mcp__Operations", "mcp__Operations__compose_file", "mcp__*__read_*", "*", "exe?"}
	for _, p := range good {
		if err := validateToolPattern(p); err != nil {
			t.Errorf("validateToolPattern(%q) = %v, want nil", p, err)
		}
	}
	bad := []string{"", "  ", "mcp server", "exec;rm", "mcp__a__b/c", "öffne"}
	for _, p := range bad {
		if err := validateToolPattern(p); err == nil {
			t.Errorf("validateToolPattern(%q) accepted, want error", p)
		}
	}
}

// A credential allowed for a whole server must not be injected into a tool whose
// schema has no such argument.
func TestPrepareToolArgsSkipsUndeclaredArgument(t *testing.T) {
	dir := t.TempDir()
	b := NewCredentialBroker(dir + "/config.json")
	if err := b.Create("pw"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Upsert(Credential{
		ID: "x", Name: "Ops", Type: "password", AllowedTools: []string{"mcp__Operations"},
	}, "sekrit", true); err != nil {
		t.Fatal(err)
	}
	// The tool declares no password argument: auto-pick leaves the call alone.
	out, sec, err := b.prepareToolArgs("mcp__Operations__compose_file", `{"project":"p"}`, map[string]bool{"project": true})
	if err != nil || sec != "" {
		t.Fatalf("auto-pick: %v %q", err, sec)
	}
	if out != `{"project":"p"}` {
		t.Fatalf("args changed: %s", out)
	}
	// Naming the credential explicitly is an error: the caller asked for a secret
	// the tool cannot take.
	if _, _, err := b.prepareToolArgs("mcp__Operations__compose_file", `{"project":"p","credential_id":"x"}`, map[string]bool{"project": true}); err == nil {
		t.Fatal("explicit credential for an undeclared argument should fail")
	}
	// A tool that does declare it gets the secret.
	out, sec, err = b.prepareToolArgs("mcp__Operations__write_secret", `{"project":"p"}`, map[string]bool{"project": true, "password": true})
	if err != nil || sec != "sekrit" {
		t.Fatalf("declared argument: %v %q", err, sec)
	}
	if out != `{"password":"sekrit","project":"p"}` {
		t.Fatalf("args: %s", out)
	}
}
