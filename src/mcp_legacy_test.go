package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// fakeMCPServer is a stdio MCP server that only speaks the modern 2026-07-28
// protocol, like FastMCP 4.x, and needs a while to boot. While it boots it
// ignores input, so the client's server/discover probe times out, it falls back
// to the legacy initialize handshake, and the server rejects that handshake.
// It runs inside the test binary; TestMain dispatches to it on the env var.
func fakeMCPServer() {
	time.Sleep(6 * time.Second)
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	send := func(v any) {
		out, err := json.Marshal(v)
		if err == nil {
			fmt.Fprintln(os.Stdout, string(out))
		}
	}
	for sc.Scan() {
		var msg struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		if json.Unmarshal(sc.Bytes(), &msg) != nil || msg.ID == nil {
			continue
		}
		switch msg.Method {
		case "initialize":
			send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{
				"code":    mcpUnsupportedProtocolVersion,
				"message": `unsupported protocol version: "2025-11-25" (supported: [2026-07-28])`,
				"data": map[string]any{
					"requested": "2025-11-25",
					"supported": []string{"2026-07-28"},
				},
			}})
		case "server/discover":
			send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{
				"supportedVersions": []string{"2026-07-28"},
				"capabilities":      map[string]any{"tools": map[string]any{}},
				"_meta": map[string]any{
					"io.modelcontextprotocol/serverInfo": map[string]any{"name": "slow-modern", "version": "0"},
				},
			}})
		case "tools/list":
			send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{
				"tools": []any{map[string]any{"name": "ping", "inputSchema": map[string]any{"type": "object"}}},
			}})
		default:
			send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32601, "message": "method not found"}})
		}
	}
}

const mcpUnsupportedProtocolVersion = -32022

func TestMCPConnectsToAModernServerThatIsSlowToBoot(t *testing.T) {
	m := NewMCPManager()
	defer m.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	m.ConnectAll(ctx, map[string]MCPServerConfig{
		"slow": {Command: os.Args[0], Env: map[string]string{"KEIMLING_FAKE_MCP": "1"}},
	})
	st := m.Status()
	if len(st) != 1 || st[0].Status != "connected" {
		t.Fatalf("status %+v, log %q", st, m.Log("slow"))
	}
	if len(st[0].Tools) != 1 || !strings.HasSuffix(st[0].Tools[0], "ping") {
		t.Fatalf("tools %v", st[0].Tools)
	}
}
