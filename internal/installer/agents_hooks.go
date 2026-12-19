package installer

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/atlana-ai-hq/atlana-station/internal/i18n"

	"github.com/atlana-ai-hq/atlana-station/internal/adapter"
	"github.com/atlana-ai-hq/atlana-station/internal/lockfile"
	"github.com/atlana-ai-hq/atlana-station/internal/manifest"
)

// HooksDir is where an agent's installed hooks live: the dispatcher only reads
// this directory. user: $XDG_CONFIG_HOME/atlana/hooks/<agent>; project:
// <project>/.atlana/hooks/<agent>.
func HooksDir(scope adapter.Scope, env adapter.Env, agent string) (string, error) {
	if scope == adapter.ScopeProject {
		if env.WorkDir == "" {
			return "", i18n.New("empty project directory")
		}
		return filepath.Join(env.WorkDir, ".atlana", "hooks", agent), nil
	}
	return filepath.Join(filepath.Dir(LockPath(scope, env)), "hooks", agent), nil
}

// dispatcherMatch recognizes, in a hooks.<event> array, the item that calls our dispatcher.
// Claude/Codex/Antigravity nest the command under hooks[]; Cursor uses a flat {command}.
func dispatcherMatch(agent, dir string) func(string, map[string]any) bool {
	marker := fmt.Sprintf(" hook dispatch --agent %s ", agent)
	suffix := "--dir " + adapter.ShellQuote(filepath.Clean(dir))
	has := func(cmd string) bool {
		return strings.Contains(cmd, marker) && strings.HasSuffix(cmd, suffix)
	}
	return func(_ string, item map[string]any) bool {
		if cmd, ok := item["command"].(string); ok && has(cmd) {
			return true
		}
		hooks, _ := item["hooks"].([]any)
		for _, h := range hooks {
			m, _ := h.(map[string]any)
			cmd, _ := m["command"].(string)
			if has(cmd) {
				return true
			}
		}
		return false
	}
}

// planAgents translates each canonical subagent into the agent's file.
func planAgents(plan *Plan, lock *lockfile.Lock, p *manifest.Pack, ad adapter.Adapter, scope adapter.Scope, env adapter.Env) error {
	aa, ok := ad.(adapter.AgentsAdapter)
	if !ok {
		plan.Notes = append(plan.Notes, i18n.Sprintf("%s: subagents aren't supported by the %s adapter yet (skipped)", ad.ID(), ad.Name()))
		return nil
	}
	root, err := aa.AgentsRoot(scope, env)
	if err != nil {
		return fmt.Errorf("%s: %w", ad.ID(), err)
	}
	fp := newFilePlanner(plan, lock, p.Name, ad.ID(), manifest.ModuleAgents, root)
	for _, name := range p.Modules.Agents {
		s, err := p.Subagent(name)
		if err != nil {
			return err
		}
		file, content, notes, err := aa.Subagent(s)
		plan.Notes = append(plan.Notes, notes...)
		if err != nil {
			plan.Notes = append(plan.Notes, i18n.Sprintf("%s: subagent %s skipped: %v", ad.ID(), name, err))
			continue
		}
		if err := fp.add(Action{Path: filepath.Join(root, file), Content: content, SHA256: hashBytes(content)}); err != nil {
			return err
		}
	}
	return fp.finish()
}

// planCommands writes each slash command in the agent's format.
func planCommands(plan *Plan, lock *lockfile.Lock, p *manifest.Pack, ad adapter.Adapter, scope adapter.Scope, env adapter.Env) error {
	ca, ok := ad.(adapter.CommandsAdapter)
	if !ok {
		plan.Notes = append(plan.Notes, i18n.Sprintf("%s: commands aren't supported by the %s adapter (skipped)", ad.ID(), ad.Name()))
		return nil
	}
	root, err := ca.CommandsRoot(scope, env)
	if err != nil {
		return fmt.Errorf("%s: %w", ad.ID(), err)
	}
	fp := newFilePlanner(plan, lock, p.Name, ad.ID(), manifest.ModuleCommands, root)
	for _, name := range p.Modules.Commands {
		c, err := p.Command(name)
		if err != nil {
			return err
		}
		file, content, notes, err := ca.Command(c)
		plan.Notes = append(plan.Notes, notes...)
		if err != nil {
			plan.Notes = append(plan.Notes, i18n.Sprintf("%s: command %s skipped: %v", ad.ID(), name, err))
			continue
		}
		if err := fp.add(Action{Path: filepath.Join(root, file), Content: content, SHA256: hashBytes(content)}); err != nil {
			return err
		}
	}
	return fp.finish()
}

