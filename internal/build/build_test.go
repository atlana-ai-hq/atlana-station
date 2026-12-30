package build

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/atlana-ai-hq/atlana-station/internal/manifest"
)

func write(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

// full pack: skill, rule, subagent, hook, two MCP servers and a support bin/.
func pack(t *testing.T) *manifest.Pack {
	t.Helper()
	d := t.TempDir()
	write(t, filepath.Join(d, "atlana.yaml"), `apiVersion: atlana/v1
kind: Pack
name: demo
version: 1.2.0
description: Test pack.
license: MIT
authors: [alguem]
modules:
  rules: [AGENTS.md]
  skills: [hi]
  agents: [planner]
  hooks: [guard]
  mcp: [local, secret]
  commands: [greet]
requires:
  env: [TOKEN]
`, 0o644)
	write(t, filepath.Join(d, "AGENTS.md"), "# Regras\n", 0o644)
	write(t, filepath.Join(d, "skills", "hi", "SKILL.md"), "---\nname: hi\ndescription: Says hi.\n---\nhi\n", 0o644)
	write(t, filepath.Join(d, "agents", "planner.md"), "---\nname: planner\ndescription: Plans.\ntools: [read]\n---\n\nPlan.\n", 0o644)
	write(t, filepath.Join(d, "hooks", "guard", "hook.yaml"), "name: guard\nevent: pre_tool\nmatch:\n  tool: [edit]\nrun: ./run.sh\nfallback: rule\n", 0o644)
	write(t, filepath.Join(d, "hooks", "guard", "run.sh"), "#!/bin/sh\nexit 2\n", 0o755)
	write(t, filepath.Join(d, "hooks", "guard", "rule.md"), "Don't edit.\n", 0o644)
	write(t, filepath.Join(d, "bin", "srv"), "#!/bin/sh\n", 0o755)
	write(t, filepath.Join(d, "commands", "greet.md"), "---\ndescription: Says hi.\n---\nHi, $ARGUMENTS.\n", 0o644)
	write(t, filepath.Join(d, "mcp.json"), `{"mcpServers": {
  "local": {"command": "${PLUGIN_ROOT}/bin/srv", "args": ["--root", "${PLUGIN_ROOT}"]},
  "secret": {"command": "npx", "env": {"TOKEN": "${TOKEN}"}}
}}`, 0o644)
	p, rep, err := manifest.Load(d)
	if err != nil {
		t.Fatalf("%v %v", err, rep.Issues)
	}
	return p
}

func files(r *Result) map[string]File {
	m := map[string]File{}
	for _, f := range r.Files {
		m[f.Path] = f
	}
	return m
}

func jsonOf(t *testing.T, f File) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal(f.Content, &v); err != nil {
		t.Fatalf("%s: %v\n%s", f.Path, err, f.Content)
	}
	return v
}

func notes(r *Result) string { return strings.Join(r.Notes, "\n") }

func TestClaudePlugin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("hooks are shell scripts, which Windows can't run")
	}
	r, err := Build(pack(t), ClaudePlugin, nil)
	if err != nil {
		t.Fatal(err)
	}
	fs := files(r)
	for _, p := range []string{".claude-plugin/plugin.json", "skills/hi/SKILL.md", "agents/planner.md", ".mcp.json", "bin/srv"} {
		if _, ok := fs[p]; !ok {
			t.Errorf("missing %s", p)
		}
	}
	if _, ok := fs["hooks/hooks.json"]; ok {
		t.Error("hooks aren't included without --only hooks")
	}
	m := jsonOf(t, fs[".claude-plugin/plugin.json"])
	if m["name"] != "demo" || m["version"] != "1.2.0" || m["author"].(map[string]any)["name"] != "alguem" {
		t.Errorf("plugin.json: %v", m)
	}
	srv := jsonOf(t, fs[".mcp.json"])["mcpServers"].(map[string]any)["local"].(map[string]any)
	if srv["command"] != "${CLAUDE_PLUGIN_ROOT}/bin/srv" {
		t.Errorf("Claude's PLUGIN_ROOT: %v", srv)
	}
	if !strings.Contains(notes(r), "rules: Claude Code plugins") || !strings.Contains(notes(r), "included in the artifact only with --only hooks") {
		t.Errorf("notas: %s", notes(r))
	}

	r, _ = Build(pack(t), ClaudePlugin, []manifest.Module{manifest.ModuleHooks})
	fs = files(r)
	h := string(fs["hooks/hooks.json"].Content)
	if !strings.Contains(h, `"PreToolUse"`) || !strings.Contains(h, `--dir \"${CLAUDE_PLUGIN_ROOT}/hooks/atlana\"`) {
		t.Fatalf("hooks.json:\n%s", h)
	}
	if _, ok := fs["hooks/atlana/demo/guard/run.sh"]; !ok {
		t.Fatal("the hook's run.sh wasn't copied")
	}
}

func TestCursorPlugin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("hooks are shell scripts, which Windows can't run")
	}
	r, err := Build(pack(t), CursorPlugin, []manifest.Module{manifest.ModuleRules, manifest.ModuleHooks, manifest.ModuleMCP, manifest.ModuleAgents})
	if err != nil {
		t.Fatal(err)
	}
	fs := files(r)
	for _, p := range []string{".cursor-plugin/plugin.json", "rules/atlana-demo-AGENTS.mdc", "rules/atlana-demo-hooks-guard.mdc", "mcp.json"} {
		if _, ok := fs[p]; !ok {
			t.Errorf("missing %s", p)
		}
	}
	servers := jsonOf(t, fs["mcp.json"])["mcpServers"].(map[string]any)
	if _, ok := servers["local"]; ok {
		t.Error("a server with ${PLUGIN_ROOT} can't go to Cursor")
	}
	if servers["secret"].(map[string]any)["env"].(map[string]any)["TOKEN"] != "${env:TOKEN}" {
		t.Errorf("Cursor's env: %v", servers)
	}
	if !strings.Contains(notes(r), "subagents aren't generated for Cursor yet") {
		t.Error(notes(r))
	}
}

