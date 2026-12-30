package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/atlana-ai-hq/atlana-station/internal/adapter"
	"github.com/atlana-ai-hq/atlana-station/internal/i18n"
	"github.com/atlana-ai-hq/atlana-station/internal/installer"
	"github.com/atlana-ai-hq/atlana-station/internal/manifest"
	"github.com/atlana-ai-hq/atlana-station/internal/source"
)

// errKept ends a repair that left conflicts alone (exit 3).
type errKept struct{ n int }

func (e errKept) Error() string {
	return i18n.Sprintf("%d conflict(s) were kept as they are; resolve them by hand and run `station repair` again", e.n)
}

// repair finishes an interrupted change, or replaces a corrupt lockfile.
func (a *App) repair(args []string) error {
	var pf planFlags
	fs := flag.NewFlagSet("repair", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&pf.scope, "scope", "user", "user or project")
	fs.BoolVar(&pf.dryRun, "dry-run", false, "only show the plan")
	fs.BoolVar(&pf.yes, "yes", false, "apply without asking")
	lockTimeoutFlag(fs, &pf)
	if pos, err := parseInterspersed(fs, args); err != nil {
		return err
	} else if len(pos) > 0 {
		return i18n.Errorf("%w: use `station repair [--scope user|project] [--dry-run] [--yes]`", ErrUsage)
	}
	scope, err := adapter.ParseScope(pf.scope)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUsage, err)
	}
	lk, err := a.newLocks(pf)
	if err != nil {
		return err
	}
	defer lk.release()
	lockPath := installer.LockPath(scope, a.Env)
	req := installer.RepairRequest{Scope: scope, Env: a.Env, Now: a.Now()}
	plan, err := a.planRepair(lk, req)
	if err != nil {
		return err
	}
	if len(plan.Needs) > 0 {
		// The temp files aren't enough. A pack can be in the source cache, whose
		// lock comes first, so let go of the scope and plan again with the packs.
		lk.release()
		req.Packs = map[string]*manifest.Pack{}
		for _, src := range plan.Needs {
			if req.Packs[src], err = a.lockedPack(src, lk); errors.Is(err, errInterrupted) {
				return err
			} else if err != nil {
				fmt.Fprintln(a.Stderr, "station:", err)
			}
		}
		if plan, err = a.planRepair(lk, req); err != nil {
			return err
		}
	}
	if pf.dryRun {
		lk.release()
	}
	if !plan.NeedsRepair() {
		fmt.Fprintln(a.Stdout, i18n.Sprintf("nothing to repair in %s", lockPath))
		return nil
	}
	applied, err := a.confirmAndApply(plan, pf)
	switch {
	case err != nil:
		return err
	case !applied && !pf.dryRun:
		return nil
	case len(plan.Kept) > 0:
		return errKept{len(plan.Kept)}
	case len(plan.Unapplied) > 0:
		return i18n.Errorf("%d item(s) couldn't be applied; install the pack again", len(plan.Unapplied))
	}
	return nil
}

func (a *App) planRepair(lk *locks, req installer.RepairRequest) (*installer.Plan, error) {
	if err := lk.lockScope(installer.LockPath(req.Scope, a.Env)); err != nil {
		return nil, err
	}
	return installer.PlanRepair(req)
}

// lockedPack loads the pack a lockfile entry came from.
func (a *App) lockedPack(src string, lk *locks) (*manifest.Pack, error) {
	dir := src
	if source.IsOrigin(src) {
		o, err := source.Parse(src)
		if err != nil {
			return nil, err
		}
		if dir, _, err = a.fetch(o, lk); err != nil {
			return nil, err
		}
	}
	pack, _, err := manifest.Load(dir)
	return pack, err
}
