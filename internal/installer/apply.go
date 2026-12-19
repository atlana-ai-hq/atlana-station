package installer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/atlana-ai-hq/atlana-station/internal/durable"
	"github.com/atlana-ai-hq/atlana-station/internal/lockfile"
	"github.com/atlana-ai-hq/atlana-station/internal/manifest"
)

// Apply runs the plan and updates the lockfile. It refuses plans with conflicts,
// and writes nothing if the lockfile, a destination or the pack changed since the plan.
func Apply(plan *Plan, now time.Time) error {
	return ApplyContext(context.Background(), plan, now, nil)
}

// ApplyContext is Apply in two phases (ADR 0025). Prepare writes all the new
// content to temp files; an error or the end of ctx there undoes everything.
// Then commit is called, if not nil: after it returns nil, ctx no longer
// matters and the temp files are moved into place. A run that dies on the way
// leaves a pending file, with which PlanRepair finishes the change.
func ApplyContext(ctx context.Context, plan *Plan, now time.Time, commit func() error) error {
	if len(plan.Conflicts) > 0 {
		return ErrConflicts
	}
	t := &transaction{plan: plan, prefix: lockfile.TempPrefix(plan.LockPath), dirty: map[string]bool{}}
	if plan.Kind == KindRepair {
		if plan.repair == nil {
			return nil
		}
		if err := t.checkRepair(); err != nil {
			return err
		}
		t.lock = plan.repair.lock
		t.configs = mergedConfigs(plan, func(path string) bool { return plan.repair.created[path] })
	} else {
		lock, base, err := loadForChange(plan.LockPath, plan.Scope)
		if err != nil {
			return err
		}
		// The same bytes also mean the same owners as in the plan.
		if base != plan.LockBase {
			return ErrStaleLock
		}
		t.configs = mergedConfigs(plan, lock.WasCreated)
		nextLock(plan, lock, t.configs, now)
		t.lock = lock
	}
	if err := checkFresh(plan); err != nil {
		return err
	}
	if plan.Changes() == 0 && plan.Kind != KindRepair {
		// Only the lockfile changes, in a single rename: nothing can be left halfway.
		if err := ctx.Err(); err != nil {
			return err
		}
		if commit != nil {
			if err := commit(); err != nil {
				return err
			}
		}
		return t.lock.Save(plan.LockPath)
	}
	err := t.prepare(ctx, now)
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		err = t.recheck()
	}
	if err == nil && commit != nil {
		err = commit()
	}
	if err == nil {
		err = t.commit()
	}
	if err == nil {
		return nil
	}
	if !t.committed {
		if aerr := t.abort(); aerr == nil {
			return err
		} else {
			err = errors.Join(err, aerr)
		}
	}
	if hasPending(plan.LockPath) {
		return fmt.Errorf("%w\n%w", err, pendingChange(plan.LockPath, plan.Scope))
	}
	return err
}

// recheck runs right before the commit: staging takes a while, and what someone
// changed meanwhile must not be overwritten.
func (t *transaction) recheck() error {
	if t.plan.Kind == KindRepair {
		if err := t.checkRepair(); err != nil {
			return err
		}
	} else if _, base, err := lockfile.LoadBase(t.plan.LockPath); base != t.plan.LockBase {
		return ErrStaleLock
	} else if err != nil {
		return err
	}
	return checkDestinations(t.plan)
}

// nextLock turns lock into what it must say once the plan is applied.
func nextLock(plan *Plan, lock *lockfile.Lock, configs []configWrite, now time.Time) {
	for _, c := range configs {
		switch {
		case c.remove:
			lock.ForgetCreated(c.path)
		case c.created:
			lock.MarkCreated(c.path)
		}
	}
	// Every owner of an item records the same hash, so what one pack changes
	// never looks like a user's edit to the others.
	hashes := append(slices.Clone(plan.kept), installedHashes(plan, lock)...)
	for _, t := range plan.Targets {
		if plan.Kind == KindUninstall {
			lock.Delete(plan.PackName, t.Agent, string(t.Module))
			continue
		}
		e := lockfile.Entry{
			Pack: plan.PackName, Version: plan.PackVersion, Source: plan.Source,
			Agent: t.Agent, Module: string(t.Module), Root: t.Root,
			InstalledAt: now.UTC().Format(time.RFC3339),
		}
		for _, a := range plan.Actions {
			if a.Agent != t.Agent || a.Module != t.Module || a.Op == OpRemove {
				continue
			}
			if a.Key != "" {
				e.Keys = append(e.Keys, lockfile.Key{Path: a.Path, Name: a.Key, SHA256: a.SHA256})
			} else {
				e.Files = append(e.Files, lockfile.File{Path: a.Path, SHA256: a.SHA256})
			}
		}
		if len(e.Files) == 0 && len(e.Keys) == 0 {
			lock.Delete(plan.PackName, t.Agent, string(t.Module))
		} else {
			lock.Put(e)
		}
	}
	for _, h := range hashes {
		lock.SetHash(h.path, h.key, h.sum)
	}
}

