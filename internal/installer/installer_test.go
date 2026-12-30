package installer

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/atlana-ai-hq/atlana-station/internal/adapter"
	"github.com/atlana-ai-hq/atlana-station/internal/lockfile"
	"github.com/atlana-ai-hq/atlana-station/internal/manifest"
)

var now = time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

type fixture struct {
	env  adapter.Env
	pack *manifest.Pack
}

func setup(t *testing.T, skills ...string) fixture {
	t.Helper()
	dir := t.TempDir()
	m := "apiVersion: atlana/v1\nkind: Pack\nname: demo\nversion: 0.1.0\ndescription: d\nmodules:\n  skills: ["
	for i, s := range skills {
		if i > 0 {
			m += ", "
		}
		m += s
		write(t, filepath.Join(dir, "skills", s, "SKILL.md"), "---\nname: "+s+"\ndescription: d\n---\n")
	}
	m += "]\n"
	write(t, filepath.Join(dir, "atlana.yaml"), m)
	write(t, filepath.Join(dir, "skills", skills[0], "references", "guide.md"), "ref")
	p, rep, err := manifest.Load(dir)
	if err != nil {
		t.Fatalf("invalid test pack: %v %v", err, rep.Issues)
	}
	env := adapter.Env{
		Home: t.TempDir(), WorkDir: t.TempDir(),
		LookPath: func(string) (string, error) { return "", errors.New("x") },
		Getenv:   func(string) string { return "" },
	}
	return fixture{env: env, pack: p}
}

func agents(t *testing.T, ids ...string) []adapter.Adapter {
	var out []adapter.Adapter
	for _, id := range ids {
		a, err := adapter.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, a)
	}
	return out
}

func (f fixture) plan(t *testing.T, ids ...string) *Plan {
	t.Helper()
	p, err := PlanInstall(InstallRequest{Pack: f.pack, Agents: agents(t, ids...), Scope: adapter.ScopeUser, Env: f.env})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func ops(p *Plan) map[Op]int {
	m := map[Op]int{}
	for _, a := range p.Actions {
		m[a.Op]++
	}
	return m
}

func TestPlanDoesNotTouchDisk(t *testing.T) {
	f := setup(t, "alpha")
	p := f.plan(t, "cursor", "claude")
	if got := ops(p)[OpCreate]; got != 4 { // 2 files x 2 agents
		t.Fatalf("create = %d, want 4 (%+v)", got, p.Actions)
	}
	if _, err := os.Stat(filepath.Join(f.env.Home, ".cursor")); !os.IsNotExist(err) {
		t.Fatal("the plan must not write to disk")
	}
	if _, err := os.Stat(p.LockPath); !os.IsNotExist(err) {
		t.Fatal("the plan must not create the lock")
	}
}

func TestApplyWritesFilesAndLock(t *testing.T) {
	f := setup(t, "alpha")
	p := f.plan(t, "cursor", "claude")
	if err := Apply(p, now); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		filepath.Join(f.env.Home, ".cursor", "skills", "alpha", "SKILL.md"),
		filepath.Join(f.env.Home, ".claude", "skills", "alpha", "references", "guide.md"),
	} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("missing %s", path)
		}
	}
	lock, err := lockfile.Load(p.LockPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(lock.Entries) != 2 {
		t.Fatalf("lock has %d entries, want 2", len(lock.Entries))
	}
	if e, ok := lock.Find("demo", "cursor", "skills"); !ok || len(e.Files) != 2 || e.InstalledAt != "2026-11-24T12:00:00Z" {
		t.Fatalf("entrada cursor inesperada: %+v", e)
	}

	// Reinstalling with no changes is idempotent.
	again := f.plan(t, "cursor", "claude")
	if again.Changes() != 0 || ops(again)[OpUnchanged] != 4 {
		t.Fatalf("want everything unchanged, got %v", ops(again))
	}
}

func TestUpdateOwnedFile(t *testing.T) {
	f := setup(t, "alpha")
	if err := Apply(f.plan(t, "cursor"), now); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(f.pack.Dir, "skills", "alpha", "SKILL.md"), "---\nname: alpha\ndescription: nova\n---\n")
	p := f.plan(t, "cursor")
	if ops(p)[OpUpdate] != 1 || len(p.Conflicts) != 0 {
		t.Fatalf("want 1 update without conflict: %v %v", ops(p), p.Conflicts)
	}
}

func TestPlansRecordLockBase(t *testing.T) {
	f := setup(t, "alpha")
	p := f.plan(t, "cursor")
	if p.LockBase != "" {
		t.Fatalf("without a lockfile LockBase must be empty, got %q", p.LockBase)
	}
	if err := Apply(p, now); err != nil {
		t.Fatal(err)
	}
	want, err := hashFile(p.LockPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.plan(t, "cursor").LockBase; got != want {
		t.Errorf("install LockBase = %q, want %q", got, want)
	}
	un, err := PlanUninstall("demo", nil, adapter.ScopeUser, f.env)
	if err != nil {
		t.Fatal(err)
	}
	if un.LockBase != want {
		t.Errorf("uninstall LockBase = %q, want %q", un.LockBase, want)
	}
}

func TestConflictWithUserFile(t *testing.T) {
	f := setup(t, "alpha")
	userFile := filepath.Join(f.env.Home, ".claude", "skills", "alpha", "SKILL.md")
	write(t, userFile, "my skill")
	p := f.plan(t, "claude")
	if len(p.Conflicts) != 1 {
		t.Fatalf("want 1 conflict, got %v", p.Conflicts)
	}
	if err := Apply(p, now); !errors.Is(err, ErrConflicts) {
		t.Fatalf("Apply should refuse: %v", err)
	}
	if b, _ := os.ReadFile(userFile); string(b) != "my skill" {
		t.Fatal("the user's file was changed")
	}
	if _, err := os.Stat(filepath.Join(f.env.Home, ".claude", "skills", "alpha", "references")); !os.IsNotExist(err) {
		t.Fatal("nothing should be written when there's a conflict")
	}
}

func TestSkillRemovedFromPackIsCleanedUp(t *testing.T) {
	f := setup(t, "alpha", "beta")
	if err := Apply(f.plan(t, "cursor"), now); err != nil {
		t.Fatal(err)
	}
	f.pack.Modules.Skills = []string{"alpha"}
	p := f.plan(t, "cursor")
	if ops(p)[OpRemove] != 1 {
		t.Fatalf("want beta removed: %v", ops(p))
	}
	if err := Apply(p, now); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(f.env.Home, ".cursor", "skills", "beta")); !os.IsNotExist(err) {
		t.Fatal("beta's empty directory should be gone")
	}
	if _, err := os.Stat(filepath.Join(f.env.Home, ".cursor", "skills")); err != nil {
		t.Fatal("the skills root must not be removed")
	}
}

