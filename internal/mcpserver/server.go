// Package mcpserver exposes the atlana CLI to agents as an MCP server over
// stdio (JSON-RPC 2.0, one message per line).
//
// Every tool is read-only: it can list, validate and plan, but never apply.
// Installing or removing a pack stays a decision the user makes in the
// terminal, where the plan is shown before anything is written.
package mcpserver

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// ProtocolVersion is the newest MCP revision this server implements.
const ProtocolVersion = "2025-06-18"

// Runner runs an atlana command and returns what it printed and its exit code.
type Runner func(args []string) (stdout, stderr string, code int)

// Server answers MCP requests by running atlana commands.
type Server struct {
	Run     Runner
	Version string
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

const (
	codeParse          = -32700
	codeInvalidRequest = -32600
	codeNoMethod       = -32601
	codeInvalidParams  = -32602
)

// Serve reads requests from in until EOF and writes responses to out.
func (s *Server) Serve(in io.Reader, out io.Writer) error {
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	enc := json.NewEncoder(out)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if resp := s.handle([]byte(line)); resp != nil {
			if err := enc.Encode(resp); err != nil {
				return err
			}
		}
	}
	return sc.Err()
}

func (s *Server) handle(line []byte) *response {
	var req request
	if err := json.Unmarshal(line, &req); err != nil {
		return &response{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{codeParse, "parse error"}}
	}
	// Notifications (no id) never get a response.
	if len(req.ID) == 0 {
		return nil
	}
	resp := &response{JSONRPC: "2.0", ID: req.ID}
	if req.JSONRPC != "2.0" || req.Method == "" {
		resp.Error = &rpcError{codeInvalidRequest, "invalid request"}
		return resp
	}
	switch req.Method {
	case "initialize":
		resp.Result = s.initialize(req.Params)
	case "ping":
		resp.Result = struct{}{}
	case "tools/list":
		resp.Result = map[string]any{"tools": toolList()}
	case "tools/call":
		res, err := s.call(req.Params)
		if err != nil {
			resp.Error = err
		} else {
			resp.Result = res
		}
	default:
		resp.Error = &rpcError{codeNoMethod, "method not found: " + req.Method}
	}
	return resp
}

func (s *Server) initialize(params json.RawMessage) map[string]any {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(params, &p)
	version := ProtocolVersion
	// Older clients get their own revision back: the tools subset we use is the same.
	if p.ProtocolVersion != "" && p.ProtocolVersion < ProtocolVersion {
		version = p.ProtocolVersion
	}
	return map[string]any{
		"protocolVersion": version,
		"capabilities":    map[string]any{"tools": map[string]any{}},
		"serverInfo":      map[string]any{"name": "station", "version": s.Version},
		"instructions": "Read-only access to the atlana CLI: detect agents, validate packs, " +
			"show what is installed and preview install plans. Nothing here writes to the agents' " +
			"folders; to install, show the plan to the user and let them run `station install` themselves.",
	}
}

func (s *Server) call(params json.RawMessage) (map[string]any, *rpcError) {
	var p struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, &rpcError{codeInvalidParams, "invalid params"}
	}
	t, ok := findTool(p.Name)
	if !ok {
		return nil, &rpcError{codeInvalidParams, "unknown tool: " + p.Name}
	}
	args, err := t.args(p.Arguments)
	if err != nil {
		return toolResult(err.Error(), true), nil
	}
	stdout, stderr, code := s.Run(args)
	text := strings.TrimRight(stdout, "\n")
	if stderr = strings.TrimRight(stderr, "\n"); stderr != "" {
		if text != "" {
			text += "\n\n"
		}
		text += stderr
	}
	if code != 0 {
		text += fmt.Sprintf("\n\n(exit code %d)", code)
	}
	return toolResult(strings.TrimSpace(text), code != 0), nil
}

func toolResult(text string, isError bool) map[string]any {
	if text == "" {
		text = "(no output)"
	}
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": text}},
		"isError": isError,
	}
}
