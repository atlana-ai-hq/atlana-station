// Package cli implements the station (Atlana Station) commands with the standard library (flag).
package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/atlana-ai-hq/atlana-station/internal/adapter"
	"github.com/atlana-ai-hq/atlana-station/internal/build"
	"github.com/atlana-ai-hq/atlana-station/internal/hookrun"
	"github.com/atlana-ai-hq/atlana-station/internal/i18n"
	"github.com/atlana-ai-hq/atlana-station/internal/installer"
	"github.com/atlana-ai-hq/atlana-station/internal/manifest"
	"github.com/atlana-ai-hq/atlana-station/internal/moon"
	"github.com/atlana-ai-hq/atlana-station/internal/registry"
	"github.com/atlana-ai-hq/atlana-station/internal/scan"
	"github.com/atlana-ai-hq/atlana-station/internal/source"
	"github.com/atlana-ai-hq/atlana-station/spec"
)

// Version is set by the release build via -ldflags "-X .../internal/cli.Version=x.y.z".
var Version = devVersion

const devVersion = "0.1.0-dev"

// currentVersion uses the module version when the binary came from
// `go install ...@vX.Y.Z`, which doesn't pass -ldflags.
func currentVersion() string {
	bi, _ := debug.ReadBuildInfo()
	main := ""
	if bi != nil {
		main = bi.Main.Version
	}
	return resolveVersion(Version, main)
}

func resolveVersion(stamped, module string) string {
	if stamped != devVersion || module == "" || module == "(devel)" {
		return stamped
	}
	return strings.TrimPrefix(module, "v")
}

// App holds the process dependencies; in tests they are all fakes.
type App struct {
	Stdout io.Writer
	Stderr io.Writer
	Stdin  io.Reader
	Env    adapter.Env
	Now    func() time.Time
	// Interactive says whether we can ask "Apply?" in the terminal.
	Interactive bool
	// Fetcher fetches remote sources; nil = the user's git, cached in ~/.cache/atlana.
	Fetcher *source.Fetcher

	interrupts *interrupts // of the running command; nil = signals aren't handled
}

// ErrUsage marks a usage error (exit 2).
var ErrUsage = i18n.Sentinel("invalid usage")

const usage = `station: one format, every agent.

Usage:
  station <command> [arguments]

Commands:
  version                       show the version
  doctor                        detect installed agents and what each adapter supports
  validate [path]               validate packs (atlana.yaml + SKILL.md) and moons (moon.yaml); default: .
  install <pack> [flags]        plan and install a pack: local path, github:owner/repo//path@ref,
                                <registry-name>//path@ref or a Constellations name
  constellations search [words] [--kind moon|pack]
                                find shared packs and moons in the catalogues
  constellations check [file] [--offline]
                                check a catalogue and every entry in it (for its CI)
  new moon <name> --provider p --purpose "…" --task "…" [flags]
                                write a moon folder (same flags as moons new; -h lists them)
  moons [args]                  run moons, the moon runtime (installed separately)
  uninstall <pack-name>         remove exactly what atlana.lock recorded
  status                        show what is installed and whether it was edited
  repair [--scope user|project] [--dry-run] [--yes]
                                finish an interrupted install/uninstall
  registry list [--all] [--json]
                                projects in the local registry (private ones only with access)
  registry add <name> <source> [--private] [--path <local clone>]
  registry remove <name>
  build <pack> --target <t>     build a native plugin in dist/: claude-plugin, cursor-plugin,
                                agent-plugin (--out, --only)
  scan [path] [--show]          look for private names (local list) and private packs before publishing
  hook dispatch [flags]         internal: called by agents when a hook fires
  mcp                           MCP server over stdio for agents (read-only: plans, never applies)

install/uninstall flags:
  --agent cursor,claude         target agents (default: the detected ones)
  --only skills                 modules (rules,skills,agents,hooks,commands,mcp);
                                hooks are installed only when listed here
  --scope user|project          where to install (default: user)
  --dry-run                     only show the plan
  --yes                         apply without asking (CI)
  --lock-timeout 60s            how long to wait for another station process;
                                0 fails at once, none waits forever

Catalogues: github:atlana-ai-hq/constellations, or the comma-separated list in
ATLANA_CONSTELLATIONS (for example a private team catalogue first).

Messages are in English; set ATLANA_LANG=pt-BR (or a pt_* locale) for Portuguese.
`