// planHooks copies the hooks to HooksDir and wires one dispatcher per event into
// the agent's config. Agents without hooks follow each hook's fallback.
func planHooks(plan *Plan, lock *lockfile.Lock, p *manifest.Pack, ad adapter.Adapter, scope adapter.Scope, env adapter.Env) error {
	hooks := make([]manifest.Hook, 0, len(p.Modules.Hooks))
	for _, name := range p.Modules.Hooks {
		h, err := p.Hook(name)
		if err != nil {
			return err
		}
		hooks = append(hooks, h)
	}
	ha, isConfig := ad.(adapter.HooksAdapter)
	pa, isPlugin := ad.(adapter.PluginHooksAdapter)
	if (!isConfig && !isPlugin) || !ad.Supports(manifest.ModuleHooks) {
		return planHookFallbacks(plan, lock, p, ad, hooks, scope, env)
	}
	hookEvent := func(e string) (string, bool) {
		if isPlugin {
			return pa.HookEvent(e)
		}
		return ha.HookEvent(e)
	}
	if env.Exe == "" {
		return i18n.New("don't know the path of the atlana binary to wire the hooks")
	}
	if strings.Contains(env.Exe, "go-build") {
		plan.Notes = append(plan.Notes, i18n.Sprintf("%s: atlana is running from a temporary binary (%s); the hooks will break when it goes away. Install it with go install", ad.ID(), env.Exe))
	}

	dir, err := HooksDir(scope, env, ad.ID())
	if err != nil {
		return err
	}
	fp := newFilePlanner(plan, lock, p.Name, ad.ID(), manifest.ModuleHooks, dir)
	events := map[string]bool{}
	for _, h := range hooks {
		native, ok := hookEvent(h.Event)
		if !ok {
			plan.Notes = append(plan.Notes, i18n.Sprintf("%s: the %s event of the hook %s doesn't exist in this agent (skipped)", ad.ID(), h.Event, h.Name))
			continue
		}
		events[h.Event] = true
		desc := h.Event
		if len(h.Match.Tool) > 0 {
			desc += " · " + strings.Join(h.Match.Tool, ",")
		}
		if len(h.Match.Path) > 0 {
			desc += " · " + strings.Join(h.Match.Path, ",")
		}
		if h.Raw() {
			desc += " · raw payload"
		}
		plan.Notes = append(plan.Notes, i18n.Sprintf("%s: the hook %s will run hooks/%s/%s on your machine (%s → %s)", ad.ID(), h.Name, h.Name, filepath.Clean(h.Run), desc, native))
		if err := copyTree(fp, h.Dir, filepath.Join(dir, p.Name, h.Name)); err != nil {
			return err
		}
	}
	if isPlugin {
		return planHookPlugin(plan, fp, pa, p.Name, ad.ID(), dir, events, scope, env)
	}
	if err := fp.finish(); err != nil {
		return err
	}

	kc, err := configFor(ad.ID(), manifest.ModuleHooks, scope, env)
	if err != nil {
		return err
	}
	doc, base, err := openConfig(plan, kc.Path, kc.open)
	if err != nil {
		plan.Conflicts = append(plan.Conflicts, fmt.Sprintf("%s: %v", ad.ID(), err))
		return nil
	}
	prev, _ := lock.Find(p.Name, ad.ID(), string(manifest.ModuleHooks))
	var acts []Action
	planned := map[string]bool{}
	evs := make([]string, 0, len(events))
	for e := range events {
		evs = append(evs, e)
	}
	sort.Strings(evs)
	for _, e := range evs {
		native, _ := ha.HookEvent(e)
		item := ha.HookEntry(native, adapter.DispatchCommand(env.Exe, ad.ID(), e, dir))
		if tm, ok := ad.(adapter.ToolMatcherAdapter); ok && item["matcher"] != nil {
			item["matcher"] = tm.ToolMatcher(toolCategories(hooks, e, dir, p.Name))
		}
		want, err := doc.HashOf(native, item)
		if err != nil {
			return err
		}
		planned[native] = true
		a := Action{Agent: ad.ID(), Module: manifest.ModuleHooks, Path: kc.Path, Key: native, SHA256: want, Base: base}
		cur, exists := doc.Hash(native)
		a.KeyBase = cur
		switch {
		case !exists:
			a.Op = OpCreate
		case cur == want:
			a.Op = OpUnchanged
		default:
			// The item is recognized by the dispatcher command: it's ours; it changes when the binary moves.
			a.Op = OpUpdate
		}
		if a.Op != OpUnchanged {
			if err := doc.Set(native, item); err != nil {
				return err
			}
		}
		acts = append(acts, a)
	}
	acts = append(acts, dropKeys(plan, lock, doc, prev, []string{prev.Key()}, kc.Path, base, planned)...)
	content := doc.Bytes()
	if ad.ID() == "cursor" {
		content = ensureCursorHooksVersion(content)
	}
	for i := range acts {
		acts[i].Content = content
	}
	plan.Actions = append(plan.Actions, acts...)
	return nil
}

// ensureCursorHooksVersion keeps Cursor's required top-level "version": 1.
func ensureCursorHooksVersion(raw []byte) []byte {
	var top map[string]any
	if err := json.Unmarshal(raw, &top); err != nil {
		return raw
	}
	switch v := top["version"].(type) {
	case float64:
		if v == 1 {
			return raw
		}
	case json.Number:
		if v.String() == "1" {
			return raw
		}
	}
	top["version"] = 1
	out, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		return raw
	}
	return append(out, '\n')
}

