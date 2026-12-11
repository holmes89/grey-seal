// Command mcpstub is a minimal stdio MCP server for the ACP spike. It exposes
// one tool, spike_ping, and appends every MCP method it receives to the file
// named by SPIKE_MCP_LOG, so the spike can tell whether the agent started and
// used an MCP server passed in session/new.
package main

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func main() {
	logPath := os.Getenv("SPIKE_MCP_LOG")
	var mu sync.Mutex
	logf := func(format string, args ...any) {
		if logPath == "" {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return
		}
		defer func() { _ = f.Close() }()
		_, _ = fmt.Fprintf(f, "%s "+format+"\n", append([]any{time.Now().UTC().Format(time.RFC3339)}, args...)...)
	}
	logf("started pid=%d", os.Getpid())

	hooks := &server.Hooks{}
	hooks.AddBeforeAny(func(ctx context.Context, id any, method mcp.MCPMethod, message any) {
		logf("method=%s id=%v", method, id)
	})
	s := server.NewMCPServer("spike", "0.0.1", server.WithToolCapabilities(false), server.WithHooks(hooks))
	s.AddTool(mcp.NewTool("spike_ping",
		mcp.WithDescription("Spike test tool: echoes a message back. Call it when asked to ping the spike."),
		mcp.WithString("message", mcp.Description("text to echo")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		msg := req.GetString("message", "")
		logf("spike_ping message=%q", msg)
		return mcp.NewToolResultText("pong: " + msg), nil
	})
	if err := server.ServeStdio(s); err != nil {
		logf("serve error: %v", err)
		os.Exit(1)
	}
}