// Run runs the CLI and returns the exit code.
func (a *App) Run(args []string) int {
	if len(args) == 0 {
		fmt.Fprint(a.Stderr, i18n.T(usage))
		return 2
	}
	var err error
	switch args[0] {
	case "version", "--version", "-v":
		err = a.version()
	case "doctor":
		err = a.doctor()
	case "validate":
		err = a.validate(args[1:])
	case "install":
		err = a.interruptible(a.install, args[1:])
	case "uninstall":
		err = a.interruptible(a.uninstall, args[1:])
	case "repair":
		err = a.interruptible(a.repair, args[1:])
	case "hook":
		return a.hook(args[1:])
	case "registry":
		err = a.registry(args[1:])
	case "scan":
		err = a.scan(args[1:])
	case "build":
		err = a.build(args[1:])
	case "status":
		err = a.status()
	case "mcp":
		err = a.mcp(args[1:])
	case "constellations":
		err = a.constellationsCmd(args[1:])
	case "new":
		err = a.newCmd(args[1:])
	case "moons":
		return a.moons(args[1:])
	case "help", "--help", "-h":
		fmt.Fprint(a.Stdout, i18n.T(usage))
		return 0
	default:
		fmt.Fprintf(a.Stderr, "%s\n\n%s", i18n.Sprintf("unknown command %q", args[0]), i18n.T(usage))
		return 2
	}
	if err == nil {
		return 0
	}
	fmt.Fprintln(a.Stderr, "station:", err)
	var kept errKept
	switch {
	case errors.Is(err, ErrUsage):
		return 2
	case errors.As(err, &kept):
		return 3
	case errors.Is(err, errInterrupted):
		return exitInterrupted
	}
	return 1
}

func (a *App) version() error {
	commit := ""
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			if s.Key == "vcs.revision" && len(s.Value) >= 7 {
				commit = " (" + s.Value[:7] + ")"
			}
		}
	}
	fmt.Fprintf(a.Stdout, "station %s%s · spec %s\n", currentVersion(), commit, spec.APIVersion)
	return nil
}

