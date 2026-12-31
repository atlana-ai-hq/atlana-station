package adapter

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/atlana-ai-hq/atlana-station/internal/i18n"

	"github.com/atlana-ai-hq/atlana-station/internal/manifest"
)

// configHome is $XDG_CONFIG_HOME, or ~/.config.
func configHome(env Env) (string, error) {
	if env.Getenv != nil {
		if x := env.Getenv("XDG_CONFIG_HOME"); x != "" {
			return x, nil
		}
	}
	if env.Home == "" {
		return scopedDir(ScopeUser, env) // returns the empty-base error
	}
	return filepath.Join(env.Home, ".config"), nil
}

// crush: skills in $CRUSH_SKILLS_DIR or ~/.config/crush/skills, and
// <project>/.crush/skills. Crush's config is now crushrc (a shell script; the
// JSON is deprecated), so MCP, hooks and rules aren't written yet: atlana
// doesn't edit the user's shell scripts (ADR 0009).
type crush struct{}

func (crush) ID() string   { return "crush" }
func (crush) Name() string { return "Crush" }
func (crush) Detect(env Env) Detection {
	dirs := []string{filepath.Join(env.Home, ".config", "crush")}
	if c, err := configHome(env); err == nil {
		dirs = append(dirs, filepath.Join(c, "crush"))
	}
	return detectBy(env, []string{"crush"}, dirs)
}
func (crush) Supports(m manifest.Module) bool { return m == manifest.ModuleSkills }
func (crush) SkillsRoot(scope Scope, env Env) (string, error) {
	if scope != ScopeUser {
		return scopedDir(scope, env, ".crush", "skills")
	}
	if env.Getenv != nil {
		if d := env.Getenv("CRUSH_SKILLS_DIR"); d != "" {
			return d, nil
		}
	}
	c, err := configHome(env)
	if err != nil {
		return "", err
	}
	return filepath.Join(c, "crush", "skills"), nil
}

// opencode: skills in ~/.config/opencode/skills and <project>/.opencode/skills;
// MCP merged into opencode.json(c) (the "mcp" section, V1 shape, which OpenCode
// 1.18 reads and normalizes V2 to); subagents in agents/<name>.md with
// mode: subagent and a permission map (ADR 0010).
type opencode struct{}

func (opencode) ID() string   { return "opencode" }
func (opencode) Name() string { return "OpenCode" }
func (opencode) Detect(env Env) Detection {
	dirs := []string{filepath.Join(env.Home, ".opencode")}
	if c, err := configHome(env); err == nil {
		dirs = append(dirs, filepath.Join(c, "opencode"))
	}
	return detectBy(env, []string{"opencode"}, dirs)
}
func (opencode) Supports(m manifest.Module) bool {
	return m == manifest.ModuleSkills || m == manifest.ModuleMCP || m == manifest.ModuleAgents ||
		m == manifest.ModuleRules || m == manifest.ModuleHooks || m == manifest.ModuleCommands
}
func (opencode) SkillsRoot(scope Scope, env Env) (string, error) {
	return opencodeDir(scope, env, ".opencode", "skills")
}
func (opencode) AgentsRoot(scope Scope, env Env) (string, error) {
	return opencodeDir(scope, env, ".opencode", "agents")
}

// opencodeDir: user in $XDG_CONFIG_HOME/opencode/<sub>, project in <project>/<projSub...>.
func opencodeDir(scope Scope, env Env, projSub ...string) (string, error) {
	if scope != ScopeUser {
		return scopedDir(scope, env, projSub...)
	}
	c, err := configHome(env)
	if err != nil {
		return "", err
	}
	return filepath.Join(c, "opencode", projSub[len(projSub)-1]), nil
}

// MCPConfig uses opencode.jsonc if it already exists (the merge refuses
// comments) and opencode.json otherwise. In the project, the file is at the root.
func (opencode) MCPConfig(scope Scope, env Env) (ConfigFile, error) {
	var dir string
	var err error
	if scope == ScopeUser {
		var c string
		c, err = configHome(env)
		dir = filepath.Join(c, "opencode")
	} else {
		dir, err = scopedDir(scope, env)
	}
	if err != nil {
		return ConfigFile{}, err
	}
	path := filepath.Join(dir, "opencode.json")
	if st, e := os.Stat(filepath.Join(dir, "opencode.jsonc")); e == nil && st.Mode().IsRegular() {
		path = filepath.Join(dir, "opencode.jsonc")
	}
	return ConfigFile{Path: path, Format: FormatJSON, Section: "mcp"}, nil
}