func TestAgentPluginSpec(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("hooks are shell scripts, which Windows can't run")
	}
	r, err := Build(pack(t), AgentPlugin, nil)
	if err != nil {
		t.Fatal(err)
	}
	fs := files(r)
	m := jsonOf(t, fs["plugin.json"])
	allowed := map[string]bool{"$schema": true, "name": true, "version": true, "description": true, "author": true, "homepage": true, "repository": true, "license": true, "keywords": true, "extensions": true}
	for k := range m {
		if !allowed[k] {
			t.Errorf("field outside the spec: %s", k)
		}
	}
	if m["$schema"] != AgentPluginsSchema {
		t.Errorf("$schema: %v", m["$schema"])
	}
	mcp := jsonOf(t, fs["mcp.json"])
	servers := mcp["mcpServers"].(map[string]any)
	local := servers["local"].(map[string]any)
	if mcp["$schema"] != AgentPluginsMCPSchema || local["type"] != "stdio" || local["command"] != "./bin/srv" {
		t.Errorf("mcp.json: %v", mcp)
	}
	if _, ok := servers["secret"]; ok || !strings.Contains(notes(r), "doesn't expand environment variables") {
		t.Errorf("a server with a secret has no portable form: %v\n%s", servers, notes(r))
	}
	if _, ok := fs["agents/planner.md"]; ok {
		t.Error("the spec only has skills and MCP")
	}
}

func TestAgentPluginServer(t *testing.T) {
	s, err := agentPluginServer(map[string]any{"url": "https://x", "type": "sse"})
	if err != nil || s["type"] != "sse" {
		t.Fatal(s, err)
	}
	if s, _ := agentPluginServer(map[string]any{"url": "https://x"}); s["type"] != "streamable-http" {
		t.Fatal(s)
	}
	if _, err := agentPluginServer(map[string]any{"url": "https://x", "headers": map[string]any{"Authorization": "Bearer ${T}"}}); err == nil {
		t.Fatal("header with a secret")
	}
	if _, err := agentPluginServer(map[string]any{"command": "${HOME}/x"}); err == nil {
		t.Fatal("command with a variable")
	}
}

func TestHookFallbackFail(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("hooks are shell scripts, which Windows can't run")
	}
	p := pack(t)
	write(t, filepath.Join(p.Dir, "hooks", "guard", "hook.yaml"), "name: guard\nevent: pre_tool\nrun: ./run.sh\nfallback: fail\n", 0o644)
	if _, err := Build(p, CursorPlugin, []manifest.Module{manifest.ModuleHooks}); err == nil || !strings.Contains(err.Error(), "fallback: fail") {
		t.Fatalf("want an error: %v", err)
	}
}

func TestWriteOnlyReplacesOwnBuilds(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("hooks are shell scripts, which Windows can't run")
	}
	r, _ := Build(pack(t), ClaudePlugin, nil)
	out := t.TempDir()
	dst, err := Write(r, out, "test")
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(filepath.Join(dst, "bin", "srv")); err != nil || st.Mode()&0o111 == 0 {
		t.Fatal("the support file lost its +x")
	}
	os.WriteFile(filepath.Join(dst, "leftover.txt"), []byte("x"), 0o644)
	if _, err := Write(r, out, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dst, "leftover.txt")); !os.IsNotExist(err) {
		t.Fatal("a rebuild should start clean")
	}

	foreign := filepath.Join(out, "claude-plugin", "demo")
	os.Remove(filepath.Join(foreign, Marker))
	if _, err := Write(r, out, "test"); err == nil || !strings.Contains(err.Error(), "wasn't generated by station build") {
		t.Fatalf("must not delete a folder that isn't ours: %v", err)
	}
	if _, err := os.Stat(filepath.Join(foreign, "skills")); err != nil {
		t.Fatal("the user's folder was touched")
	}
}

func TestReadme(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("hooks are shell scripts, which Windows can't run")
	}
	p := pack(t)
	r, _ := Build(p, ClaudePlugin, nil)
	got := string(files(r)["README.md"].Content)
	for _, want := range []string{"# demo\n\nTest pack.", "**Skills:** hi", "**MCP servers:** local, secret", "environment variables before use: TOKEN", "MIT"} {
		if !strings.Contains(got, want) {
			t.Errorf("README without %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Hooks") {
		t.Error("hooks weren't included, so the README doesn't mention them")
	}
	write(t, filepath.Join(p.Dir, "README.md"), "# my readme\n", 0o644)
	r, _ = Build(p, ClaudePlugin, nil)
	if c := files(r)["README.md"]; c.Source == "" || len(c.Content) != 0 {
		t.Fatal("the pack's README takes priority over the generated one")
	}
}

func TestBuildCommands(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("hooks are shell scripts, which Windows can't run")
	}
	r, _ := Build(pack(t), ClaudePlugin, nil)
	if c := string(files(r)["commands/greet.md"].Content); !strings.Contains(c, "description: Says hi.") || !strings.Contains(c, "$ARGUMENTS") {
		t.Fatalf("claude:\n%s", c)
	}
	r, _ = Build(pack(t), AgentPlugin, nil)
	if _, ok := files(r)["commands/greet.md"]; ok || !strings.Contains(notes(r), "commands: the Agent Plugins 1.0.0 spec") {
		t.Fatalf("agent-plugin: %s", notes(r))
	}
}