func (a *App) doctor() error {
	tw := tabwriter.NewWriter(a.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, i18n.T("AGENT\tID\tDETECTED\tSUPPORTED MODULES\tEVIDENCE"))
	for _, ad := range adapter.All() {
		d := ad.Detect(a.Env)
		found := i18n.T("no")
		if d.Installed {
			found = i18n.T("yes")
		}
		if adapter.IsExporter(ad) {
			found += i18n.T(" (export only)")
		}
		var mods []string
		for _, m := range manifest.AllModules {
			if ad.Supports(m) {
				mods = append(mods, string(m))
			}
		}
		supported := strings.Join(mods, ",")
		if supported == "" {
			supported = i18n.T("(detection only for now)")
		}
		ev := strings.Join(d.Evidence, "; ")
		if ev == "" {
			ev = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", ad.Name(), ad.ID(), found, supported, ev)
	}
	return tw.Flush()
}

func (a *App) validate(args []string) error {
	root := "."
	if len(args) > 1 {
		return i18n.Errorf("%w: validate takes one path", ErrUsage)
	}
	if len(args) == 1 {
		root = args[0]
	}
	dirs, err := manifest.Find(root)
	if err != nil {
		return err
	}
	moons, err := manifest.FindFile(root, moon.FileName)
	if err != nil {
		return err
	}
	if len(dirs) == 0 && len(moons) == 0 {
		return i18n.Errorf("no %s or %s found in %s", manifest.FileName, moon.FileName, root)
	}
	failed := 0
	for _, dir := range moons {
		m, issues := moon.Check(dir)
		if len(issues) == 0 {
			fmt.Fprintf(a.Stdout, "ok    %s (moon %s)\n", dir, m.Name)
		} else {
			failed++
			fmt.Fprintln(a.Stdout, i18n.Sprintf("FAIL  %s (%d error(s))", dir, len(issues)))
		}
		for _, is := range issues {
			fmt.Fprintln(a.Stdout, "  "+is.String())
		}
	}
	for _, dir := range dirs {
		p, rep, err := manifest.Load(dir)
		if err != nil && !errors.Is(err, manifest.ErrInvalid) {
			return err
		}
		if rep.OK() {
			fmt.Fprintf(a.Stdout, "ok    %s (%s@%s)\n", dir, p.Name, p.Version)
		} else {
			failed++
			fmt.Fprintln(a.Stdout, i18n.Sprintf("FAIL  %s (%d error(s))", dir, rep.Errors()))
		}
		for _, is := range rep.Issues {
			fmt.Fprintln(a.Stdout, "  "+is.String())
		}
	}
	if failed > 0 {
		return i18n.Errorf("%d of %d pack(s) and moon(s) invalid", failed, len(dirs)+len(moons))
	}
	return nil
}

type planFlags struct {
	agents string
	only   string
	scope  string
	dryRun bool
	yes    bool
	// lockTimeout is --lock-timeout as typed; nil = not given.
	lockTimeout *string
}

// parseInterspersed accepts flags before or after the positional argument.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrUsage, err)
		}
		if fs.NArg() == 0 {
			return pos, nil
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func newPlanFlagSet(name string, pf *planFlags, withOnly bool) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&pf.agents, "agent", "", "comma-separated target agents")
	if withOnly {
		fs.StringVar(&pf.only, "only", "", "comma-separated modules")
	}
	fs.StringVar(&pf.scope, "scope", "user", "user or project")
	fs.BoolVar(&pf.dryRun, "dry-run", false, "only show the plan")
	fs.BoolVar(&pf.yes, "yes", false, "apply without asking")
	lockTimeoutFlag(fs, pf)
	return fs
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (a *App) install(args []string) error {
	var pf planFlags
	pos, err := parseInterspersed(newPlanFlagSet("install", &pf, true), args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return i18n.Errorf("%w: use `station install <pack-path> [flags]`", ErrUsage)
	}
	scope, err := adapter.ParseScope(pf.scope)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUsage, err)
	}
	var modules []manifest.Module
	for _, m := range splitList(pf.only) {
		mod, err := manifest.ParseModule(m)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrUsage, err)
		}
		modules = append(modules, mod)
	}
	agents, err := a.resolveAgents(splitList(pf.agents))
	if err != nil {
		return err
	}

	// Cache first, then scope; both are kept until the lock is saved.
	lk, err := a.newLocks(pf)
	if err != nil {
		return err
	}
	defer lk.release()
	dir, origin, err := a.resolvePack(pos[0], lk)
	if err != nil {
		return err
	}
	pack, rep, err := manifest.Load(dir)
	if err != nil {
		if rep != nil {
			for _, is := range rep.Issues {
				fmt.Fprintln(a.Stderr, "  "+is.String())
			}
		}
		return i18n.Errorf("can't install %s: %w", pos[0], err)
	}

	if err := lk.lockScope(installer.LockPath(scope, a.Env)); err != nil {
		return err
	}
	plan, err := installer.PlanInstall(installer.InstallRequest{
		Pack: pack, Agents: agents, Modules: modules, Scope: scope, Env: a.Env, Origin: origin,
	})
	if err != nil {
		return err
	}
	if pf.dryRun {
		lk.release() // the checkout has been read and nothing will be applied
	}
	_, err = a.confirmAndApply(plan, pf)
	return err
}

func (a *App) uninstall(args []string) error {
	var pf planFlags
	pos, err := parseInterspersed(newPlanFlagSet("uninstall", &pf, false), args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return i18n.Errorf("%w: use `station uninstall <pack-name> [flags]`", ErrUsage)
	}
	scope, err := adapter.ParseScope(pf.scope)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUsage, err)
	}
	agents := splitList(pf.agents)
	for _, id := range agents {
		if _, err := adapter.Get(id); err != nil {
			return fmt.Errorf("%w: %v", ErrUsage, err)
		}
	}
	lk, err := a.newLocks(pf)
	if err != nil {
		return err
	}
	defer lk.release()
	if err := lk.lockScope(installer.LockPath(scope, a.Env)); err != nil {
		return err
	}
	plan, err := installer.PlanUninstall(pos[0], agents, scope, a.Env)
	if err != nil {
		return err
	}
	_, err = a.confirmAndApply(plan, pf)
	return err
}

