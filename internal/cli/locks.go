package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"time"

	"github.com/atlana-ai-hq/atlana-station/internal/constellations"
	"github.com/atlana-ai-hq/atlana-station/internal/flock"
	"github.com/atlana-ai-hq/atlana-station/internal/i18n"
	"github.com/atlana-ai-hq/atlana-station/internal/lockfile"
	"github.com/atlana-ai-hq/atlana-station/internal/source"
)

// defaultLockTimeout is how long a run nobody is watching waits for a lock.
const defaultLockTimeout = 60 * time.Second

// errLockOrder is a bug in the caller: two processes locking in opposite
// orders would wait for each other forever.
var errLockOrder = errors.New("internal error: the cache lock must be taken before the scope lock")

// locks are the locks one command holds (ADR 0025): at most one repo of the
// source cache and then one scope, always in that order.
type locks struct {
	app     *App
	dryRun  bool // takes no scope lock, only the cache lock of what it fetches
	timeout time.Duration
	cache   *flock.Lock
	scope   *flock.Lock
}

// lockRepo locks o's checkout in the cache, letting go of the previous repo:
// holding two could deadlock with a process that wants them the other way round.
func (l *locks) lockRepo(f source.Fetcher, o source.Origin) error {
	if l.scope != nil {
		return errLockOrder
	}
	l.releaseRepo()
	if f.CacheDir == "" {
		return nil
	}
	var err error
	l.cache, err = flock.Acquire(f.LockPath(o), l.options(o.RepoID()))
	return err
}

// lockScope locks the scope whose atlana.lock is at lockPath.
func (l *locks) lockScope(lockPath string) error {
	if l.dryRun {
		return nil
	}
	var err error
	l.scope, err = flock.Acquire(lockfile.GuardPath(lockPath), l.options(lockPath))
	return err
}

func (l *locks) options(what string) flock.Options {
	return flock.Options{What: what, Timeout: l.timeout, Log: l.app.Stderr}
}

func (l *locks) releaseRepo() {
	l.cache.Release()
	l.cache = nil
}

// release lets go of everything, the scope first.
func (l *locks) release() {
	l.scope.Release()
	l.scope = nil
	l.releaseRepo()
}

// lockedFetch fetches under the repo's cache lock, which lk keeps.
func (a *App) lockedFetch(lk *locks) constellations.Fetch {
	f := a.fetcher()
	return func(o source.Origin) (source.Result, error) {
		if err := lk.lockRepo(f, o); err != nil {
			return source.Result{}, err
		}
		var res source.Result
		err := a.interrupts.work(func(ctx context.Context) (err error) {
			f.Context = ctx
			res, err = f.Fetch(o)
			return err
		})
		return res, err
	}
}

// newLocks prepares the locks of a command; nothing is locked yet.
func (a *App) newLocks(pf planFlags) (*locks, error) {
	d := defaultLockTimeout
	if a.Interactive && !pf.yes {
		d = flock.Forever
	}
	if pf.lockTimeout != nil {
		var err error
		if d, err = parseLockTimeout(*pf.lockTimeout); err != nil {
			return nil, err
		}
	}
	return &locks{app: a, dryRun: pf.dryRun, timeout: d}, nil
}

// lockTimeoutFlag adds --lock-timeout; the value is checked in newLocks, so
// the flag package doesn't wrap the message.
func lockTimeoutFlag(fs *flag.FlagSet, pf *planFlags) {
	fs.Func("lock-timeout", "how long to wait for another station process", func(s string) error {
		pf.lockTimeout = &s
		return nil
	})
}

func parseLockTimeout(s string) (time.Duration, error) {
	if s == "none" {
		return flock.Forever, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("%w: %s", ErrUsage, i18n.Sprintf("invalid --lock-timeout %q: use a duration like 30s, 0 or \"none\"", s))
	}
	return d, nil
}
