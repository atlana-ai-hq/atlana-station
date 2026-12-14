package moon

import (
	"strings"
	"testing"
)

// Moon roles (atlana-moons US-24). A custom role name (atlana-moons US-34)
// is valid here: only moons, which reads moons.yaml roles:, knows whether it
// is defined.
func TestRole(t *testing.T) {
	for role, valid := range map[string]bool{"worker": true, "orchestrator": true, "watcher": true, "reviewer": true, "docs-writer": true,
		"Boss": false, "1st": false, "a b": false, `""`: false, "[worker]": false} {
		dir := t.TempDir()
		write(t, dir, map[string]string{"moon.yaml": base + "role: " + role + "\n"})
		_, issues := Check(dir)
		if valid && len(issues) > 0 {
			t.Errorf("%q: %v", role, issues)
		}
		if !valid && (len(issues) != 1 || !strings.Contains(issues[0].String(), "role")) {
			t.Errorf("%q: want one role issue, got %v", role, issues)
		}
	}
}
