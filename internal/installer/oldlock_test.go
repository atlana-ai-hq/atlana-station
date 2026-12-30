package installer

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/atlana-ai-hq/atlana-station/internal/adapter"
	"github.com/atlana-ai-hq/atlana-station/internal/lockfile"
	"github.com/atlana-ai-hq/atlana-station/internal/manifest"
)

// A lockfile written before ADR 0025 (no backup or other files next to it)
// still loads, updates and uninstalls.
func TestLockfileFromBeforeRecovery(t *testing.T) {
	mods := []manifest.Module{manifest.ModuleSkills, manifest.ModuleMCP}
	old := func(t *testing.T) (f fixture, skill, cfg string) {
		f = setupShared(t)
		skill = filepath.Join(f.env.WorkDir, ".claude", "skills", "keep", "SKILL.md")
		cfg = filepath.Join(f.env.WorkDir, ".mcp.json")
		write(t, skill, "---\nname: keep\ndescription: old\n---\n")
		write(t, cfg, `{"mcpServers": {"drop": {"command": "b"}}}`)
		file, err := hashFile(skill)
		if err != nil {
			t.Fatal(err)
		}
		kc, err := configFor("claude", manifest.ModuleMCP, adapter.ScopeProject, f.env)
		if err != nil {
			t.Fatal(err)
		}
		doc, err := kc.open([]byte(read(t, cfg)))
		if err != nil {
			t.Fatal(err)
		}
		key, _ := doc.Hash("drop")
		write(t, LockPath(adapter.ScopeProject, f.env), strings.NewReplacer("ROOT", inJSON(f.env.WorkDir), "PACK", inJSON(f.pack.Dir), "FILE", file, "ITEM", key, "~", inJSON(string(filepath.Separator))).Replace(`{
  "version": 1,
  "entries": [
    {"pack": "demo", "version": "0.0.9", "source": "PACK", "agent": "claude", "module": "mcp", "root": "ROOT", "installedAt": "2026-01-01T00:00:00Z",
     "files": null, "keys": [{"path": "ROOT~.mcp.json", "name": "drop", "sha256": "ITEM"}]},
    {"pack": "demo", "version": "0.0.9", "source": "PACK", "agent": "claude", "module": "skills", "root": "ROOT~.claude~skills", "installedAt": "2026-01-01T00:00:00Z",
     "files": [{"path": "ROOT~.claude~skills~keep~SKILL.md", "sha256": "FILE"}]}
  ],
  "created": ["ROOT~.mcp.json"]
}
`))
		return f, skill, cfg
	}
	t.Run("update", func(t *testing.T) {
		f, skill, _ := old(t)
		before := read(t, LockPath(adapter.ScopeProject, f.env))
		p := f.planScope(t, adapter.ScopeProject, mods, "claude")
		if len(p.Conflicts) > 0 {
			t.Fatal(p.Conflicts)
		}
		if err := Apply(p, now); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(read(t, skill), "old") {
			t.Error("the skill wasn't updated")
		}
		if read(t, lockfile.BackupPath(LockPath(adapter.ScopeProject, f.env))) != before {
			t.Error("the old lockfile should be the backup")
		}
		f.uninstall(t)
		if exists(skill) {
			t.Error("the skill is still there")
		}
	})
	t.Run("uninstall", func(t *testing.T) {
		f, skill, cfg := old(t)
		f.uninstall(t)
		if exists(skill) || exists(cfg) {
			t.Error("uninstall must remove the skill and the config atlana created")
		}
	})
	t.Run("repair has nothing to do", func(t *testing.T) {
		f, _, _ := old(t)
		if f.planRepair(t, nil).NeedsRepair() {
			t.Error("an old lockfile isn't broken")
		}
	})
}