func TestUninstall(t *testing.T) {
	f := setup(t, "alpha")
	if err := Apply(f.plan(t, "cursor", "claude"), now); err != nil {
		t.Fatal(err)
	}
	edited := filepath.Join(f.env.Home, ".claude", "skills", "alpha", "SKILL.md")
	write(t, edited, "edited by the user")

	p, err := PlanUninstall("demo", nil, adapter.ScopeUser, f.env)
	if err != nil {
		t.Fatal(err)
	}
	if ops(p)[OpRemove] != 3 || len(p.Notes) != 1 {
		t.Fatalf("want 3 removals and 1 note: %v %v", ops(p), p.Notes)
	}
	if err := Apply(p, now); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(edited); err != nil {
		t.Fatal("the edited file should be kept")
	}
	if _, err := os.Stat(filepath.Join(f.env.Home, ".cursor", "skills", "alpha")); !os.IsNotExist(err) {
		t.Fatal("cursor's skill should have been removed")
	}
	lock, _ := lockfile.Load(p.LockPath)
	if len(lock.Entries) != 0 {
		t.Fatalf("the lock should be empty: %+v", lock.Entries)
	}
	if _, err := PlanUninstall("demo", nil, adapter.ScopeUser, f.env); err == nil {
		t.Fatal("uninstalling again should say it isn't installed")
	}
}

func TestUninstallOnlyOneAgent(t *testing.T) {
	f := setup(t, "alpha")
	if err := Apply(f.plan(t, "cursor", "claude"), now); err != nil {
		t.Fatal(err)
	}
	p, err := PlanUninstall("demo", []string{"claude"}, adapter.ScopeUser, f.env)
	if err != nil {
		t.Fatal(err)
	}
	if err := Apply(p, now); err != nil {
		t.Fatal(err)
	}
	lock, _ := lockfile.Load(p.LockPath)
	if _, ok := lock.Find("demo", "cursor", "skills"); !ok || len(lock.Entries) != 1 {
		t.Fatalf("only claude's entry should go: %+v", lock.Entries)
	}
}

// detectOnly is an agent that doesn't install anything yet.
type detectOnly struct{}

func (detectOnly) ID() string                           { return "fake" }
func (detectOnly) Name() string                         { return "Fake" }
func (detectOnly) Detect(adapter.Env) adapter.Detection { return adapter.Detection{} }
func (detectOnly) Supports(manifest.Module) bool        { return false }
func (detectOnly) SkillsRoot(adapter.Scope, adapter.Env) (string, error) {
	return "", adapter.ErrUnsupported
}

func TestUnsupportedAndExcludedAgents(t *testing.T) {
	f := setup(t, "alpha")
	f.pack.Targets.Exclude = []string{"claude"}
	ads := append([]adapter.Adapter{detectOnly{}}, agents(t, "claude")...)
	p, err := PlanInstall(InstallRequest{Pack: f.pack, Agents: ads, Scope: adapter.ScopeUser, Env: f.env})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Actions) != 0 || len(p.Notes) != 2 {
		t.Fatalf("want 0 actions and 2 notes: %+v %v", p.Actions, p.Notes)
	}
}

func TestStatus(t *testing.T) {
	f := setup(t, "alpha")
	if err := Apply(f.plan(t, "cursor"), now); err != nil {
		t.Fatal(err)
	}
	os.Remove(filepath.Join(f.env.Home, ".cursor", "skills", "alpha", "references", "guide.md"))
	st, err := Status(f.env)
	if err != nil || len(st) != 1 {
		t.Fatalf("status: %v %v", st, err)
	}
	counts := map[FileState]int{}
	for _, s := range st[0].States {
		counts[s]++
	}
	if counts[StateOK] != 1 || counts[StateMissing] != 1 {
		t.Fatalf("estados inesperados: %v", counts)
	}
}

func TestProjectScopeLock(t *testing.T) {
	f := setup(t, "alpha")
	p, err := PlanInstall(InstallRequest{Pack: f.pack, Agents: agents(t, "cursor"), Scope: adapter.ScopeProject, Env: f.env})
	if err != nil {
		t.Fatal(err)
	}
	if p.LockPath != filepath.Join(f.env.WorkDir, "atlana.lock") {
		t.Fatalf("project lock at %s", p.LockPath)
	}
	if err := Apply(p, now); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(f.env.WorkDir, ".cursor", "skills", "alpha", "SKILL.md")); err != nil {
		t.Fatal("the skill should be in the project")
	}
}

func TestGrokExport(t *testing.T) {
	f := setup(t, "alpha")
	root := filepath.Join(f.env.Home, ".config", "atlana", "exports", "grok", "skills")
	p := f.plan(t, "grok")
	if ops(p)[OpCreate] != 2 || len(p.Targets) != 1 || p.Targets[0].Root != root {
		t.Fatalf("unexpected plan: %v %+v", ops(p), p.Targets)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("the plan must not write to disk")
	}
	if err := Apply(p, now); err != nil {
		t.Fatal(err)
	}
	skill := filepath.Join(root, "alpha", "SKILL.md")
	if _, err := os.Stat(filepath.Join(root, "alpha", "references", "guide.md")); err != nil {
		t.Fatal("incomplete skill folder")
	}

	write(t, skill, "edited")
	st, err := Status(f.env)
	if err != nil || len(st) != 1 || st[0].Entry.Agent != "grok" || st[0].States[skill] != StateModified {
		t.Fatalf("status inesperado: %+v %v", st, err)
	}

	u, err := PlanUninstall("demo", []string{"grok"}, adapter.ScopeUser, f.env)
	if err != nil {
		t.Fatal(err)
	}
	if err := Apply(u, now); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(skill); err != nil {
		t.Fatal("the edited file should be kept")
	}
	if _, err := os.Stat(filepath.Join(root, "alpha", "references")); !os.IsNotExist(err) {
		t.Fatal("the untouched file should have been removed")
	}
}

func TestProjectScopeLeavesHome(t *testing.T) {
	f := setup(t, "alpha")
	p, err := PlanInstall(InstallRequest{Pack: f.pack, Agents: agents(t, "claude"), Scope: adapter.ScopeProject, Env: f.env})
	if err != nil {
		t.Fatal(err)
	}
	if err := Apply(p, now); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(f.env.WorkDir, ".claude", "skills", "alpha", "SKILL.md")); err != nil {
		t.Fatal("skill not installed in the project")
	}
	if _, err := os.Stat(filepath.Join(f.env.Home, ".claude")); !os.IsNotExist(err) {
		t.Fatal("the project scope must not touch HOME")
	}
}