// configWrite is a config edited by merge, written once with all its items.
type configWrite struct {
	path    string
	base    string // hash of the file on disk, "" if there's none
	content []byte
	created bool // atlana creates the file
	remove  bool // atlana created it and nothing is left in it
}

// mergedConfigs lists the configs the plan changes, in the order of the plan.
func mergedConfigs(plan *Plan, wasCreated func(string) bool) []configWrite {
	var out []configWrite
	for _, a := range plan.Actions {
		if a.Key == "" || a.Op == OpUnchanged {
			continue
		}
		i := slices.IndexFunc(out, func(c configWrite) bool { return c.path == a.Path })
		if i < 0 {
			i = len(out)
			out = append(out, configWrite{path: a.Path, base: a.Base})
		}
		if a.Base == "" && a.Op != OpRemove {
			out[i].created = true
		}
	}
	for i := range out {
		c := &out[i]
		// A file's last action has the most complete content (openConfig chains them).
		for _, a := range plan.Actions {
			if a.Key != "" && a.Path == c.path {
				c.content = a.Content
			}
		}
		c.remove = (c.created || wasCreated(c.path)) && emptyConfig(c.path, c.content)
	}
	return out
}

// move is a temp file that the commit renames to dst.
type move struct{ tmp, dst string }

// transaction applies one plan.
type transaction struct {
	plan    *Plan
	lock    *lockfile.Lock // what atlana.lock will say
	configs []configWrite
	prefix  string // of this scope's temp files

	target    string // the new lockfile, kept until the end for a repair
	pending   bool   // this transaction wrote the pending file
	files     []move
	merged    []move
	temps     []string        // every temp file staged here
	made      []string        // folders created here, parents first
	dirty     map[string]bool // folders to sync at the end of the phase
	committed bool            // something is in place: there's no way back
}

// stagePrefix names the temp files for dst, so a repair finds its content.
func stagePrefix(prefix, dst string) string {
	return prefix + hashBytes([]byte(filepath.Base(dst)))[:8] + "-"
}

// prepare writes everything new to temp files, without touching any destination.
//
// The new lockfile comes first and the pending file right after it, before
// any other temp file or folder: from then on, a run that dies leaves what a
// repair needs to finish it (the pack's source is in the new lockfile) and to
// clean up after it. Dying earlier leaves only a temp file next to atlana.lock.
func (t *transaction) prepare(ctx context.Context, now time.Time) error {
	lockDir := filepath.Dir(t.plan.LockPath)
	if err := t.mkdir(lockDir); err != nil {
		return err
	}
	if t.plan.Kind != KindRepair { // a repair goes on with the pending file it found
		if err := sweep([]string{lockDir}, t.prefix); err != nil {
			return err
		}
		raw, err := t.lock.Bytes()
		if err != nil {
			return err
		}
		if t.target, err = t.stage(t.plan.LockPath, bytes.NewReader(raw), 0o600); err != nil {
			return err
		}
		if err := durable.SyncDir(lockDir); err != nil {
			return err
		}
		t.pending = true // even if save fails halfway
		if err := pendingOf(t.plan, t.configs, hashBytes(raw), now).save(t.plan.LockPath); err != nil {
			return err
		}
	}
	last := map[string]Action{} // two agents that share a folder write the file once
	for _, a := range t.plan.Actions {
		if a.Key == "" && (a.Op == OpCreate || a.Op == OpUpdate) {
			last[a.Path] = a
		}
	}
	for _, a := range inHookOrder(t.plan) {
		if a.Key != "" || a.Op != OpCreate && a.Op != OpUpdate {
			continue
		}
		a, ok := last[a.Path]
		if !ok {
			continue
		}
		delete(last, a.Path)
		if err := ctx.Err(); err != nil {
			return err
		}
		tmp, err := t.stageFile(a)
		if err != nil {
			return err
		}
		t.files = append(t.files, move{tmp, a.Path})
	}
	for _, c := range t.configs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if c.remove {
			continue
		}
		mode := fs.FileMode(0o644)
		if st, err := os.Stat(c.path); err == nil {
			mode = st.Mode().Perm()
		}
		tmp, err := t.stage(c.path, bytes.NewReader(c.content), mode)
		if err != nil {
			return err
		}
		t.merged = append(t.merged, move{tmp, c.path})
	}
	return t.sync()
}

