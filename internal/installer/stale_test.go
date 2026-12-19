package installer

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atlana-ai-hq/atlana-station/internal/adapter"
	"github.com/atlana-ai-hq/atlana-station/internal/lockfile"
	"github.com/atlana-ai-hq/atlana-station/internal/manifest"
)

// snapshot lists every path under dir with its mode and content.
func snapshot(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		st, err := d.Info()
		if err != nil {
			return err
		}
		var raw []byte
		if st.Mode().IsRegular() {
			if raw, err = os.ReadFile(p); err != nil {
				return err
			}
		}
		fmt.Fprintf(&b, "%s %s %q\n", p, st.Mode(), raw)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// Each case changes one thing between the plan and Apply. Apply must refuse and
// leave HOME exactly as that change left it.
func TestApplyWritesNothingIfSomethingChanged(t *testing.T) {
	mods := []manifest.Module{manifest.ModuleMCP, manifest.ModuleSkills}
	skill := func(f fixture, name string) string {
		return filepath.Join(f.env.Home, ".cursor", "skills", name, "SKILL.md")
	}
	source := func(f fixture) string { return filepath.Join(f.pack.Dir, "skills", "alpha", "SKILL.md") }
	const v2 = "---\nname: alpha\ndescription: v2\n---\n"
	remove := func(t *testing.T, path string) {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	install := func(t *testing.T, f fixture) *Plan { return f.planScope(t, adapter.ScopeUser, mods, "cursor") }
	update := func(t *testing.T, f fixture) *Plan {
		write(t, source(f), v2)
		return install(t, f)
	}
	uninstall := func(t *testing.T, f fixture) *Plan {
		p, err := PlanUninstall("demo", nil, adapter.ScopeUser, f.env)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}

	for _, c := range []struct {
		name      string
		installed bool // the pack is already installed when the plan is made
		plan      func(*testing.T, fixture) *Plan
		change    func(*testing.T, fixture, *Plan)
		want      error
	}{
		{"create: the file appeared", false, install,
			func(t *testing.T, f fixture, _ *Plan) { write(t, skill(f, "alpha"), "mine") }, ErrStale},
		{"create: the same content appeared", false, install,
			func(t *testing.T, f fixture, _ *Plan) {
				b, _ := os.ReadFile(source(f))
				write(t, skill(f, "alpha"), string(b))
			}, ErrStale},
		{"update: the file was edited", true, update,
			func(t *testing.T, f fixture, _ *Plan) { write(t, skill(f, "alpha"), "mine") }, ErrStale},
		{"update: the file was deleted", true, update,
			func(t *testing.T, f fixture, _ *Plan) { remove(t, skill(f, "alpha")) }, ErrStale},
		{"unchanged: the file was edited", true, install,
			func(t *testing.T, f fixture, _ *Plan) { write(t, skill(f, "alpha"), "mine") }, ErrStale},
		{"remove: the file was edited", true, uninstall,
			func(t *testing.T, f fixture, _ *Plan) { write(t, skill(f, "alpha"), "mine") }, ErrStale},
		{"remove: the file was deleted", true, uninstall,
			func(t *testing.T, f fixture, _ *Plan) { remove(t, skill(f, "alpha")) }, ErrStale},
		{"config: edited", true, uninstall,
			func(t *testing.T, f fixture, _ *Plan) {
				write(t, filepath.Join(f.env.Home, ".cursor", "mcp.json"), `{"theme": "dark"}`)
			}, ErrStale},
		{"pack: a file was edited", false, install,
			func(t *testing.T, f fixture, _ *Plan) { write(t, source(f), v2) }, ErrSourceChanged},
		{"pack: a file was deleted", false, install,
			func(t *testing.T, f fixture, _ *Plan) { remove(t, source(f)) }, ErrSourceChanged},
		{"lock: appeared", false, install,
			func(t *testing.T, _ fixture, p *Plan) {
				if err := (&lockfile.Lock{}).Save(p.LockPath); err != nil {
					t.Fatal(err)
				}
			}, ErrStaleLock},
		{"lock: deleted", true, uninstall,
			func(t *testing.T, _ fixture, p *Plan) { remove(t, p.LockPath) }, ErrStaleLock},
		{"lock: another pack now owns the file", true, uninstall,
			func(t *testing.T, f fixture, p *Plan) {
				l, err := lockfile.Load(p.LockPath)
				if err != nil {
					t.Fatal(err)
				}
				e, _ := l.Find("demo", "cursor", "skills")
				e.Pack = "other"
				l.Put(e)
				if err := l.Save(p.LockPath); err != nil {
					t.Fatal(err)
				}
			}, ErrStaleLock},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := setupMCP(t)
			if c.installed {
				if err := Apply(install(t, f), now); err != nil {
					t.Fatal(err)
				}
			}
			p := c.plan(t, f)
			if len(p.Conflicts) > 0 {
				t.Fatalf("conflicts: %v", p.Conflicts)
			}
			c.change(t, f, p)
			before := snapshot(t, f.env.Home)
			if err := Apply(p, now); !errors.Is(err, c.want) {
				t.Errorf("got %v, want %v", err, c.want)
			}
			if after := snapshot(t, f.env.Home); after != before {
				t.Errorf("Apply wrote something:\n--- before\n%s--- after\n%s", before, after)
			}
		})
	}
}

// A pack file that changes after the checks, during the copy, never reaches the destination.
func TestCopyFileRefusesAnotherContent(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "out", "dst")
	write(t, src, "new")
	write(t, dst, "old")
	if err := copyFile(src, dst, hashBytes([]byte("planned"))); !errors.Is(err, ErrSourceChanged) {
		t.Fatalf("want ErrSourceChanged, got %v", err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "old" {
		t.Fatalf("the destination was replaced: %q", b)
	}
	if left, _ := os.ReadDir(filepath.Dir(dst)); len(left) != 1 {
		t.Fatalf("temp files left behind: %v", left)
	}
	if err := copyFile(src, dst, hashBytes([]byte("new"))); err != nil {
		t.Fatal(err)
	}
}