func (a *App) resolveAgents(ids []string) ([]adapter.Adapter, error) {
	if len(ids) > 0 {
		var out []adapter.Adapter
		for _, id := range ids {
			ad, err := adapter.Get(id)
			if err != nil {
				return nil, fmt.Errorf("%w: %v", ErrUsage, err)
			}
			out = append(out, ad)
		}
		return out, nil
	}
	var out []adapter.Adapter
	for _, ad := range adapter.All() {
		if ad.Detect(a.Env).Installed {
			out = append(out, ad)
		}
	}
	if len(out) == 0 {
		return nil, i18n.New("no agent detected; use --agent (see `station doctor`)")
	}
	return out, nil
}

// confirmAndApply shows the plan, asks and applies it. It says whether it was applied.
func (a *App) confirmAndApply(plan *installer.Plan, pf planFlags) (bool, error) {
	printPlan(a.Stdout, plan)
	if len(plan.Conflicts) > 0 {
		return false, installer.ErrConflicts
	}
	if pf.dryRun {
		fmt.Fprintln(a.Stdout, "\n"+i18n.T("--dry-run: nothing was changed."))
		return false, nil
	}
	if plan.Changes() == 0 && plan.Kind == installer.KindInstall {
		// Still update the lock (e.g. identical files that atlana now owns).
		if err := a.apply(plan); err != nil {
			return false, err
		}
		fmt.Fprintln(a.Stdout, "\n"+i18n.T("Everything is already up to date."))
		printExports(a.Stdout, plan)
		return true, nil
	}
	if !pf.yes {
		if !a.Interactive {
			return false, i18n.Errorf("%w: no interactive terminal; review the plan and run again with --yes (or use --dry-run)", ErrUsage)
		}
		fmt.Fprint(a.Stdout, "\n"+i18n.T("Apply? [y/N] "))
		line, _ := bufio.NewReader(a.Stdin).ReadString('\n')
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "y", "yes", "s", "sim":
		default:
			fmt.Fprintln(a.Stdout, i18n.T("Cancelled; nothing was changed."))
			return false, nil
		}
	}
	if err := a.apply(plan); err != nil {
		return false, err
	}
	if plan.Kind == installer.KindRepair {
		fmt.Fprintln(a.Stdout, "\n"+i18n.Sprintf("Repaired. Lock: %s", plan.LockPath))
	} else {
		fmt.Fprintln(a.Stdout, "\n"+i18n.Sprintf("Done. Lock: %s", plan.LockPath))
	}
	printExports(a.Stdout, plan)
	a.tipIgnore(plan)
	return true, nil
}

// tipIgnore says what to keep out of Git in a project, until .gitignore has it.
func (a *App) tipIgnore(plan *installer.Plan) {
	const pattern = ".atlana.lock.*" // the process lock, the backup and the pending file
	dir := filepath.Dir(plan.LockPath)
	if _, err := os.Stat(filepath.Join(dir, ".git")); plan.Scope != adapter.ScopeProject || err != nil {
		return
	}
	if raw, _ := os.ReadFile(filepath.Join(dir, ".gitignore")); !strings.Contains(string(raw), ".atlana.lock.") {
		fmt.Fprintln(a.Stdout, i18n.Sprintf("tip: add these to .gitignore; they are local state: %s", pattern))
	}
}

func (a *App) apply(plan *installer.Plan) error {
	return a.interrupts.work(func(ctx context.Context) error {
		return installer.ApplyContext(ctx, plan, a.Now(), a.interrupts.commit)
	})
}

// printExports says where skills went for export-only agents (e.g. Grok Bot).
func printExports(w io.Writer, p *installer.Plan) {
	if p.Kind != installer.KindInstall {
		return
	}
	for _, t := range p.Targets {
		ad, err := adapter.Get(t.Agent)
		if err != nil || !adapter.IsExporter(ad) {
			continue
		}
		fmt.Fprintln(w, i18n.Sprintf("%s: skills exported to %s; upload each folder in %s.", t.Agent, t.Root, ad.Name()))
	}
}