func setupRules(t *testing.T) fixture {
	t.Helper()
	f := setup(t, "alpha")
	write(t, filepath.Join(f.pack.Dir, "AGENTS.md"), "# Demo rules\n")
	f.pack.Modules.Rules = []string{"AGENTS.md"}
	return f
}

func (f fixture) planScope(t *testing.T, scope adapter.Scope, mods []manifest.Module, ids ...string) *Plan {
	t.Helper()
	p, err := PlanInstall(InstallRequest{Pack: f.pack, Agents: agents(t, ids...), Modules: mods, Scope: scope, Env: f.env})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRulesInstallAndUninstall(t *testing.T) {
	f := setupRules(t)
	userClaude := filepath.Join(f.env.WorkDir, "CLAUDE.md")
	write(t, userClaude, "my CLAUDE.md")
	rules := []manifest.Module{manifest.ModuleRules}

	p := f.planScope(t, adapter.ScopeProject, rules, "claude", "cursor", "antigravity", "codex")
	if ops(p)[OpCreate] != 4 || len(p.Conflicts) != 0 {
		t.Fatalf("unexpected plan: %v %v", ops(p), p.Conflicts)
	}
	if len(p.Notes) != 1 { // codex (manual reference)
		t.Fatalf("notas inesperadas: %v", p.Notes)
	}
	if err := Apply(p, now); err != nil {
		t.Fatal(err)
	}
	claudeRule := filepath.Join(f.env.WorkDir, ".claude", "rules", "atlana-demo", "AGENTS.md")
	if b, _ := os.ReadFile(claudeRule); string(b) != "# Demo rules\n" {
		t.Fatalf("claude's rule: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(f.env.WorkDir, ".cursor", "rules", "atlana-demo-AGENTS.mdc")); !strings.Contains(string(b), "alwaysApply: true") {
		t.Fatalf("mdc: %q", b)
	}
	if b, _ := os.ReadFile(userClaude); string(b) != "my CLAUDE.md" {
		t.Fatal("the user's CLAUDE.md must not change")
	}
	if again := f.planScope(t, adapter.ScopeProject, rules, "claude", "cursor", "antigravity", "codex"); again.Changes() != 0 {
		t.Fatalf("reinstalling should be idempotent: %v", ops(again))
	}

	u, err := PlanUninstall("demo", nil, adapter.ScopeProject, f.env)
	if err != nil {
		t.Fatal(err)
	}
	if err := Apply(u, now); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(claudeRule)); !os.IsNotExist(err) {
		t.Fatal("the atlana-demo folder should have been removed")
	}
	if _, err := os.Stat(filepath.Join(f.env.WorkDir, ".claude", "rules")); err != nil {
		t.Fatal("the .claude/rules root must not be deleted")
	}
}

func TestRulesConflictAndCursorUserScope(t *testing.T) {
	f := setupRules(t)
	write(t, filepath.Join(f.env.Home, ".claude", "rules", "atlana-demo", "AGENTS.md"), "someone else's")
	p := f.planScope(t, adapter.ScopeUser, []manifest.Module{manifest.ModuleRules}, "claude", "cursor")
	if len(p.Conflicts) != 1 || !errors.Is(Apply(p, now), ErrConflicts) {
		t.Fatalf("want 1 conflict: %v", p.Conflicts)
	}
	if len(p.Notes) != 1 || !strings.Contains(p.Notes[0], "cursor") {
		t.Fatalf("cursor in the user scope should become a note: %v", p.Notes)
	}
}

func TestGrokSkipsRules(t *testing.T) {
	f := setupRules(t)
	p := f.plan(t, "grok")
	if ops(p)[OpCreate] != 2 || len(p.Notes) != 1 { // skills only
		t.Fatalf("grok: %v %v", ops(p), p.Notes)
	}
}

func setupMCP(t *testing.T) fixture {
	t.Helper()
	f := setup(t, "alpha")
	write(t, filepath.Join(f.pack.Dir, "mcp.json"), `{"mcpServers": {"demo": {"command": "npx", "args": ["-y", "demo"], "env": {"TOKEN": "${TOKEN}"}}}}`)
	f.pack.Modules.MCP = []string{"demo"}
	return f
}

var onlyMCP = []manifest.Module{manifest.ModuleMCP}

func TestMCPMergeKeepsUserConfig(t *testing.T) {
	f := setupMCP(t)
	claudeJSON := filepath.Join(f.env.Home, ".claude.json")
	write(t, claudeJSON, `{"numStartups": 7, "mcpServers": {"mine": {"command": "mine"}}, "projects": {}}`)
	if err := os.Chmod(claudeJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	codexTOML := filepath.Join(f.env.Home, ".codex", "config.toml")
	write(t, codexTOML, "model = \"o3\"\n")

	p := f.planScope(t, adapter.ScopeUser, onlyMCP, "claude", "codex", "cursor", "antigravity")
	if ops(p)[OpCreate] != 4 || len(p.Conflicts) != 0 {
		t.Fatalf("plan: %v %v %v", ops(p), p.Conflicts, p.Notes)
	}
	if b, _ := os.ReadFile(claudeJSON); strings.Contains(string(b), "demo") {
		t.Fatal("the plan must not write")
	}
	if err := Apply(p, now); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(claudeJSON)
	for _, want := range []string{`"numStartups": 7`, `"mine"`, `"demo"`, `"projects"`, `"${TOKEN}"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf(".claude.json without %s:\n%s", want, b)
		}
	}
	if st, _ := os.Stat(claudeJSON); st.Mode().Perm() != 0o600 && runtime.GOOS != "windows" {
		t.Errorf("permissions changed to %v", st.Mode().Perm())
	}
	if b, _ := os.ReadFile(codexTOML); !strings.HasPrefix(string(b), "model = \"o3\"\n\n[mcp_servers.demo]\n") || !strings.Contains(string(b), `env_vars = ["TOKEN"]`) {
		t.Fatalf("config.toml:\n%s", b)
	}
	if b, _ := os.ReadFile(filepath.Join(f.env.Home, ".cursor", "mcp.json")); !strings.Contains(string(b), "${env:TOKEN}") {
		t.Fatalf("cursor mcp.json:\n%s", b)
	}

	lock, _ := lockfile.Load(p.LockPath)
	if e, ok := lock.Find("demo", "claude", "mcp"); !ok || len(e.Keys) != 1 || len(e.Files) != 0 {
		t.Fatalf("the lock should hold the key, not the file: %+v", e)
	}
	if again := f.planScope(t, adapter.ScopeUser, onlyMCP, "claude", "codex", "cursor", "antigravity"); again.Changes() != 0 {
		t.Fatalf("reinstalling should be idempotent: %v", ops(again))
	}

	st, err := Status(f.env)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range st {
		for id, s := range e.States {
			if s != StateOK {
				t.Errorf("%s: %s", id, s)
			}
		}
	}

	u, err := PlanUninstall("demo", nil, adapter.ScopeUser, f.env)
	if err != nil {
		t.Fatal(err)
	}
	if err := Apply(u, now); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(claudeJSON)
	if strings.Contains(string(b), `"demo"`) || !strings.Contains(string(b), `"mine"`) || !strings.Contains(string(b), `"numStartups": 7`) {
		t.Fatalf("uninstall should take out only our server:\n%s", b)
	}
	if b, _ := os.ReadFile(codexTOML); string(b) != "model = \"o3\"\n" {
		t.Fatalf("config.toml after uninstall: %q", b)
	}
}

func TestMCPConflictWithUserServer(t *testing.T) {
	f := setupMCP(t)
	write(t, filepath.Join(f.env.WorkDir, ".mcp.json"), `{"mcpServers": {"demo": {"command": "other"}}}`)
	p := f.planScope(t, adapter.ScopeProject, onlyMCP, "claude")
	if len(p.Conflicts) != 1 || !errors.Is(Apply(p, now), ErrConflicts) {
		t.Fatalf("want a conflict: %v", p.Conflicts)
	}
}

func TestMCPInvalidConfigIsConflict(t *testing.T) {
	f := setupMCP(t)
	write(t, filepath.Join(f.env.Home, ".gemini", "config", "mcp_config.json"), `{ // comment
}`)
	p := f.planScope(t, adapter.ScopeUser, onlyMCP, "antigravity")
	if len(p.Conflicts) != 1 || !strings.Contains(p.Conflicts[0], "can't edit") {
		t.Fatalf("invalid JSON should become a conflict: %v", p.Conflicts)
	}
}

func TestMCPUpdateEditedAndStale(t *testing.T) {
	f := setupMCP(t)
	cfg := filepath.Join(f.env.Home, ".cursor", "mcp.json")
	if err := Apply(f.planScope(t, adapter.ScopeUser, onlyMCP, "cursor"), now); err != nil {
		t.Fatal(err)
	}

	// New pack version: the server is ours and untouched, so it updates.
	write(t, filepath.Join(f.pack.Dir, "mcp.json"), `{"mcpServers": {"demo": {"command": "npx", "args": ["-y", "demo@2"]}}}`)
	p := f.planScope(t, adapter.ScopeUser, onlyMCP, "cursor")
	if ops(p)[OpUpdate] != 1 {
		t.Fatalf("want an update: %v %v", ops(p), p.Conflicts)
	}

	// Someone (the agent itself) writes the config between the plan and the apply.
	b, _ := os.ReadFile(cfg)
	write(t, cfg, strings.Replace(string(b), "{", `{"theme": "dark",`, 1))
	if err := Apply(p, now); !errors.Is(err, ErrStale) {
		t.Fatalf("want ErrStale, got %v", err)
	}
	if b, _ := os.ReadFile(cfg); !strings.Contains(string(b), `"theme": "dark"`) {
		t.Fatal("the concurrent edit must not be lost")
	}

	// The user edits our server: uninstall keeps it and warns.
	write(t, cfg, `{"mcpServers": {"demo": {"command": "edited"}}}`)
	u, _ := PlanUninstall("demo", nil, adapter.ScopeUser, f.env)
	if ops(u)[OpRemove] != 0 || len(u.Notes) != 1 || !strings.Contains(u.Notes[0], "edited") {
		t.Fatalf("uninstall: %v %v", ops(u), u.Notes)
	}
}

func TestMCPServerRemovedFromPack(t *testing.T) {
	f := setupMCP(t)
	write(t, filepath.Join(f.pack.Dir, "mcp.json"), `{"mcpServers": {"demo": {"command": "a"}, "extra": {"command": "b"}}}`)
	f.pack.Modules.MCP = []string{"demo", "extra"}
	if err := Apply(f.planScope(t, adapter.ScopeUser, onlyMCP, "antigravity"), now); err != nil {
		t.Fatal(err)
	}
	f.pack.Modules.MCP = []string{"demo"}
	p := f.planScope(t, adapter.ScopeUser, onlyMCP, "antigravity")
	if ops(p)[OpRemove] != 1 || ops(p)[OpUnchanged] != 1 {
		t.Fatalf("want extra removed: %v", ops(p))
	}
	if err := Apply(p, now); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(f.env.Home, ".gemini", "config", "mcp_config.json")); strings.Contains(string(b), "extra") {
		t.Fatalf("extra should have gone:\n%s", b)
	}
}

// inJSON is a path as JSON writes it: Windows' separator is escaped.
func inJSON(path string) string { return strings.ReplaceAll(path, `\`, `\\`) }

func setupAgentsHooks(t *testing.T) fixture {
	t.Helper()
	f := setupMCP(t)
	f.env.Exe = "/usr/local/bin/atlana"
	write(t, filepath.Join(f.pack.Dir, "agents", "planner.md"), "---\nname: planner\ndescription: Plans.\ntools: [read, search]\nmodel: smart\n---\n\nYou plan.\n")
	write(t, filepath.Join(f.pack.Dir, "hooks", "guard", "hook.yaml"), "name: guard\nevent: pre_tool\nmatch:\n  tool: [edit, write]\n  path: [\".plan/**\"]\nrun: ./run.sh\nfallback: rule\n")
	write(t, filepath.Join(f.pack.Dir, "hooks", "guard", "run.sh"), "#!/bin/sh\nexit 2\n")
	os.Chmod(filepath.Join(f.pack.Dir, "hooks", "guard", "run.sh"), 0o755)
	write(t, filepath.Join(f.pack.Dir, "hooks", "guard", "rule.md"), "Don't edit files in .plan/.\n")
	write(t, filepath.Join(f.pack.Dir, "hooks", "bye", "hook.yaml"), "name: bye\nevent: stop\nrun: ./run.sh\nfallback: skip\n")
	write(t, filepath.Join(f.pack.Dir, "hooks", "bye", "run.sh"), "#!/bin/sh\n")
	os.Chmod(filepath.Join(f.pack.Dir, "hooks", "bye", "run.sh"), 0o755)
	f.pack.Modules.Agents = []string{"planner"}
	f.pack.Modules.Hooks = []string{"guard", "bye"}
	return f
}

func TestSubagentsInstall(t *testing.T) {
	f := setupAgentsHooks(t)
	p := f.planScope(t, adapter.ScopeProject, []manifest.Module{manifest.ModuleAgents}, "claude", "antigravity", "cursor")
	if err := Apply(p, now); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(f.env.WorkDir, ".claude", "agents", "planner.md")); !strings.Contains(string(b), "model: opus") || !strings.Contains(string(b), "tools: Read, Grep, Glob") {
		t.Fatalf("claude:\n%s", b)
	}
	if b, _ := os.ReadFile(filepath.Join(f.env.WorkDir, ".agents", "agents", "planner", "agent.md")); !strings.Contains(string(b), "subagent: true") {
		t.Fatalf("antigravity:\n%s", b)
	}
	if !strings.Contains(strings.Join(p.Notes, "\n"), "cursor: the subagents come from claude") {
		t.Fatalf("cursor should be skipped with a note: %v", p.Notes)
	}
	if _, err := os.Stat(filepath.Join(f.env.WorkDir, ".cursor", "agents", "planner.md")); err == nil {
		t.Fatal("cursor shouldn't duplicate what it reads from .claude/agents")
	}

	// Without Claude: Cursor in .cursor/agents (readonly) and Codex in .codex/agents (TOML).
	g := setupAgentsHooks(t)
	q := g.planScope(t, adapter.ScopeProject, []manifest.Module{manifest.ModuleAgents}, "cursor", "codex")
	if err := Apply(q, now); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(g.env.WorkDir, ".cursor", "agents", "planner.md")); !strings.Contains(string(b), "readonly: true") || !strings.Contains(string(b), "model: inherit") {
		t.Fatalf("cursor:\n%s", b)
	}
	b, _ := os.ReadFile(filepath.Join(g.env.WorkDir, ".codex", "agents", "planner.toml"))
	for _, want := range []string{`name = "planner"`, "developer_instructions = ", "Don't edit or create files.", "[features]\nshell_tool = false"} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("codex without %q:\n%s", want, b)
		}
	}
}

func TestHooksNeedExplicitOnly(t *testing.T) {
	f := setupAgentsHooks(t)
	p := f.plan(t, "claude")
	for _, a := range p.Actions {
		if a.Module == manifest.ModuleHooks {
			t.Fatalf("hooks were installed without --only hooks: %+v", a)
		}
	}
	if !strings.Contains(strings.Join(p.Notes, "\n"), "are installed only with --only hooks") {
		t.Fatalf("missing the note: %v", p.Notes)
	}
}

func TestHooksInstallKeepsUserHooks(t *testing.T) {
	f := setupAgentsHooks(t)
	settings := filepath.Join(f.env.Home, ".claude", "settings.json")
	write(t, settings, `{"theme": "dark", "hooks": {"PreToolUse": [{"matcher": "Write", "hooks": [{"type": "command", "command": "meu-hook"}]}]}}`)

	mods := []manifest.Module{manifest.ModuleMCP, manifest.ModuleHooks}
	p := f.planScope(t, adapter.ScopeUser, mods, "claude")
	if len(p.Conflicts) != 0 {
		t.Fatal(p.Conflicts)
	}
	if err := Apply(p, now); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(settings)
	got := string(b)
	dir := filepath.Join(f.env.Home, ".config", "atlana", "hooks", "claude")
	for _, want := range []string{`"theme": "dark"`, `"meu-hook"`, `"PreToolUse"`, `"Stop"`, "--event pre_tool --dir '" + inJSON(dir) + "'", "--event stop"} {
		if !strings.Contains(got, want) {
			t.Errorf("settings.json without %s:\n%s", want, got)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "demo", "guard", "run.sh")); err != nil {
		t.Fatal("hook script not copied")
	}
	if st, _ := os.Stat(filepath.Join(dir, "demo", "guard", "run.sh")); st.Mode()&0o111 == 0 && runtime.GOOS != "windows" {
		t.Fatal("script perdeu o +x")
	}
	if again := f.planScope(t, adapter.ScopeUser, mods, "claude"); again.Changes() != 0 {
		t.Fatalf("reinstalling should be idempotent: %v", ops(again))
	}

	stat, _ := Status(f.env)
	for _, e := range stat {
		for id, s := range e.States {
			if s != StateOK {
				t.Errorf("%s: %s", id, s)
			}
		}
	}

	u, err := PlanUninstall("demo", nil, adapter.ScopeUser, f.env)
	if err != nil {
		t.Fatal(err)
	}
	if err := Apply(u, now); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(settings)
	got = string(b)
	if strings.Contains(got, "hook dispatch") || strings.Contains(got, `"demo"`) || !strings.Contains(got, `"meu-hook"`) || !strings.Contains(got, `"theme": "dark"`) {
		t.Fatalf("uninstall should take out only what's ours:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "demo")); !os.IsNotExist(err) {
		t.Fatal("hooks copiados deveriam sair")
	}
}

func TestHooksTwoPacksShareDispatcher(t *testing.T) {
	a := setupAgentsHooks(t)
	only := []manifest.Module{manifest.ModuleHooks}
	if err := Apply(a.planScope(t, adapter.ScopeProject, only, "claude"), now); err != nil {
		t.Fatal(err)
	}
	b := setupAgentsHooks(t)
	b.env = a.env
	b.pack.Name = "other"
	if err := Apply(b.planScope(t, adapter.ScopeProject, only, "claude"), now); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(a.env.WorkDir, ".claude", "settings.json")
	if raw, _ := os.ReadFile(settings); strings.Count(string(raw), "hook dispatch") != 2 { // PreToolUse and Stop, without duplicates
		t.Fatalf("dispatcher duplicado:\n%s", raw)
	}
	u, _ := PlanUninstall("demo", nil, adapter.ScopeProject, a.env)
	if err := Apply(u, now); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(settings); strings.Count(string(raw), "hook dispatch") != 2 {
		t.Fatalf("the other pack still uses the dispatcher:\n%s", raw)
	}
}

func TestHookFallbacks(t *testing.T) {
	f := setupAgentsHooks(t)
	only := []manifest.Module{manifest.ModuleHooks}
	// Cursor and Codex wire hooks now; fallbacks apply to agents without HooksAdapter (grok, crush).
	p := f.planScope(t, adapter.ScopeProject, only, "grok", "crush")
	if len(p.Conflicts) != 0 {
		t.Fatal(p.Conflicts)
	}
	if err := Apply(p, now); err != nil {
		t.Fatal(err)
	}
	notes := strings.Join(p.Notes, "\n")
	for _, want := range []string{
		"the hook bye was skipped (fallback: skip)",
		"grok: no hooks and no rules",
		"crush: no hooks and no rules",
	} {
		if !strings.Contains(notes, want) {
			t.Errorf("missing note %q:\n%s", want, notes)
		}
	}

	write(t, filepath.Join(f.pack.Dir, "hooks", "bye", "hook.yaml"), "name: bye\nevent: stop\nrun: ./run.sh\nfallback: fail\n")
	if p := f.planScope(t, adapter.ScopeProject, only, "grok"); len(p.Conflicts) != 1 {
		t.Fatalf("fallback fail should block: %v", p.Conflicts)
	}
}

func TestOpenCodeRulesAndHooks(t *testing.T) {
	f := setupAgentsHooks(t)
	write(t, filepath.Join(f.pack.Dir, "AGENTS.md"), "# Regras\n")
	write(t, filepath.Join(f.pack.Dir, "docs", "estilo.md"), "Estilo.\n")
	f.pack.Modules.Rules = []string{"AGENTS.md", "docs/estilo.md"}
	cfg := filepath.Join(f.env.Home, ".config", "opencode", "opencode.json")
	write(t, cfg, `{"$schema": "https://opencode.ai/config.json", "instructions": ["~/meu.md"], "theme": "t"}`)

	mods := []manifest.Module{manifest.ModuleRules, manifest.ModuleMCP, manifest.ModuleHooks}
	p := f.planScope(t, adapter.ScopeUser, mods, "opencode")
	if len(p.Conflicts) != 0 {
		t.Fatal(p.Conflicts)
	}
	if err := Apply(p, now); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(f.env.Home, ".config", "opencode", "atlana", "atlana-demo")
	for _, name := range []string{"AGENTS.md", "docs-estilo.md"} {
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			t.Errorf("rule %s: %v", name, err)
		}
	}
	b, _ := os.ReadFile(cfg)
	got := string(b)
	for _, want := range []string{`"~/meu.md"`, `"theme": "t"`, `"demo"`, inJSON(filepath.Join(root, "*.md"))} {
		if !strings.Contains(got, want) {
			t.Errorf("opencode.json without %s:\n%s", want, got)
		}
	}
	plugin := filepath.Join(f.env.Home, ".config", "opencode", "plugins", "atlana-demo.js")
	js, err := os.ReadFile(plugin)
	if err != nil {
		t.Fatal("plugin not generated")
	}
	for _, want := range []string{`"tool.execute.before"`, `session.idle`, `"--pack", PACK`, `const EXE = "/usr/local/bin/atlana"`} {
		if !strings.Contains(string(js), want) {
			t.Errorf("plugin without %s:\n%s", want, js)
		}
	}
	if strings.Contains(string(js), "tool.execute.after") {
		t.Error("the pack doesn't use post_tool")
	}
	if again := f.planScope(t, adapter.ScopeUser, mods, "opencode"); again.Changes() != 0 {
		t.Fatalf("reinstalling should be idempotent: %v", ops(again))
	}

	u, _ := PlanUninstall("demo", nil, adapter.ScopeUser, f.env)
	if err := Apply(u, now); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(cfg)
	got = string(b)
	if strings.Contains(got, "atlana-demo") || strings.Contains(got, `"demo"`) || !strings.Contains(got, `"~/meu.md"`) || !strings.Contains(got, `"theme": "t"`) {
		t.Fatalf("uninstall should take out only what's ours:\n%s", got)
	}
	for _, p := range []string{plugin, root} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s should have gone", p)
		}
	}
}

func TestOpenCodeProjectRulesEntryIsRelative(t *testing.T) {
	f := setupAgentsHooks(t)
	write(t, filepath.Join(f.pack.Dir, "AGENTS.md"), "# Regras\n")
	f.pack.Modules.Rules = []string{"AGENTS.md"}
	if err := Apply(f.planScope(t, adapter.ScopeProject, []manifest.Module{manifest.ModuleRules}, "opencode"), now); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(f.env.WorkDir, "opencode.json"))
	if !strings.Contains(string(b), `".opencode/atlana/atlana-demo/*.md"`) {
		t.Fatalf("project:\n%s", b)
	}
	if _, err := os.Stat(filepath.Join(f.env.WorkDir, ".opencode", "atlana", "atlana-demo", "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
}

func TestCommandsInstall(t *testing.T) {
	f := setupAgentsHooks(t)
	write(t, filepath.Join(f.pack.Dir, "commands", "commit.md"), "---\ndescription: Commit.\n---\nCommit $ARGUMENTS.\n")
	f.pack.Modules.Commands = []string{"commit"}
	only := []manifest.Module{manifest.ModuleCommands}
	p := f.planScope(t, adapter.ScopeProject, only, "claude", "cursor", "opencode", "codex")
	if err := Apply(p, now); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{".claude/commands/commit.md", ".cursor/commands/commit.md", ".opencode/commands/commit.md"} {
		if _, err := os.Stat(filepath.Join(f.env.WorkDir, filepath.FromSlash(path))); err != nil {
			t.Errorf("missing %s", path)
		}
	}
	if !strings.Contains(strings.Join(p.Notes, "\n"), "codex: Codex custom prompts are deprecated") {
		t.Errorf("codex note: %v", p.Notes)
	}
	if again := f.planScope(t, adapter.ScopeProject, only, "claude", "cursor", "opencode"); again.Changes() != 0 {
		t.Fatalf("idempotente: %v", ops(again))
	}
	u, _ := PlanUninstall("demo", nil, adapter.ScopeProject, f.env)
	if err := Apply(u, now); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(f.env.WorkDir, ".claude", "commands", "commit.md")); !os.IsNotExist(err) {
		t.Fatal("uninstall should remove the command")
	}
}

func TestAntigravityHookMatcher(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("hooks are shell scripts, which Windows can't run")
	}
	f := setupAgentsHooks(t) // guard: pre_tool, tool [edit, write]
	hooks := []manifest.Module{manifest.ModuleHooks}
	matcher := func() string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(f.env.WorkDir, ".agents", "hooks.json"))
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]map[string][]map[string]any
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		return doc["atlana"]["PreToolUse"][0]["matcher"].(string)
	}
	if err := Apply(f.planScope(t, adapter.ScopeProject, hooks, "antigravity"), now); err != nil {
		t.Fatal(err)
	}
	if m := matcher(); m != "edit_file|write_file" {
		t.Fatalf("only the hook's tools: %q", m)
	}

	// Another pack with a shell hook: the shared matcher becomes the union.
	d := t.TempDir()
	write(t, filepath.Join(d, "atlana.yaml"), "apiVersion: atlana/v1\nkind: Pack\nname: shellguard\nversion: 0.1.0\ndescription: d\nmodules:\n  hooks: [noforce]\n")
	write(t, filepath.Join(d, "hooks", "noforce", "hook.yaml"), "name: noforce\nevent: pre_tool\nmatch:\n  tool: [shell]\nrun: ./run.sh\nfallback: skip\n")
	write(t, filepath.Join(d, "hooks", "noforce", "run.sh"), "#!/bin/sh\n")
	os.Chmod(filepath.Join(d, "hooks", "noforce", "run.sh"), 0o755)
	p2, rep, err := manifest.Load(d)
	if err != nil {
		t.Fatal(err, rep.Issues)
	}
	plan, err := PlanInstall(InstallRequest{Pack: p2, Agents: agents(t, "antigravity"), Modules: hooks, Scope: adapter.ScopeProject, Env: f.env})
	if err != nil {
		t.Fatal(err)
	}
	if err := Apply(plan, now); err != nil {
		t.Fatal(err)
	}
	if m := matcher(); m != "edit_file|run_command|write_file" {
		t.Fatalf("union: %q", m)
	}

	// A hook with no tool filter goes back to "*".
	write(t, filepath.Join(d, "hooks", "noforce", "hook.yaml"), "name: noforce\nevent: pre_tool\nrun: ./run.sh\nfallback: skip\n")
	p2, _, _ = manifest.Load(d)
	plan, _ = PlanInstall(InstallRequest{Pack: p2, Agents: agents(t, "antigravity"), Modules: hooks, Scope: adapter.ScopeProject, Env: f.env})
	if err := Apply(plan, now); err != nil {
		t.Fatal(err)
	}
	if m := matcher(); m != "*" {
		t.Fatalf("no filter: %q", m)
	}
}

func TestOpenCodeSkillsNotDuplicated(t *testing.T) {
	f := setup(t, "alpha")
	ocSkill := filepath.Join(f.env.Home, ".config", "opencode", "skills", "alpha", "SKILL.md")
	exists := func(p string) bool { _, err := os.Stat(p); return err == nil }
	skills := []manifest.Module{manifest.ModuleSkills}

	// Alone: OpenCode gets the skills in its own folder.
	if err := Apply(f.planScope(t, adapter.ScopeUser, skills, "opencode"), now); err != nil {
		t.Fatal(err)
	}
	if !exists(ocSkill) {
		t.Fatal("opencode alone should install into ~/.config/opencode/skills")
	}

	// With Claude: OpenCode reads ~/.claude/skills, so its own copy goes.
	p := f.planScope(t, adapter.ScopeUser, skills, "claude", "opencode")
	if !strings.Contains(strings.Join(p.Notes, "\n"), "opencode: the skills come from claude") {
		t.Fatalf("note: %v", p.Notes)
	}
	if err := Apply(p, now); err != nil {
		t.Fatal(err)
	}
	if exists(ocSkill) || !exists(filepath.Join(f.env.Home, ".claude", "skills", "alpha", "SKILL.md")) {
		t.Fatal("opencode's copy should go and claude's should stay")
	}

	// Later, --agent opencode alone keeps skipping (the lock has claude).
	if again := f.planScope(t, adapter.ScopeUser, skills, "opencode"); again.Changes() != 0 {
		t.Fatalf("opencode with claude in the lock: %v", ops(again))
	}

	// Codex (.agents/skills) also covers it; OpenCode's external-skills switch undoes that.
	g := setup(t, "beta")
	if p := g.planScope(t, adapter.ScopeProject, skills, "codex", "opencode"); !strings.Contains(strings.Join(p.Notes, "\n"), "come from codex") {
		t.Fatalf("codex: %v", p.Notes)
	}
	g.env.Getenv = func(k string) string {
		if k == "OPENCODE_DISABLE_EXTERNAL_SKILLS" {
			return "1"
		}
		return ""
	}
	p = g.planScope(t, adapter.ScopeProject, skills, "codex", "opencode")
	found := false
	for _, a := range p.Actions {
		if a.Agent == "opencode" && a.Op == OpCreate {
			found = true
		}
	}
	if !found {
		t.Fatalf("with OPENCODE_DISABLE_EXTERNAL_SKILLS opencode installs: %v", p.Notes)
	}
}

func TestUninstallRemovedAgent(t *testing.T) {
	f := setup(t, "alpha")
	skill := filepath.Join(f.env.Home, ".gemini", "skills", "alpha", "SKILL.md")
	settings := filepath.Join(f.env.Home, ".gemini", "settings.json")
	write(t, skill, "x")
	write(t, settings, `{"mcpServers": {"demo": {"command": "a"}}}`)
	sum, _ := hashFile(skill)
	lock := &lockfile.Lock{Entries: []lockfile.Entry{
		{Pack: "demo", Version: "0.1.0", Agent: "gemini", Module: "skills", Root: filepath.Dir(filepath.Dir(skill)), Files: []lockfile.File{{Path: skill, SHA256: sum}}},
		{Pack: "demo", Version: "0.1.0", Agent: "gemini", Module: "mcp", Keys: []lockfile.Key{{Path: settings, Name: "demo", SHA256: "x"}}},
	}}
	if err := lock.Save(LockPath(adapter.ScopeUser, f.env)); err != nil {
		t.Fatal(err)
	}
	u, err := PlanUninstall("demo", nil, adapter.ScopeUser, f.env)
	if err != nil {
		t.Fatalf("a removed agent must not block uninstall: %v", err)
	}
	if !strings.Contains(strings.Join(u.Notes, "\n"), "remove \"demo\" from "+settings+" by hand") {
		t.Fatalf("note: %v", u.Notes)
	}
	if err := Apply(u, now); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(skill); !os.IsNotExist(err) {
		t.Fatal("the lock's file should go")
	}
	if b, _ := os.ReadFile(settings); !strings.Contains(string(b), `"demo"`) {
		t.Fatal("the config must not be edited without an adapter")
	}
}

func TestRawSessionHooksInClaudeOnly(t *testing.T) {
	f := setupAgentsHooks(t)
	for _, h := range []struct{ name, event string }{{"rec-end", "session_end"}, {"rec-fail", "post_tool_failure"}} {
		write(t, filepath.Join(f.pack.Dir, "hooks", h.name, "hook.yaml"), "name: "+h.name+"\nevent: "+h.event+"\ninput: raw\nrun: ./run.sh\n")
		write(t, filepath.Join(f.pack.Dir, "hooks", h.name, "run.sh"), "#!/bin/sh\n")
		os.Chmod(filepath.Join(f.pack.Dir, "hooks", h.name, "run.sh"), 0o755)
	}
	f.pack.Modules.Hooks = []string{"rec-end", "rec-fail"}
	only := []manifest.Module{manifest.ModuleHooks}
	p := f.planScope(t, adapter.ScopeProject, only, "claude", "antigravity")
	if len(p.Conflicts) != 0 {
		t.Fatal(p.Conflicts)
	}
	notes := strings.Join(p.Notes, "\n")
	for _, want := range []string{"session_end · raw payload → SessionEnd", "post_tool_failure · raw payload → PostToolUseFailure",
		"antigravity: the session_end event of the hook rec-end doesn't exist in this agent (skipped)"} {
		if !strings.Contains(notes, want) {
			t.Errorf("missing note %q:\n%s", want, notes)
		}
	}
	if err := Apply(p, now); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(f.env.WorkDir, ".claude", "settings.json"))
	for _, want := range []string{`"SessionEnd"`, `"PostToolUseFailure"`, "--event session_end", "--event post_tool_failure", `"matcher": "*"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("settings.json without %s:\n%s", want, b)
		}
	}
	up, err := PlanUninstall("demo", []string{"claude"}, adapter.ScopeProject, f.env)
	if err != nil {
		t.Fatal(err)
	}
	if err := Apply(up, now); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(filepath.Join(f.env.WorkDir, ".claude", "settings.json"))
	if strings.Contains(string(b), "SessionEnd") || strings.Contains(string(b), "PostToolUseFailure") {
		t.Fatalf("uninstall left hooks:\n%s", b)
	}
}

func TestUninstallRemovesConfigAtlanaCreated(t *testing.T) {
	f := setupAgentsHooks(t)
	mods := []manifest.Module{manifest.ModuleMCP, manifest.ModuleHooks}
	settings := filepath.Join(f.env.Home, ".claude", "settings.json")
	if _, err := os.Stat(settings); err == nil {
		t.Fatal("fixture should start without settings.json")
	}
	p := f.planScope(t, adapter.ScopeUser, mods, "claude")
	if err := Apply(p, now); err != nil {
		t.Fatal(err)
	}
	var created []string
	for _, a := range p.Actions {
		if a.Key != "" && a.Base == "" {
			created = append(created, a.Path)
		}
	}
	if len(created) == 0 {
		t.Fatal("no config was created")
	}
	up, err := PlanUninstall("demo", []string{"claude"}, adapter.ScopeUser, f.env)
	if err != nil {
		t.Fatal(err)
	}
	if err := Apply(up, now); err != nil {
		t.Fatal(err)
	}
	for _, path := range created {
		if b, err := os.ReadFile(path); err == nil {
			t.Errorf("%s left behind:\n%s", path, b)
		}
	}
	lock, _ := lockfile.Load(up.LockPath)
	if len(lock.Created) != 0 {
		t.Errorf("lock still lists created configs: %v", lock.Created)
	}
}

func TestUninstallKeepsCreatedConfigTheUserEdited(t *testing.T) {
	f := setupAgentsHooks(t)
	mods := []manifest.Module{manifest.ModuleHooks}
	if err := Apply(f.planScope(t, adapter.ScopeUser, mods, "claude"), now); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(f.env.Home, ".claude", "settings.json")
	b, _ := os.ReadFile(settings)
	// The user adds a setting of their own to the file atlana created.
	write(t, settings, strings.Replace(string(b), "{", `{"theme": "dark",`, 1))
	up, err := PlanUninstall("demo", []string{"claude"}, adapter.ScopeUser, f.env)
	if err != nil {
		t.Fatal(err)
	}
	if err := Apply(up, now); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(settings); err != nil || !strings.Contains(string(b), `"theme": "dark"`) {
		t.Fatalf("user content lost: %v\n%s", err, b)
	}
}

func TestEmptyConfig(t *testing.T) {
	for in, want := range map[string]bool{
		`{}`: true, `{"hooks": {}}`: true, `{"mcpServers": {}, "hooks": {"Stop": []}}`: true,
		`{"theme": "dark"}`: false, `{"hooks": {"Stop": [{"x": 1}]}}`: false, `not json`: false,
	} {
		if got := emptyConfig("c.json", []byte(in)); got != want {
			t.Errorf("%s: %v", in, got)
		}
	}
	if !emptyConfig("c.toml", []byte("# hi\n[mcp_servers]\n\n")) || emptyConfig("c.toml", []byte("[a]\nx = 1\n")) {
		t.Error("toml")
	}
}

func TestCodexHooks(t *testing.T) {
	f := setupAgentsHooks(t) // guard: pre_tool, tool [edit, write]; bye: stop
	cfg := filepath.Join(f.env.WorkDir, ".codex", "hooks.json")
	write(t, cfg, `{"hooks": {"SessionStart": [{"hooks": [{"type": "command", "command": "mine.sh"}]}]}}`)
	p := f.planScope(t, adapter.ScopeProject, []manifest.Module{manifest.ModuleHooks}, "codex")
	if len(p.Conflicts) != 0 {
		t.Fatal(p.Conflicts)
	}
	if err := Apply(p, now); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Hooks map[string][]struct {
			Matcher string
			Hooks   []struct{ Type, Command string }
		}
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if got := doc.Hooks["SessionStart"]; len(got) != 1 || got[0].Hooks[0].Command != "mine.sh" {
		t.Errorf("the user's hook must stay: %s", b)
	}
	pre := doc.Hooks["PreToolUse"]
	if len(pre) != 1 || pre[0].Matcher != "" || !strings.Contains(pre[0].Hooks[0].Command, "--agent codex --event pre_tool") {
		t.Fatalf("PreToolUse: %s", b)
	}
	if st := doc.Hooks["Stop"]; len(st) != 1 || !strings.Contains(st[0].Hooks[0].Command, "--event stop") {
		t.Fatalf("Stop: %s", b)
	}
}

func TestCursorHooks(t *testing.T) {
	f := setupAgentsHooks(t) // guard: pre_tool; bye: stop
	cfg := filepath.Join(f.env.WorkDir, ".cursor", "hooks.json")
	write(t, cfg, `{"version": 1, "hooks": {"sessionStart": [{"command": "mine.sh"}]}}`)
	p := f.planScope(t, adapter.ScopeProject, []manifest.Module{manifest.ModuleHooks}, "cursor")
	if len(p.Conflicts) != 0 {
		t.Fatal(p.Conflicts)
	}
	if err := Apply(p, now); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Version int `json:"version"`
		Hooks   map[string][]struct {
			Command string
		}
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Version != 1 {
		t.Fatalf("version: %s", b)
	}
	if got := doc.Hooks["sessionStart"]; len(got) != 1 || got[0].Command != "mine.sh" {
		t.Errorf("the user's hook must stay: %s", b)
	}
	pre := doc.Hooks["preToolUse"]
	if len(pre) != 1 || !strings.Contains(pre[0].Command, "--agent cursor --event pre_tool") {
		t.Fatalf("preToolUse: %s", b)
	}
	if st := doc.Hooks["stop"]; len(st) != 1 || !strings.Contains(st[0].Command, "--event stop") {
		t.Fatalf("stop: %s", b)
	}
}

func TestCursorHooksVersionSeeded(t *testing.T) {
	f := setupAgentsHooks(t)
	cfg := filepath.Join(f.env.WorkDir, ".cursor", "hooks.json")
	p := f.planScope(t, adapter.ScopeProject, []manifest.Module{manifest.ModuleHooks}, "cursor")
	if err := Apply(p, now); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(b, &doc); err != nil || doc.Version != 1 {
		t.Fatalf("expected version 1 on new file: %v\n%s", err, b)
	}
}
