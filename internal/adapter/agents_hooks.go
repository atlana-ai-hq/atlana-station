package adapter

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/atlana-ai-hq/atlana-station/internal/i18n"

	"gopkg.in/yaml.v3"

	"github.com/atlana-ai-hq/atlana-station/internal/manifest"
)

// AgentsAdapter is implemented by adapters that install subagents.
type AgentsAdapter interface {
	AgentsRoot(scope Scope, env Env) (string, error)
	// Subagent translates the canonical subagent: file name inside AgentsRoot,
	// content and warnings (e.g. a tool with no equivalent).
	Subagent(s manifest.Subagent) (file string, content []byte, notes []string, err error)
}

// HooksAdapter is implemented by adapters that wire native hooks.
//
// For each event used, atlana registers one entry that calls
// `station hook dispatch`; the dispatcher runs the scripts (ADR 0005).
type HooksAdapter interface {
	HooksConfig(scope Scope, env Env) (ConfigFile, error)
	// HookEvent translates the canonical event (pre_tool…) to the native one.
	HookEvent(event string) (string, bool)
	// ToolCategory translates the native tool name to shell|edit|write|read|mcp ("" if unknown).
	ToolCategory(native string) string
	// HookEntry is the item of the hooks.<event> array that calls the dispatcher.
	HookEntry(nativeEvent, command string) map[string]any
}