// MCPServer: stdio becomes type local with command as an array and environment;
// HTTP and SSE become type remote. ${VAR} becomes {env:VAR}.
func (opencode) MCPServer(def map[string]any, packDir string) (map[string]any, error) {
	s := prepare(def, packDir, func(n string) string { return "{env:" + n + "}" })
	if _, ok := s["cwd"]; ok {
		return nil, i18n.New("opencode: cwd isn't supported in a local MCP server")
	}
	if u, ok := s["url"]; ok {
		out := map[string]any{"type": "remote", "url": u}
		if h, ok := s["headers"]; ok {
			out["headers"] = h
		}
		return out, nil
	}
	cmd, _ := s["command"].(string)
	if cmd == "" {
		return nil, i18n.New("opencode: server without command or url")
	}
	argv := []any{cmd}
	if args, ok := s["args"].([]any); ok {
		argv = append(argv, args...)
	}
	out := map[string]any{"type": "local", "command": argv}
	if e, ok := s["env"]; ok {
		out["environment"] = e
	}
	return out, nil
}

// Subagent: OpenCode controls tools through permissions: edit (covers write),
// bash and webfetch. Read and search are always allowed.
func (opencode) Subagent(s manifest.Subagent) (string, []byte, []string, error) {
	front := map[string]any{"description": s.Description, "mode": "subagent"}
	var notes []string
	if len(s.Tools) > 0 {
		has := map[string]bool{}
		for _, t := range s.Tools {
			has[t] = true
		}
		allow := func(b bool) string {
			if b {
				return "allow"
			}
			return "deny"
		}
		perm := map[string]string{"edit": allow(has["edit"] || has["write"]), "webfetch": allow(has["web"])}
		switch {
		case has["shell"]:
			perm["bash"] = "allow"
		case has["shell:readonly"]:
			perm["bash"] = "ask"
			notes = append(notes, i18n.Sprintf("opencode: %s asks for shell:readonly; OpenCode can't restrict to read-only, so every command asks for confirmation (bash: ask)", s.Name))
		default:
			perm["bash"] = "deny"
		}
		if has["edit"] != has["write"] {
			notes = append(notes, i18n.Sprintf("opencode: edit and write are a single permission; %s can do both", s.Name))
		}
		if !has["mcp"] {
			notes = append(notes, i18n.Sprintf("opencode: MCP tools aren't restricted per subagent; %s still sees the enabled ones", s.Name))
		}
		front["permission"] = perm
	}
	if s.Model != "inherit" && s.Model != "" {
		notes = append(notes, i18n.Sprintf("opencode: model %q has no stable alias; the subagent %s uses the session's model", s.Model, s.Name))
	}
	b, err := renderAgent(front, []string{"description", "mode", "permission"}, s.Body)
	return s.Name + ".md", b, notes, err
}

// RulesConfigAdapter is implemented by agents that only load rules listed in
// their own config (e.g. OpenCode's "instructions"). The files still belong to
// atlana; the config gets one item per pack, owned in the lock.
type RulesConfigAdapter interface {
	RulesConfig(pack string, scope Scope, env Env) (cfg ConfigFile, entry string, err error)
}

// PluginHooksAdapter is implemented by agents whose hooks are code plugins, not
// config items: atlana generates one plugin per pack that calls
// `station hook dispatch --pack <pack>` (ADR 0011).
type PluginHooksAdapter interface {
	HookEvent(event string) (string, bool)
	ToolCategory(native string) string
	PluginsDir(scope Scope, env Env) (string, error)
	HookPlugin(pack, exe, dir string, events []string) (file string, content []byte)
}

// opencode, rules: each rule becomes a flat file in atlana/atlana-<pack>/,
// because an absolute instructions item only expands the glob in the last segment.
func (opencode) RulesRoot(scope Scope, env Env) (string, error) {
	return opencodeDir(scope, env, ".opencode", "atlana")
}

func (o opencode) Rules(pack string, files []RuleFile, scope Scope, env Env) ([]RuleOutput, []string, error) {
	root, err := o.RulesRoot(scope, env)
	if err != nil {
		return nil, nil, err
	}
	seen := map[string]string{}
	out := make([]RuleOutput, 0, len(files))
	for _, f := range files {
		name := strings.ReplaceAll(strings.TrimSuffix(f.Rel, filepath.Ext(f.Rel)), "/", "-") + ".md"
		if prev, ok := seen[name]; ok {
			return nil, nil, i18n.Errorf("opencode: %s and %s become the same file %s", prev, f.Rel, name)
		}
		seen[name] = f.Rel
		out = append(out, RuleOutput{Path: filepath.Join(root, "atlana-"+pack, name), Content: f.Content})
	}
	return out, nil, nil
}