func printPlan(w io.Writer, p *installer.Plan) {
	ver := ""
	if p.PackVersion != "" {
		ver = "@" + p.PackVersion
	}
	switch p.Kind {
	case installer.KindRepair:
		fmt.Fprintln(w, i18n.Sprintf("Plan: repair (scope %s)", p.Scope))
	case installer.KindUninstall:
		fmt.Fprintln(w, i18n.Sprintf("Plan: uninstall %s%s (scope %s)", p.PackName, ver, p.Scope))
	default:
		fmt.Fprintln(w, i18n.Sprintf("Plan: install %s%s (scope %s)", p.PackName, ver, p.Scope))
	}
	counts := map[installer.Op]int{}
	for _, act := range p.Actions {
		counts[act.Op]++
		target := act.Path
		if act.Key != "" {
			target += " → " + act.Key
		}
		fmt.Fprintf(w, "  %-9s [%s/%s] %s\n", act.Op.Label(), act.Agent, act.Module, target)
	}
	for _, n := range p.Notes {
		fmt.Fprintln(w, "  "+i18n.T("note:"), n)
	}
	for _, c := range append(p.Conflicts, p.Kept...) {
		fmt.Fprintln(w, "  "+i18n.T("CONFLICT:"), c)
	}
	var parts []string
	for _, op := range []installer.Op{installer.OpCreate, installer.OpUpdate, installer.OpRemove, installer.OpUnchanged} {
		if counts[op] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", counts[op], op.Label()))
		}
	}
	if len(parts) == 0 {
		parts = []string{i18n.T("no changes")}
	}
	fmt.Fprintln(w, i18n.Sprintf("Summary: %s · lock: %s", strings.Join(parts, ", "), p.LockPath))
}

func (a *App) status() error {
	for _, w := range installer.Warnings(a.Env) {
		fmt.Fprintln(a.Stderr, w)
	}
	entries, err := installer.Status(a.Env)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		fmt.Fprintln(a.Stdout, i18n.T("Nothing installed by station."))
		return nil
	}
	tw := tabwriter.NewWriter(a.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, i18n.T("PACK\tVERSION\tAGENT\tMODULE\tSCOPE\tITEMS\tSTATE"))
	for _, e := range entries {
		counts := map[installer.FileState]int{}
		for _, s := range e.States {
			counts[s]++
		}
		state := "ok"
		var bad []string
		for _, s := range []installer.FileState{installer.StateModified, installer.StateMissing} {
			if counts[s] > 0 {
				bad = append(bad, fmt.Sprintf("%d %s", counts[s], i18n.T(string(s))))
			}
		}
		if len(bad) > 0 {
			sort.Strings(bad)
			state = strings.Join(bad, ", ")
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%d\t%s\n", e.Entry.Pack, e.Entry.Version, e.Entry.Agent, e.Entry.Module, e.Scope, len(e.Entry.Files)+len(e.Entry.Keys), state)
	}
	return tw.Flush()
}