// toolMap translates abstract tools; "" = no equivalent.
func mapTools(agent string, tools []string, table map[string][]string) ([]string, []string) {
	var out, notes []string
	seen := map[string]bool{}
	for _, t := range tools {
		native, ok := table[t]
		if !ok || len(native) == 0 {
			notes = append(notes, i18n.Sprintf("%s: the tool %q has no safe equivalent and was left out", agent, t))
			continue
		}
		for _, n := range native {
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	return out, notes
}

func renderAgent(front map[string]any, order []string, body string) ([]byte, error) {
	var b strings.Builder
	b.WriteString("---\n")
	for _, k := range order {
		v, ok := front[k]
		if !ok {
			continue
		}
		y, err := yaml.Marshal(map[string]any{k: v})
		if err != nil {
			return nil, err
		}
		b.Write(y)
	}
	b.WriteString("---\n\n")
	b.WriteString(body)
	return []byte(b.String()), nil
}

// subagentWithTools builds the common frontmatter and refuses the case where the
// requested list vanishes entirely (in the agent, an empty list = every tool).
func subagentWithTools(agent string, s manifest.Subagent, table map[string][]string) (map[string]any, []string, error) {
	front := map[string]any{"name": s.Name, "description": s.Description}
	if len(s.Tools) == 0 {
		return front, nil, nil
	}
	tools, notes := mapTools(agent, s.Tools, table)
	if len(tools) == 0 {
		return nil, notes, i18n.Errorf("none of the requested tools has an equivalent; installing would give access to all of them")
	}
	front["tools"] = tools
	return front, notes, nil
}

var claudeTools = map[string][]string{
	"read": {"Read"}, "search": {"Grep", "Glob"}, "edit": {"Edit"}, "write": {"Write"},
	"shell": {"Bash"}, "web": {"WebFetch", "WebSearch"},
	// shell:readonly and mcp: Claude Code has no portable way to restrict them.
	"shell:readonly": nil, "mcp": nil,
}

// claude: subagents in .claude/agents/<name>.md.
func (claude) AgentsRoot(scope Scope, env Env) (string, error) {
	return scopedDir(scope, env, ".claude", "agents")
}
func (claude) Subagent(s manifest.Subagent) (string, []byte, []string, error) {
	front, notes, err := subagentWithTools("claude", s, claudeTools)
	if err != nil {
		return "", nil, notes, err
	}
	if tools, ok := front["tools"].([]string); ok {
		front["tools"] = strings.Join(tools, ", ")
	}
	front["model"] = map[string]string{"inherit": "inherit", "fast": "haiku", "smart": "opus"}[s.Model]
	b, err := renderAgent(front, []string{"name", "description", "tools", "model"}, s.Body)
	return s.Name + ".md", b, notes, err
}

// toolEntry builds the item that calls the dispatcher; tool events match everything ("*").
func toolEntry(nativeEvent, command string, toolEvents ...string) map[string]any {
	item := map[string]any{"hooks": []any{map[string]any{"type": "command", "command": command}}}
	for _, e := range toolEvents {
		if e == nativeEvent {
			item["matcher"] = "*"
		}
	}
	return item
}

var claudeEvents = map[string]string{
	"pre_tool": "PreToolUse", "post_tool": "PostToolUse", "prompt_submit": "UserPromptSubmit",
	"session_start": "SessionStart", "stop": "Stop",
	"post_tool_failure": "PostToolUseFailure", "session_end": "SessionEnd",
}

// claude: hooks in ~/.claude/settings.json or <project>/.claude/settings.json.
func (claude) HooksConfig(scope Scope, env Env) (ConfigFile, error) {
	path, err := scopedDir(scope, env, ".claude", "settings.json")
	return ConfigFile{Path: path, Format: FormatJSON, Section: "hooks"}, err
}
func (claude) HookEvent(e string) (string, bool) { n, ok := claudeEvents[e]; return n, ok }
func (claude) ToolCategory(native string) string {
	switch {
	case native == "Bash":
		return "shell"
	case native == "Edit" || native == "MultiEdit" || native == "NotebookEdit":
		return "edit"
	case native == "Write":
		return "write"
	case native == "Read" || native == "Grep" || native == "Glob" || native == "LS":
		return "read"
	case strings.HasPrefix(native, "mcp__"):
		return "mcp"
	}
	return ""
}
func (claude) HookEntry(nativeEvent, command string) map[string]any {
	return toolEntry(nativeEvent, command, "PreToolUse", "PostToolUse", "PostToolUseFailure")
}

// ShellQuote quotes an argument for the shell agents use in hooks.
func ShellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// DispatchCommand is the command registered in the agent's config for an event.
func DispatchCommand(exe, agent, event, dir string) string {
	return fmt.Sprintf("%s hook dispatch --agent %s --event %s --dir %s", ShellQuote(exe), agent, event, ShellQuote(filepath.Clean(dir)))
}

// codex: hooks in hooks.json in $CODEX_HOME (or ~/.codex) or <project>/.codex,
// with Claude Code's event names and payload (checked with codex-cli 0.174.0).
// Codex has no failure event: a failed command arrives as PostToolUse with no
// exit code, so its outcome is "unknown" (hookrun). Codex runs a hook only
// after the user trusts it once in Codex.
var codexEvents = map[string]string{
	"pre_tool": "PreToolUse", "post_tool": "PostToolUse", "prompt_submit": "UserPromptSubmit",
	"session_start": "SessionStart", "stop": "Stop",
}

func (codex) HooksConfig(scope Scope, env Env) (ConfigFile, error) {
	var path string
	var err error
	if scope == ScopeUser && env.Getenv != nil && env.Getenv("CODEX_HOME") != "" {
		path = filepath.Join(env.Getenv("CODEX_HOME"), "hooks.json")
	} else {
		path, err = scopedDir(scope, env, ".codex", "hooks.json")
	}
	return ConfigFile{Path: path, Format: FormatJSON, Section: "hooks"}, err
}
func (codex) HookEvent(e string) (string, bool) { n, ok := codexEvents[e]; return n, ok }
func (codex) ToolCategory(native string) string {
	switch {
	case native == "Bash" || native == "shell" || native == "exec_command":
		return "shell"
	case native == "apply_patch" || native == "Edit":
		return "edit"
	case native == "Write":
		return "write"
	case strings.HasPrefix(native, "mcp__"):
		return "mcp"
	}
	return ""
}

// HookEntry: a matcher group without a matcher, as Codex documents it.
func (codex) HookEntry(nativeEvent, command string) map[string]any {
	return map[string]any{"hooks": []any{map[string]any{"type": "command", "command": command}}}
}

// cursor: hooks in ~/.cursor/hooks.json or <project>/.cursor/hooks.json
// (version: 1, flat {command} items; camelCase events).
var cursorEvents = map[string]string{
	"pre_tool": "preToolUse", "post_tool": "postToolUse", "prompt_submit": "beforeSubmitPrompt",
	"session_start": "sessionStart", "stop": "stop",
	"post_tool_failure": "postToolUseFailure", "session_end": "sessionEnd",
}

func (cursor) HooksConfig(scope Scope, env Env) (ConfigFile, error) {
	path, err := scopedDir(scope, env, ".cursor", "hooks.json")
	return ConfigFile{Path: path, Format: FormatJSON, Section: "hooks"}, err
}
func (cursor) HookEvent(e string) (string, bool) { n, ok := cursorEvents[e]; return n, ok }
func (cursor) ToolCategory(native string) string {
	switch {
	case native == "Shell":
		return "shell"
	case native == "Write":
		return "write"
	case native == "Read" || native == "Grep" || native == "Glob" || native == "LS":
		return "read"
	case native == "Edit" || native == "StrReplace" || native == "ApplyPatch":
		return "edit"
	case native == "Delete":
		return "write"
	case strings.HasPrefix(native, "MCP:") || strings.HasPrefix(native, "mcp__"):
		return "mcp"
	}
	return ""
}

// HookEntry: Cursor uses a flat {command} item (not Claude's nested hooks array).
func (cursor) HookEntry(nativeEvent, command string) map[string]any {
	return map[string]any{"command": command}
}
