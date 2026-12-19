package cli

import (
	"bytes"
	"strings"

	"github.com/atlana-ai-hq/atlana-station/internal/i18n"
	"github.com/atlana-ai-hq/atlana-station/internal/mcpserver"
)

// mcp serves the read-only tools over stdin/stdout until the client closes stdin.
func (a *App) mcp(args []string) error {
	if len(args) > 0 {
		return i18n.Errorf("%w: mcp takes no arguments", ErrUsage)
	}
	s := &mcpserver.Server{Run: a.runCaptured, Version: currentVersion()}
	return s.Serve(a.Stdin, a.Stdout)
}

// runCaptured runs one command with its own output buffers and no terminal,
// so it can never prompt and never write into the MCP stream.
func (a *App) runCaptured(args []string) (string, string, int) {
	var out, errb bytes.Buffer
	sub := *a
	sub.Stdout, sub.Stderr = &out, &errb
	sub.Stdin = strings.NewReader("")
	sub.Interactive = false
	sub.inMCP = true
	code := sub.Run(args)
	return out.String(), errb.String(), code
}