// IsTerminal reports, without dependencies, whether f is a terminal.
func IsTerminal(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

// hook dispatch: reads the agent's payload on stdin and runs the installed hooks.
// It returns the exit code directly (2 = deny), skipping the usual error handling.
func (a *App) hook(args []string) int {
	if len(args) == 0 || args[0] != "dispatch" {
		fmt.Fprintln(a.Stderr, i18n.T("usage: station hook dispatch --agent <id> --event <event> --dir <directory>"))
		return 2
	}
	fs := flag.NewFlagSet("hook dispatch", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	agent := fs.String("agent", "", "calling agent")
	event := fs.String("event", "", "canonical event (pre_tool…)")
	dir := fs.String("dir", "", "directory of the installed hooks")
	pack := fs.String("pack", "", "only this pack's hooks (agents with one plugin per pack)")
	if err := fs.Parse(args[1:]); err != nil || *agent == "" || *event == "" || *dir == "" {
		fmt.Fprintln(a.Stderr, i18n.T("usage: station hook dispatch --agent <id> --event <event> --dir <directory>"))
		return 2
	}
	ad, err := adapter.Get(*agent)
	if err != nil {
		fmt.Fprintln(a.Stderr, "station hook:", err)
		return 0 // never block the agent because of our own error
	}
	ha, ok := ad.(interface{ ToolCategory(string) string })
	if !ok || !ad.Supports(manifest.ModuleHooks) {
		fmt.Fprintln(a.Stderr, "station hook:", i18n.Sprintf("the agent has no hooks: %s", *agent))
		return 0
	}
	payload := map[string]any{}
	raw, err := io.ReadAll(a.Stdin)
	if err == nil && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &payload); err != nil {
			fmt.Fprintln(a.Stderr, "station hook:", i18n.Sprintf("invalid payload: %v", err))
		}
	}
	ev := hookrun.Normalize(*agent, *event, payload, ha.ToolCategory)
	ev.Raw = raw
	var packs []string
	if *pack != "" {
		packs = []string{*pack}
	}
	if *agent == "antigravity" {
		// Antigravity reads the decision as JSON on stdout, not the exit code.
		var reason bytes.Buffer
		code := hookrun.Dispatch(*dir, ev, io.MultiWriter(a.Stderr, &reason), packs...)
		fmt.Fprintln(a.Stdout, string(adapter.AntigravityReply(*event, code, reason.String())))
		return 0
	}
	return hookrun.Dispatch(*dir, ev, a.Stderr, packs...)
}

// resolvePack returns the pack's local directory and the source for the lock ("" = local).
// Order: github:… source, local path, registry name. A fetched repo stays locked in lk.
func (a *App) resolvePack(ref string, lk *locks) (string, string, error) {
	if source.IsOrigin(ref) {
		o, err := source.Parse(ref)
		if err != nil {
			return "", "", fmt.Errorf("%w: %v", ErrUsage, err)
		}
		return a.fetch(o, lk)
	}
	dir := ref
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(a.Env.WorkDir, dir)
	}
	if st, err := os.Stat(dir); err == nil && st.IsDir() {
		return dir, "", nil
	}
	reg, err := registry.Load(a.registryPath())
	if err != nil {
		return "", "", err
	}
	o, ok, err := reg.Resolve(ref)
	if err != nil {
		return "", "", fmt.Errorf("%w: %v", ErrUsage, err)
	}
	if !ok {
		if !strings.Contains(ref, "//") {
			return a.resolveConstellation(ref, lk)
		}
		return "", "", i18n.Errorf("%q is not a directory, a github: source or a registry name (see `station registry list`)", ref)
	}
	return a.fetch(o, lk)
}

func (a *App) fetch(o source.Origin, lk *locks) (string, string, error) {
	fmt.Fprintln(a.Stdout, i18n.Sprintf("Fetching %s…", o))
	res, err := a.lockedFetch(lk)(o)
	if err != nil {
		return "", "", err
	}
	fmt.Fprintln(a.Stdout, i18n.Sprintf("Source: %s @ %s", o, res.Commit[:12])+"\n")
	return res.Dir, res.Pinned(o), nil
}

func (a *App) fetcher() source.Fetcher {
	if a.Fetcher != nil {
		f := *a.Fetcher
		f.Log = a.Stderr
		return f
	}
	cache := ""
	if a.Env.Getenv != nil {
		cache = a.Env.Getenv("XDG_CACHE_HOME")
	}
	if cache == "" {
		cache = filepath.Join(a.Env.Home, ".cache")
	}
	f := source.Fetcher{CacheDir: filepath.Join(cache, "atlana", "sources"), Log: a.Stderr}
	if a.Env.LookPath != nil {
		if _, err := a.Env.LookPath("gh"); err == nil {
			f.UseGH = true
		}
	}
	return f
}

func (a *App) registryPath() string {
	xdg := ""
	if a.Env.Getenv != nil {
		xdg = a.Env.Getenv("XDG_CONFIG_HOME")
	}
	return registry.Path(a.Env.Home, xdg)
}