// commit moves everything into place. The order keeps agent configs from
// pointing at hook files that aren't there: new files, configs, removals, lock.
func (t *transaction) commit() error {
	if err := lockfile.Backup(t.plan.LockPath); err != nil {
		return err
	}
	for _, m := range t.files {
		if err := t.rename(m); err != nil {
			return err
		}
	}
	if err := t.sync(); err != nil {
		return err
	}
	for _, m := range t.merged {
		if err := t.rename(m); err != nil {
			return err
		}
	}
	for _, c := range t.configs {
		if c.remove {
			if err := t.remove(c.path); err != nil {
				return err
			}
		}
	}
	if err := t.sync(); err != nil {
		return err
	}
	roots := map[string]string{}
	for _, g := range t.plan.Targets {
		roots[g.Agent+"|"+string(g.Module)] = g.Root
	}
	for _, a := range inHookOrder(t.plan) {
		if a.Key != "" || a.Op != OpRemove {
			continue
		}
		if err := t.remove(a.Path); err != nil {
			return err
		}
		t.dirty[pruneEmptyDirs(filepath.Dir(a.Path), roots[a.Agent+"|"+string(a.Module)])] = true
	}
	if err := t.sync(); err != nil {
		return err
	}
	if err := t.saveLock(); err != nil {
		return err
	}
	return t.finish()
}

func (t *transaction) saveLock() error {
	path := t.plan.LockPath
	if r := t.plan.repair; r != nil {
		raw, err := t.lock.Bytes()
		if err != nil {
			return err
		}
		if lockfile.Sum(raw) == t.plan.LockBase || t.plan.LockBase == "" && len(t.lock.Entries)+len(t.lock.Created) == 0 {
			return nil // nothing to add to what it says
		}
		if r.keepCorrupt != "" {
			t.committed = true
			if err := durable.Rename(path, r.keepCorrupt); err != nil {
				return err
			}
		}
	}
	t.committed = true
	return t.lock.Save(path)
}

// finish cleans up after a saved lockfile. The pending file goes last: until
// then, a repair can do the rest.
func (t *transaction) finish() error {
	t.committed = true
	lockDir := filepath.Dir(t.plan.LockPath)
	if r := t.plan.repair; r != nil {
		for _, dir := range r.sweepDirs {
			if err := sweep([]string{dir}, r.prefixes...); err != nil {
				return err
			}
		}
		for _, p := range r.prune {
			t.dirty[pruneEmptyDirs(p.dir, p.root)] = true
		}
	} else if err := durable.Remove(t.target); err != nil {
		return err
	}
	t.dirty[lockDir] = true
	if err := t.sync(); err != nil {
		return err
	}
	if !hasPending(t.plan.LockPath) {
		return nil
	}
	if err := durable.Remove(lockfile.PendingPath(t.plan.LockPath)); err != nil {
		return err
	}
	return durable.SyncDir(lockDir)
}

// abort undoes prepare. Like finish, it removes the pending file last.
func (t *transaction) abort() error {
	for _, tmp := range t.temps {
		if err := durable.Remove(tmp); err != nil {
			return err
		}
	}
	if t.pending {
		if err := durable.Remove(lockfile.PendingPath(t.plan.LockPath)); err != nil {
			return err
		}
		if err := durable.SyncDir(filepath.Dir(t.plan.LockPath)); err != nil {
			return err
		}
	}
	for _, dir := range slices.Backward(t.made) {
		_ = os.Remove(dir) // fails if something else is in it now
	}
	return nil
}

// stage writes the future content of dst to a temp file in its folder.
func (t *transaction) stage(dst string, r io.Reader, mode fs.FileMode) (string, error) {
	dir := filepath.Dir(dst)
	if err := t.mkdir(dir); err != nil {
		return "", err
	}
	tmp, err := durable.WriteTemp(dir, stagePrefix(t.prefix, dst), r, mode)
	if err != nil {
		return "", err
	}
	t.temps = append(t.temps, tmp)
	t.dirty[dir] = true
	return tmp, nil
}

// stageFile stages a pack file, checking its hash and keeping the executable
// bit, or the content an adapter generated.
func (t *transaction) stageFile(a Action) (string, error) {
	if a.Source == "" {
		return t.stage(a.Path, bytes.NewReader(a.Content), 0o644)
	}
	in, mode, err := openSource(a.Source, a.SHA256)
	if err != nil {
		return "", err
	}
	defer in.Close()
	tmp, err := t.stage(a.Path, in, mode)
	if err != nil {
		return "", fmt.Errorf("%s: %w", a.Source, err)
	}
	return tmp, nil
}

