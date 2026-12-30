package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atlana-ai-hq/atlana-station/internal/adapter"
	"github.com/atlana-ai-hq/atlana-station/internal/i18n"
	"github.com/atlana-ai-hq/atlana-station/internal/installer"
)

// An edit made while the [y/N] prompt is open is kept, and the error names the file.
func TestEditDuringThePromptIsKept(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.English) })
	for lang, want := range map[i18n.Lang]string{
		i18n.English:    "claude: %s changed since the plan; nothing was written, run again",
		i18n.Portuguese: "claude: %s mudou desde o plano; nada foi gravado, rode de novo",
	} {
		t.Run(string(lang), func(t *testing.T) {
			app, out, errb := newApp(t)
			i18n.Set(lang)
			app.Interactive = true
			dst := filepath.Join(app.Env.Home, ".claude", "skills", "conventional-commit-message", "SKILL.md")
			var before string
			app.Stdin = &probe{Reader: strings.NewReader("y\n"), check: func() {
				if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
					t.Error(err)
				}
				if err := os.WriteFile(dst, []byte("mine"), 0o644); err != nil {
					t.Error(err)
				}
				before = tree(t, filepath.Join(app.Env.Home, ".claude"))
			}}
			if code := app.Run([]string{"install", helloPack, "--only", "skills", "--agent", "claude"}); code == 0 {
				t.Fatalf("the install must fail\n%s", out)
			}
			if w := strings.ReplaceAll(want, "%s", dst); !strings.Contains(errb.String(), w) {
				t.Errorf("want %q in:\n%s", w, errb)
			}
			if after := tree(t, filepath.Join(app.Env.Home, ".claude")); after != before {
				t.Errorf("something was written:\n--- before\n%s--- after\n%s", before, after)
			}
			if exists(installer.LockPath(adapter.ScopeUser, app.Env)) {
				t.Error("atlana.lock was written")
			}
		})
	}
}