// planHookPlugin generates the pack's plugin (a file of the pack itself in the
// lock) instead of config items. With no supported events, the plugin goes
// (finish removes it).
func planHookPlugin(plan *Plan, fp *filePlanner, pa adapter.PluginHooksAdapter, pack, agent, dir string, events map[string]bool, scope adapter.Scope, env adapter.Env) error {
	if len(events) > 0 {
		pdir, err := pa.PluginsDir(scope, env)
		if err != nil {
			return err
		}
		evs := make([]string, 0, len(events))
		for e := range events {
			evs = append(evs, e)
		}
		sort.Strings(evs)
		file, content := pa.HookPlugin(pack, env.Exe, dir, evs)
		if err := fp.add(Action{Path: filepath.Join(pdir, file), Content: content, SHA256: hashBytes(content)}); err != nil {
			return err
		}
		plan.Notes = append(plan.Notes, i18n.Sprintf("%s: the hooks are installed as a plugin (%s); restart %s to load it", agent, file, agent))
	}
	return fp.finish()
}

// planHookFallbacks applies rule | skip | fail for agents without hooks.
func planHookFallbacks(plan *Plan, lock *lockfile.Lock, p *manifest.Pack, ad adapter.Adapter, hooks []manifest.Hook, scope adapter.Scope, env adapter.Env) error {
	var rules []adapter.RuleFile
	for _, h := range hooks {
		switch h.Fallback {
		case "fail":
			plan.Conflicts = append(plan.Conflicts, i18n.Sprintf("%s: the hook %s requires hook support (fallback: fail), and %s has none", ad.ID(), h.Name, ad.Name()))
		case "skip":
			plan.Notes = append(plan.Notes, i18n.Sprintf("%s: no hook support; the hook %s was skipped (fallback: skip)", ad.ID(), h.Name))
		case "rule":
			b, err := os.ReadFile(h.RulePath())
			if err != nil {
				return err
			}
			rules = append(rules, adapter.RuleFile{Rel: "hooks/" + h.Name + ".md", Content: b})
		}
	}
	if len(rules) == 0 {
		return nil
	}
	ra, ok := ad.(adapter.RulesAdapter)
	if !ok {
		plan.Notes = append(plan.Notes, i18n.Sprintf("%s: no hooks and no rules; the hooks with fallback: rule were skipped", ad.ID()))
		return nil
	}
	root, err := ra.RulesRoot(scope, env)
	if errors.Is(err, adapter.ErrUnsupported) {
		plan.Notes = append(plan.Notes, i18n.Sprintf("%s: rule fallback skipped: %v", ad.ID(), err))
		return nil
	}
	if err != nil {
		return err
	}
	outs, notes, err := ra.Rules(p.Name, rules, scope, env)
	if err != nil {
		return err
	}
	fp := newFilePlanner(plan, lock, p.Name, ad.ID(), manifest.ModuleHooks, root)
	for _, o := range outs {
		if err := fp.add(Action{Path: o.Path, Content: o.Content, SHA256: hashBytes(o.Content)}); err != nil {
			return err
		}
	}
	plan.Notes = append(plan.Notes, i18n.Sprintf("%s: no hook support; %d hook(s) installed as a rule (fallback: rule)", ad.ID(), len(outs)))
	plan.Notes = append(plan.Notes, notes...)
	return fp.finish()
}

// copyTree plans the copy of src to dst (without symbolic links).
func copyTree(fp *filePlanner, src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return i18n.Errorf("%s: symbolic links aren't allowed", path)
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		sum, err := hashFile(path)
		if err != nil {
			return err
		}
		return fp.add(Action{Path: filepath.Join(dst, rel), Source: path, SHA256: sum})
	})
}

func hashBytes(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// toolCategories gathers the tools the event's hooks filter on: those of the
// pack being installed and those of other packs already installed in dir.
// A hook with no tool filter returns "" (the matcher becomes "*"). On uninstall
// the matcher can stay wider than needed: that only causes extra confirmations,
// never less protection.
func toolCategories(current []manifest.Hook, event, dir, pack string) []string {
	all := append([]manifest.Hook(nil), current...)
	files, _ := filepath.Glob(filepath.Join(dir, "*", "*", "hook.yaml"))
	for _, f := range files {
		hd := filepath.Dir(f)
		if filepath.Base(filepath.Dir(hd)) == pack {
			continue // the current version comes from current
		}
		if h, err := manifest.ParseHook(hd); err == nil {
			all = append(all, h)
		}
	}
	var cats []string
	for _, h := range all {
		if h.Event != event {
			continue
		}
		if len(h.Match.Tool) == 0 {
			return []string{""}
		}
		cats = append(cats, h.Match.Tool...)
	}
	return cats
}