// mkdir creates dir and remembers what it had to create.
func (t *transaction) mkdir(dir string) error {
	var missing []string
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Stat(d); !errors.Is(err, fs.ErrNotExist) || d == filepath.Dir(d) {
			break
		}
		missing = append(missing, d)
	}
	slices.Reverse(missing)
	t.made = append(t.made, missing...)
	for _, d := range missing {
		t.dirty[filepath.Dir(d)] = true
	}
	return os.MkdirAll(dir, 0o755)
}

func (t *transaction) rename(m move) error {
	if err := durable.Rename(m.tmp, m.dst); err != nil {
		return err
	}
	t.committed = true
	t.dirty[filepath.Dir(m.dst)] = true
	return nil
}

func (t *transaction) remove(path string) error {
	if err := durable.Remove(path); err != nil {
		return err
	}
	t.committed = true
	t.dirty[filepath.Dir(path)] = true
	return nil
}

// sync syncs the folders of a phase, once each.
func (t *transaction) sync() error {
	dirs := make([]string, 0, len(t.dirty))
	for d := range t.dirty {
		dirs = append(dirs, d)
	}
	slices.Sort(dirs)
	for _, d := range dirs {
		if err := durable.SyncDir(d); err != nil {
			return err
		}
	}
	clear(t.dirty)
	return nil
}

// sweep deletes the temp files in dirs that start with one of the prefixes.
func sweep(dirs []string, prefixes ...string) error {
	for _, dir := range dirs {
		for _, prefix := range prefixes {
			temps, err := durable.Temps(dir, prefix)
			if err != nil {
				return err
			}
			for _, tmp := range temps {
				if err := durable.Remove(tmp); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// inHookOrder sorts the plan's actions so that what makes a hook run appears
// after its scripts and goes away before them: first the scripts, then the
// hook.yaml the dispatcher looks for, then the plugin some agents load.
func inHookOrder(plan *Plan) []Action {
	roots := map[string]string{}
	for _, t := range plan.Targets {
		if t.Module == manifest.ModuleHooks {
			roots[t.Agent] = t.Root
		}
	}
	rank := func(a Action) int {
		root := roots[a.Agent]
		n := 0
		switch {
		case a.Module != manifest.ModuleHooks || a.Key != "" || root == "":
		case !strings.HasPrefix(a.Path, root+string(filepath.Separator)):
			n = 2
		case filepath.Base(a.Path) == "hook.yaml":
			n = 1
		}
		if a.Op == OpRemove {
			n = -n
		}
		return n
	}
	out := slices.Clone(plan.Actions)
	slices.SortStableFunc(out, func(a, b Action) int { return rank(a) - rank(b) })
	return out
}

// openSource opens a pack file whose reader fails with ErrSourceChanged if the
// content doesn't hash to want.
func openSource(src, want string) (io.ReadCloser, fs.FileMode, error) {
	in, err := os.Open(src)
	if err != nil {
		return nil, 0, err
	}
	st, err := in.Stat()
	if err != nil {
		in.Close()
		return nil, 0, err
	}
	mode := fs.FileMode(0o644)
	if st.Mode()&0o111 != 0 {
		mode = 0o755
	}
	return &verifiedFile{verifiedReader{r: in, h: sha256.New(), want: want}, in}, mode, nil
}

type verifiedFile struct {
	verifiedReader
	io.Closer
}

// verifiedReader fails with ErrSourceChanged, instead of io.EOF, if what was
// read doesn't hash to want.
type verifiedReader struct {
	r    io.Reader
	h    hash.Hash
	want string
}

func (v *verifiedReader) Read(p []byte) (int, error) {
	n, err := v.r.Read(p)
	v.h.Write(p[:n])
	if err == io.EOF && hex.EncodeToString(v.h.Sum(nil)) != v.want {
		return n, ErrSourceChanged
	}
	return n, err
}

// pruneEmptyDirs removes empty directories from dir up to root (root itself
// stays) and returns the first one it left.
func pruneEmptyDirs(dir, root string) string {
	dir = filepath.Clean(dir)
	if root == "" {
		return dir
	}
	root = filepath.Clean(root)
	for dir != root && strings.HasPrefix(dir, root+string(filepath.Separator)) {
		if err := os.Remove(dir); err != nil && !errors.Is(err, fs.ErrNotExist) { // fails if it isn't empty
			return dir
		}
		dir = filepath.Dir(dir)
	}
	return dir
}
