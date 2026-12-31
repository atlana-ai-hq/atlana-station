package cli

import (
	"errors"
	"flag"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/atlana-ai-hq/atlana-station/internal/i18n"
	"github.com/atlana-ai-hq/atlana-station/internal/moon"
)

// strList is a repeatable string flag (--task, --channel).
type strList []string

func (l *strList) String() string     { return strings.Join(*l, ",") }
func (l *strList) Set(v string) error { *l = append(*l, v); return nil }

// newCmd is `station new <kind>`; only moon exists for now.
func (a *App) newCmd(args []string) error {
	if len(args) == 0 || args[0] != "moon" {
		return i18n.Errorf("%w: use `station new moon <name> --provider … --purpose … --task …`", ErrUsage)
	}
	return a.newMoon(args[1:])
}

// newMoon writes a moon folder with the same flags and bytes as `moons new <name>`.
func (a *App) newMoon(args []string) error {
	fs := flag.NewFlagSet("new moon", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	var s moon.Spec
	var tasks, channels strList
	fs.StringVar(&s.Provider, "provider", "", i18n.T("claude, grok, opencode, openai, gemini, openrouter or local"))
	fs.StringVar(&s.Auth, "auth", "subscription", i18n.T("subscription or api_key"))
	fs.StringVar(&s.Endpoint, "endpoint", "", i18n.T("the server URL, only for --provider local"))
	fs.StringVar(&s.Model, "model", "", i18n.T("the model; empty uses the provider's default"))
	fs.StringVar(&s.Purpose, "purpose", "", i18n.T("one line: what this moon is for"))
	fs.StringVar(&s.Role, "role", "", i18n.T("worker, orchestrator or watcher; empty sets no role"))
	fs.Var(&tasks, "task", i18n.T("a task; repeat for more"))
	fs.Var(&channels, "channel", i18n.T("a channel from moons.yaml; repeat for more"))
	fs.IntVar(&s.Budget, "budget", 0, i18n.T("max tokens per session; 0 means no limit"))
	fs.IntVar(&s.MaxTokens, "max-tokens", 0, i18n.T("the context window; 0 uses 100000"))
	force := fs.Bool("force", false, i18n.T("replace an existing moon.yaml"))
	dir := fs.String("dir", ".moons/moons", i18n.T("the folder the moon folder goes in"))
	rest, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return i18n.Errorf("%w: use `station new moon <name> --provider … --purpose … --task …`", ErrUsage)
	}
	s.Name, s.Tasks, s.Channels = rest[0], tasks, channels
	if p := s.Problems(); len(p) > 0 {
		return fmt.Errorf("%w: %s", ErrUsage, strings.Join(p, "; "))
	}
	target := *dir
	if !filepath.IsAbs(target) && a.Env.WorkDir != "" {
		target = filepath.Join(a.Env.WorkDir, target)
	}
	file, issues, err := moon.Create(target, s, *force)
	switch {
	case errors.Is(err, moon.ErrExists):
		return i18n.Errorf("%s already exists; add --force to replace it", file)
	case err != nil:
		return err
	case len(issues) > 0:
		var msgs []string
		for _, is := range issues {
			msgs = append(msgs, is.String())
		}
		return i18n.Errorf("the moon isn't valid, nothing was written: %s", strings.Join(msgs, "; "))
	}
	fmt.Fprintln(a.Stdout, i18n.Sprintf("wrote %s", file))
	if s.Provider != "local" {
		fmt.Fprintln(a.Stdout, i18n.Sprintf("Next: `moons login %s`, then `moons` to talk to it.", s.Provider))
	}
	return nil
}