func (o opencode) RulesConfig(pack string, scope Scope, env Env) (ConfigFile, string, error) {
	cfg, err := o.MCPConfig(scope, env)
	if err != nil {
		return ConfigFile{}, "", err
	}
	cfg.Section = "instructions"
	if scope == ScopeUser {
		root, err := o.RulesRoot(scope, env)
		return cfg, filepath.Join(root, "atlana-"+pack, "*.md"), err
	}
	// In the project, a relative path: OpenCode searches from the current directory.
	return cfg, ".opencode/atlana/atlana-" + pack + "/*.md", nil
}

var opencodeEvents = map[string]string{
	"pre_tool": "tool.execute.before", "post_tool": "tool.execute.after",
	"session_start": "session.created", "stop": "session.idle",
}

func (opencode) HookEvent(e string) (string, bool) { n, ok := opencodeEvents[e]; return n, ok }

var opencodeBuiltinTools = map[string]string{
	"bash": "shell", "edit": "edit", "multiedit": "edit", "patch": "edit", "apply_patch": "edit",
	"write": "write", "read": "read", "glob": "read", "grep": "read", "list": "read",
	"webfetch": "", "websearch": "", "codesearch": "", "task": "", "todowrite": "", "todoread": "",
	"skill": "", "question": "", "lsp": "",
}

// ToolCategory: MCP tools show up as <server>_<tool>.
func (opencode) ToolCategory(native string) string {
	if c, ok := opencodeBuiltinTools[native]; ok {
		return c
	}
	if strings.Contains(native, "_") {
		return "mcp"
	}
	return ""
}

func (opencode) PluginsDir(scope Scope, env Env) (string, error) {
	return opencodeDir(scope, env, ".opencode", "plugins")
}

// HookPlugin generates an OpenCode V1 plugin (the format 1.18 loads from
// plugins/). Exit 2 from the dispatcher in tool.execute.before denies the tool.
func (opencode) HookPlugin(pack, exe, dir string, events []string) (string, []byte) {
	q := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	ident := strings.NewReplacer("-", "_", ".", "_").Replace(pack)
	has := map[string]bool{}
	for _, e := range events {
		has[e] = true
	}
	var b strings.Builder
	fmt.Fprintf(&b, "// Generated by atlana for the pack %s. Don't edit: atlana updates and removes this file.\n", pack)
	b.WriteString("import { spawnSync } from \"node:child_process\";\n\n")
	fmt.Fprintf(&b, "const EXE = %s;\nconst DIR = %s;\nconst PACK = %s;\n\n", q(exe), q(filepath.Clean(dir)), q(pack))
	b.WriteString(`function dispatch(event, payload, block) {
  const r = spawnSync(EXE, ["hook", "dispatch", "--agent", "opencode", "--event", event, "--dir", DIR, "--pack", PACK], {
    input: JSON.stringify(payload),
    encoding: "utf8",
    timeout: 120000,
  });
  if (block && r.status === 2) {
    throw new Error((r.stderr || "").trim() || "action denied by a station hook (" + event + ")");
  }
}

`)
	fmt.Fprintf(&b, "export const AtlanaHooks_%s = async ({ directory }) => ({\n", ident)
	if has["pre_tool"] {
		b.WriteString(`  "tool.execute.before": async (input, output) => {
    dispatch("pre_tool", { tool_name: input.tool, tool_input: (output && output.args) || {}, session_id: input.sessionID, cwd: directory }, true);
  },
`)
	}
	if has["post_tool"] {
		b.WriteString(`  "tool.execute.after": async (input) => {
    dispatch("post_tool", { tool_name: input.tool, tool_input: input.args || {}, session_id: input.sessionID, cwd: directory }, false);
  },
`)
	}
	if has["session_start"] || has["stop"] {
		b.WriteString("  event: async ({ event }) => {\n    const type = event && event.type;\n")
		if has["session_start"] {
			b.WriteString(`    if (type === "session.created") dispatch("session_start", { cwd: directory }, false);` + "\n")
		}
		if has["stop"] {
			b.WriteString(`    if (type === "session.idle") dispatch("stop", { cwd: directory }, false);` + "\n")
		}
		b.WriteString("  },\n")
	}
	b.WriteString("});\n")
	return "atlana-" + pack + ".js", []byte(b.String())
}