func (a *App) registry(args []string) error {
	use := i18n.T("use `station registry list [--all] [--json] | add <name> <source> [--private] [--path <dir>] | remove <name>`")
	if len(args) == 0 {
		return fmt.Errorf("%w: %s", ErrUsage, use)
	}
	path := a.registryPath()
	reg, err := registry.Load(path)
	if err != nil {
		return err
	}
	switch args[0] {
	case "list":
		fs := flag.NewFlagSet("registry list", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		all := fs.Bool("all", false, "also show private projects you can't access")
		asJSON := fs.Bool("json", false, "print JSON")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 {
			return fmt.Errorf("%w: %s", ErrUsage, use)
		}
		type row struct {
			Name       string `json:"name"`
			Origin     string `json:"origin"`
			Visibility string `json:"visibility"`
			Access     string `json:"access"`
			Path       string `json:"path"`
		}
		rows := []row{}
		f := a.fetcher()
		hidden := 0
		for _, p := range reg.Projects {
			access := "-"
			if p.Visibility == "private" {
				o, _ := source.Parse(p.Origin)
				if err := f.Access(o); err != nil {
					if !*all {
						hidden++
						continue
					}
					access = "none"
				} else {
					access = "ok"
				}
			}
			rows = append(rows, row{p.Name, p.Origin, p.Visibility, access, p.Path})
		}
		if *asJSON {
			enc := json.NewEncoder(a.Stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(rows)
		}
		if len(reg.Projects) == 0 {
			fmt.Fprintln(a.Stdout, i18n.Sprintf("Empty registry (%s). Add one with `station registry add <name> github:owner/repo`.", path))
			return nil
		}
		tw := tabwriter.NewWriter(a.Stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, i18n.T("NAME\tSOURCE\tVISIBILITY\tACCESS\tPATH"))
		for _, r := range rows {
			access, p := r.Access, r.Path
			if access == "none" {
				access = i18n.T("no access")
			}
			if p == "" {
				p = "-"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", r.Name, r.Origin, r.Visibility, access, p)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		if hidden > 0 {
			fmt.Fprintln(a.Stdout, "\n"+i18n.Sprintf("%d private project(s) hidden: no access with your gh/SSH (see them with --all).", hidden))
		}
		return nil
	case "add":
		fs := flag.NewFlagSet("registry add", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		private := fs.Bool("private", false, "private repo (listed only with access)")
		local := fs.String("path", "", "local clone of the repo")
		pos, err := parseInterspersed(fs, args[1:])
		if err != nil || len(pos) != 2 {
			return fmt.Errorf("%w: %s", ErrUsage, use)
		}
		vis := "public"
		if *private {
			vis = "private"
		}
		dir := ""
		if *local != "" {
			if dir, err = a.repoPath(*local, pos[1]); err != nil {
				return err
			}
		}
		if err := reg.Add(registry.Project{Name: pos[0], Origin: pos[1], Visibility: vis, Path: dir}); err != nil {
			if hint := githubShort(pos[1]); hint != "" {
				return fmt.Errorf("%w: %v\n%s", ErrUsage, err, i18n.Sprintf("did you mean %s?", hint))
			}
			return fmt.Errorf("%w: %v", ErrUsage, err)
		}
		if err := reg.Save(path); err != nil {
			return err
		}
		fmt.Fprintln(a.Stdout, i18n.Sprintf("%s → %s (%s) saved to %s", pos[0], pos[1], vis, path))
		if dir != "" {
			fmt.Fprintln(a.Stdout, i18n.Sprintf("local clone: %s", dir))
		}
		return nil
	case "remove":
		if len(args) != 2 {
			return fmt.Errorf("%w: %s", ErrUsage, use)
		}
		if !reg.Remove(args[1]) {
			return i18n.Errorf("%q is not in the registry", args[1])
		}
		if err := reg.Save(path); err != nil {
			return err
		}
		fmt.Fprintln(a.Stdout, i18n.Sprintf("%s removed from the registry", args[1]))
		return nil
	}
	return fmt.Errorf("%w: %s", ErrUsage, use)
}

// ErrFindings means the scan found something (exit 1).
var ErrFindings = i18n.Sentinel("the scan found content that can't be made public")

func (a *App) scan(args []string) error {
	fs := flag.NewFlagSet("scan", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	show := fs.Bool("show", false, "show the name found (don't use in public CI: the log is public)")
	pos, err := parseInterspersed(fs, args)
	if err != nil || len(pos) > 1 {
		return i18n.Errorf("%w: use `station scan [path] [--show]`", ErrUsage)
	}
	root := a.Env.WorkDir
	if len(pos) == 1 {
		root = pos[0]
		if !filepath.IsAbs(root) {
			root = filepath.Join(a.Env.WorkDir, root)
		}
	}
	names, err := scan.LoadNames(filepath.Dir(a.registryPath()), a.Env.Getenv)
	if err != nil {
		return err
	}
	if len(names) == 0 {
		fmt.Fprintln(a.Stdout, i18n.Sprintf("warning: no private names configured (%s or %s); only private packs are checked.",
			filepath.Join(filepath.Dir(a.registryPath()), scan.NamesFile), scan.EnvVar))
	}
	found, err := scan.Scan(root, names)
	if err != nil {
		return err
	}
	for _, f := range found {
		switch {
		case f.Kind == scan.KindPrivatePack:
			fmt.Fprintln(a.Stdout, i18n.Sprintf("%s: pack with visibility: private in a repo that will be public", f.File))
		case *show:
			fmt.Fprintln(a.Stdout, i18n.Sprintf("%s:%d: private name %q", f.File, f.Line, f.Name))
		default:
			fmt.Fprintln(a.Stdout, i18n.Sprintf("%s:%d: private name #%d from the list", f.File, f.Line, f.Index+1))
		}
	}
	if len(found) > 0 {
		return i18n.Errorf("%w (%d finding(s))", ErrFindings, len(found))
	}
	fmt.Fprintln(a.Stdout, i18n.Sprintf("ok: nothing private in %s (%d name(s) checked)", root, len(names)))
	return nil
}

func (a *App) build(args []string) error {
	use := i18n.T("use `station build <pack> --target claude-plugin,cursor-plugin [--out dist] [--only skills,hooks]`")
	fs := flag.NewFlagSet("build", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	targets := fs.String("target", "", "comma-separated targets")
	out := fs.String("out", "dist", "output directory")
	only := fs.String("only", "", "modules; hooks are included only when listed here")
	pos, err := parseInterspersed(fs, args)
	if err != nil || len(pos) != 1 || *targets == "" {
		return fmt.Errorf("%w: %s", ErrUsage, use)
	}
	var ts []build.Target
	for _, s := range splitList(*targets) {
		t, err := build.ParseTarget(s)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrUsage, err)
		}
		ts = append(ts, t)
	}
	var modules []manifest.Module
	for _, m := range splitList(*only) {
		mod, err := manifest.ParseModule(m)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrUsage, err)
		}
		modules = append(modules, mod)
	}
	lk, err := a.newLocks(planFlags{})
	if err != nil {
		return err
	}
	defer lk.release()
	dir, _, err := a.resolvePack(pos[0], lk)
	if err != nil {
		return err
	}
	pack, rep, err := manifest.Load(dir)
	if err != nil {
		if rep != nil {
			for _, is := range rep.Issues {
				fmt.Fprintln(a.Stderr, "  "+is.String())
			}
		}
		return i18n.Errorf("can't build %s: %w", pos[0], err)
	}
	outDir := *out
	if !filepath.IsAbs(outDir) {
		outDir = filepath.Join(a.Env.WorkDir, outDir)
	}
	for _, t := range ts {
		res, err := build.Build(pack, t, modules)
		if err != nil {
			return fmt.Errorf("%s: %w", t, err)
		}
		dst, err := build.Write(res, outDir, currentVersion())
		if err != nil {
			return fmt.Errorf("%s: %w", t, err)
		}
		fmt.Fprintln(a.Stdout, i18n.Sprintf("%s: %d file(s) in %s", t, len(res.Files), dst))
		for _, n := range res.Notes {
			fmt.Fprintln(a.Stdout, "  "+i18n.T("note:"), n)
		}
	}
	return nil
}
