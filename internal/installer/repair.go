package installer

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/atlana-ai-hq/atlana-station/internal/adapter"
	"github.com/atlana-ai-hq/atlana-station/internal/configmerge"
	"github.com/atlana-ai-hq/atlana-station/internal/durable"
	"github.com/atlana-ai-hq/atlana-station/internal/i18n"
	"github.com/atlana-ai-hq/atlana-station/internal/lockfile"
	"github.com/atlana-ai-hq/atlana-station/internal/manifest"
)

// repair is what Apply needs for a KindRepair plan besides its actions.
type repair struct {
	lock        *lockfile.Lock // what atlana.lock must say at the end
	pendingBase string         // hash of the pending file when the plan was made
	created     map[string]bool
	keepCorrupt string // where the corrupt lockfile goes, if there's no backup of it
	sweepDirs   []string
	prefixes    []string // of the temp files to sweep
	prune       []pruned
}

// pruned is a folder to remove, with its parents up to root, if it's empty.
type pruned struct{ dir, root string }

// RepairRequest describes a repair of one scope.
type RepairRequest struct {
	Scope adapter.Scope
	Env   adapter.Env
	Now   time.Time // names the copy of a corrupt lockfile
	// Packs are the packs of the plan's Needs, by lock source; nil = not available.
	Packs map[string]*manifest.Pack
}

// outcome is what a repair does with one item of the interrupted change.
type outcome int

const (
	done     outcome = iota // already as the change left it
	finish                  // the change still has to be made
	notDone                 // it can't be made: the content isn't available
	conflict                // someone else changed the item since
)

// item is one action of the pending file and what becomes of it.
type item struct {
	pendingAction
	owner  lockfile.Entry // an entry with the item; zero if unknown
	owned  bool
	result outcome
	cur    string // hash now
	source string // file with the new content
	value  configmerge.Doc
	raw    []byte // content an adapter generates again
}

func (it *item) name() string {
	if it.Key == "" {
		return it.Path
	}
	return it.Path + " → " + it.Key
}

type repairer struct {
	req     RepairRequest
	plan    *Plan
	pending *pendingFile
	prefix  string         // of the interrupted run's temp files
	prev    *lockfile.Lock // before the change
	target  *lockfile.Lock // what the change was going to leave; nil if it's lost
	items   []*item
	whole   map[string]pendingAction // each config as a whole
	packs   map[string]map[string]Action
}

// PlanRepair computes how to finish an interrupted change, or how to replace a
// corrupt lockfile. It only goes forward: content comes from the temp files the
// change left or from its pack, and nothing old is ever put back.
func PlanRepair(req RepairRequest) (*Plan, error) {
	plan := &Plan{Kind: KindRepair, Scope: req.Scope, LockPath: LockPath(req.Scope, req.Env)}
	lock, sum, lockErr := lockfile.LoadBase(plan.LockPath)
	if lockErr != nil && !errors.Is(lockErr, lockfile.ErrCorrupt) {
		return nil, lockErr
	}
	plan.LockBase = sum
	pending, pendingSum, err := loadPending(plan.LockPath, req.Scope)
	if err != nil {
		return nil, err
	}
	lockDir := filepath.Dir(plan.LockPath)
	state := &repair{
		lock: lock, pendingBase: pendingSum, created: map[string]bool{},
		sweepDirs: []string{lockDir}, prefixes: []string{lockfile.TempPrefix(plan.LockPath)},
	}
	backup, hasBackup := lockfile.LoadBackup(plan.LockPath)
	if lockErr != nil {
		if hasBackup {
			state.lock = backup
		} else {
			state.lock = &lockfile.Lock{}
			state.keepCorrupt = corruptName(plan.LockPath, req.Now)
		}
	}

	if pending == nil {
		temps, err := durable.Temps(lockDir, state.prefixes[0])
		if err != nil {
			return nil, err
		}
		if lockErr == nil && len(temps) == 0 {
			return plan, nil
		}
		if len(temps) > 0 {
			plan.Notes = append(plan.Notes, i18n.Sprintf("%d leftover temp file(s) will be removed", len(temps)))
		}
		if lockErr != nil {
			noteCorrupt(plan, state, hasBackup)
		}
		plan.repair = state
		return plan, nil
	}

	r := &repairer{
		req: req, plan: plan, pending: pending, prefix: lockfile.TempPrefix(pending.lock().Path),
		whole: map[string]pendingAction{}, packs: map[string]map[string]Action{},
	}
	before, after := sum == pending.lock().Before, sum == pending.lock().After
	switch {
	case before && lockErr == nil:
		r.prev = lock
	case hasBackup:
		r.prev = backup
	case lockErr == nil:
		r.prev = lock
	default:
		r.prev = &lockfile.Lock{}
	}
	if tmp := r.staged(pending.lock().Path, pending.lock().After); tmp != "" {
		if r.target, err = lockfile.Load(tmp); err != nil {
			return nil, err
		}
	} else if after {
		r.target = lock
	}
	if err := r.classify(); err != nil {
		return nil, err
	}
	if err := r.actions(); err != nil {
		return nil, err
	}
	switch {
	case r.target != nil && (before || after || sum == "" || lockErr != nil):
		state.lock = r.target.Clone()
		if lockErr != nil {
			plan.Notes = append(plan.Notes, i18n.Sprintf("restoring the lockfile from %s", lockfile.PendingPath(plan.LockPath)))
		}
	case lockErr != nil:
		noteCorrupt(plan, state, hasBackup)
		fallthrough
	default:
		state.lock = r.confirm(state.lock.Clone())
	}
	r.correct(state)
	for _, dir := range pending.TempDirs {
		if !slices.Contains(state.sweepDirs, dir) {
			state.sweepDirs = append(state.sweepDirs, dir)
		}
	}
	if !slices.Contains(state.prefixes, r.prefix) {
		state.prefixes = append(state.prefixes, r.prefix)
	}
	plan.repair = state
	return plan, nil
}

// NeedsRepair says whether a KindRepair plan has anything to do.
func (p *Plan) NeedsRepair() bool { return p.repair != nil }

func noteCorrupt(plan *Plan, state *repair, hasBackup bool) {
	if hasBackup {
		plan.Notes = append(plan.Notes, i18n.Sprintf("restoring the lockfile from %s", lockfile.BackupPath(plan.LockPath)))
	} else {
		plan.Notes = append(plan.Notes, i18n.Sprintf("no backup found; starting with an empty lockfile (kept %s)", state.keepCorrupt))
	}
}

// corruptName is atlana.lock.corrupt-<UTC time>, numbered if it's taken.
func corruptName(lockPath string, now time.Time) string {
	base := lockPath + ".corrupt-" + now.UTC().Format("20060102T150405Z")
	name := base
	for i := 2; ; i++ {
		if _, err := os.Lstat(name); errors.Is(err, fs.ErrNotExist) {
			return name
		}
		name = fmt.Sprintf("%s-%d", base, i)
	}
}

// checkRepair makes sure the lockfile and the pending file are the planned ones.
func (t *transaction) checkRepair() error {
	_, sum, err := lockfile.LoadBase(t.plan.LockPath)
	if err != nil && !errors.Is(err, lockfile.ErrCorrupt) {
		return err
	}
	_, pending, err := loadPending(t.plan.LockPath, t.plan.Scope)
	if err != nil {
		return err
	}
	if sum != t.plan.LockBase || pending != t.plan.repair.pendingBase {
		return ErrStaleLock
	}
	return nil
}

// staged finds the temp file that the interrupted run wrote for dst, if it has
// the whole content.
func (r *repairer) staged(dst, sum string) string {
	temps, _ := durable.Temps(filepath.Dir(dst), stagePrefix(r.prefix, dst))
	for _, tmp := range temps {
		if cur, err := hashFile(tmp); err == nil && cur == sum {
			return tmp
		}
	}
	return ""
}

// ownerOf finds an entry with the item, which says how to read its config.
func (r *repairer) ownerOf(a pendingAction) (lockfile.Entry, bool) {
	locks := []*lockfile.Lock{r.target, r.prev}
	if a.Op == OpRemove {
		slices.Reverse(locks)
	}
	for _, l := range locks {
		if l == nil {
			continue
		}
		// The pack that was changing first: it has the new content.
		for _, own := range []bool{true, false} {
			for _, e := range l.Entries {
				if _, ok := e.Hash(a.Path, a.Key); ok && (strings.HasPrefix(r.pending.Pack, e.Pack+"@") == own) {
					return e, true
				}
			}
		}
	}
	return lockfile.Entry{}, false
}

// classify compares every item with its hash before and after the change.
func (r *repairer) classify() error {
	actions := r.pending.Actions[:len(r.pending.Actions)-1]
	for _, a := range actions {
		if a.Key != "" {
			r.whole[a.Path] = pendingAction{}
		}
	}
	for _, a := range actions {
		if _, config := r.whole[a.Path]; config && a.Key == "" {
			r.whole[a.Path] = a
			continue
		}
		it := &item{pendingAction: a}
		it.owner, it.owned = r.ownerOf(a)
		r.items = append(r.items, it)
	}
	for _, it := range r.items {
		file, err := hashFile(it.Path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		it.cur = file
		if it.Key != "" {
			if file == r.whole[it.Path].After {
				it.cur = it.After
			} else if it.cur, err = r.keyHash(it); err != nil {
				it.result = conflict // nobody can tell what's in it anymore
				continue
			}
		}
		switch {
		case it.cur == it.After:
			it.result = done
			if it.After != "" && r.target == nil && !it.owned {
				it.result = conflict // no lockfile says whose it is
			}
		case it.cur != it.Before:
			it.result = conflict
		case it.Op == OpRemove || r.findContent(it):
			it.result = finish
		default:
			it.result = notDone
		}
	}
	r.hold()
	return nil
}

// hold keeps a change that can't be finished from doing harm: a hook without
// one of its files isn't wired, and nothing old goes if the new can't come.
func (r *repairer) hold() {
	broken := map[string]bool{}
	missing := false
	for _, it := range r.items {
		if it.result == notDone {
			missing = true
			broken[it.owner.Key()] = true
		}
	}
	if !missing {
		return
	}
	for _, it := range r.items {
		if it.result == finish && (it.Op == OpRemove || broken[it.owner.Key()] && it.owner.Module == string(manifest.ModuleHooks)) {
			it.result = notDone
		}
	}
}

func (r *repairer) open(it *item, raw []byte) (configmerge.Doc, error) {
	if !it.owned {
		return nil, errors.New("no owner")
	}
	kc, err := configFor(it.owner.Agent, manifest.Module(it.owner.Module), r.req.Scope, r.req.Env)
	if err != nil {
		return nil, err
	}
	return kc.open(raw)
}

func (r *repairer) keyHash(it *item) (string, error) {
	raw, err := os.ReadFile(it.Path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	doc, err := r.open(it, raw)
	if err != nil {
		return "", err
	}
	sum, _ := doc.Hash(it.Key)
	return sum, nil
}

// findContent looks for the item's new content: in the temp file of the
// interrupted run or, if it didn't get that far, in the pack.
func (r *repairer) findContent(it *item) bool {
	if !it.owned || r.target == nil && it.Op == OpCreate {
		return false // the lockfile couldn't say whose it is
	}
	want := it.After
	if it.Key != "" {
		want = r.whole[it.Path].After
	}
	if tmp := r.staged(it.Path, want); tmp != "" {
		if it.Key == "" {
			it.source = tmp
			return true
		}
		if raw, err := os.ReadFile(tmp); err == nil && r.hasValue(it, raw) {
			return true
		}
	}
	a, ok := r.render(it.owner)[it.Path+"\x00"+it.Key]
	if !ok || a.SHA256 != it.After {
		return false
	}
	if it.Key != "" {
		return r.hasValue(it, a.Content)
	}
	it.source, it.raw = a.Source, a.Content
	return true
}

func (r *repairer) hasValue(it *item, raw []byte) bool {
	doc, err := r.open(it, raw)
	if err != nil {
		return false
	}
	if sum, _ := doc.Hash(it.Key); sum != it.After {
		return false
	}
	it.value = doc
	return true
}

// render plans the entry's pack again, only to get the content it installs.
func (r *repairer) render(e lockfile.Entry) map[string]Action {
	if out, ok := r.packs[e.Key()]; ok {
		return out
	}
	out := map[string]Action{}
	r.packs[e.Key()] = out
	pack, asked := r.req.Packs[e.Source]
	if !asked && !slices.Contains(r.plan.Needs, e.Source) {
		r.plan.Needs = append(r.plan.Needs, e.Source)
	}
	ad, err := adapter.Get(e.Agent)
	if pack == nil || pack.Name != e.Pack || err != nil {
		return out
	}
	plan := &Plan{Kind: KindInstall, PackName: pack.Name, PackVersion: pack.Version, Scope: r.req.Scope, LockPath: r.plan.LockPath}
	if planInstall(plan, r.prev, InstallRequest{
		Pack: pack, Agents: []adapter.Adapter{ad}, Modules: []manifest.Module{manifest.Module(e.Module)}, Scope: r.req.Scope, Env: r.req.Env,
	}) != nil {
		return out
	}
	for _, a := range plan.Actions {
		if a.Op != OpRemove {
			out[a.Path+"\x00"+a.Key] = a
		}
	}
	return out
}

// actions adds to the plan what's left of the change, and says what isn't.
func (r *repairer) actions() error {
	var configs []string
	for _, it := range r.items {
		if it.owned {
			t := Target{Agent: it.owner.Agent, Module: manifest.Module(it.owner.Module), Root: it.owner.Root}
			if !slices.Contains(r.plan.Targets, t) {
				r.plan.Targets = append(r.plan.Targets, t)
			}
		}
		switch it.result {
		case done:
			r.plan.Notes = append(r.plan.Notes, i18n.Sprintf("%s: already applied", it.name()))
		case notDone:
			msg := i18n.Sprintf("%s: not applied; the pack at %s isn't available or changed", it.name(), it.owner.Source)
			r.plan.Notes = append(r.plan.Notes, msg)
			r.plan.Unapplied = append(r.plan.Unapplied, it.name())
		case conflict:
			r.plan.Kept = append(r.plan.Kept, i18n.Sprintf("%s: changed by someone else; kept as it is, and atlana no longer owns it", it.name()))
		case finish:
			if it.Key != "" {
				if !slices.Contains(configs, it.Path) {
					configs = append(configs, it.Path)
				}
				continue
			}
			a := r.action(it)
			a.Base, a.Source, a.Content = it.cur, it.source, it.raw
			r.plan.Actions = append(r.plan.Actions, a)
		}
	}
	for _, path := range configs {
		if err := r.mergeConfig(path); err != nil {
			return err
		}
	}
	return nil
}

func (r *repairer) action(it *item) Action {
	a := Action{Op: it.Op, Agent: it.owner.Agent, Module: manifest.Module(it.owner.Module), Path: it.Path, Key: it.Key, SHA256: it.After, KeyBase: it.Before}
	if it.Op == OpRemove {
		a.SHA256 = it.Before
	}
	return a
}

// mergeConfig finishes the change of a config, item by item, over what the file
// says now. If nobody touched it and the whole merge is still there, it's used as it is.
func (r *repairer) mergeConfig(path string) error {
	raw, err := os.ReadFile(path)
	base := ""
	if err == nil {
		base = hashBytes(raw)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	whole := r.whole[path]
	intact := base == whole.Before && whole.After != ""
	var acts []Action
	for _, it := range r.items {
		if it.Path != path || it.Key == "" {
			continue
		}
		if it.result != finish {
			intact = false
			continue
		}
		doc, err := r.open(it, raw)
		if err != nil {
			return err
		}
		if it.Op == OpRemove {
			doc.Delete(it.Key)
		} else if err := doc.CopyFrom(it.value, it.Key); err != nil {
			return err
		}
		raw = doc.Bytes()
		if it.owner.Agent == "cursor" && it.owner.Module == string(manifest.ModuleHooks) {
			raw = ensureCursorHooksVersion(raw)
		}
		a := r.action(it)
		a.Base = base
		acts = append(acts, a)
	}
	if intact {
		if tmp := r.staged(path, whole.After); tmp != "" {
			if raw, err = os.ReadFile(tmp); err != nil {
				return err
			}
		}
	}
	for i := range acts {
		acts[i].Content = raw
	}
	r.plan.Actions = append(r.plan.Actions, acts...)
	return nil
}

// confirm adds to lock what the change did, for a lockfile that is neither the
// one before the change nor the one after it.
func (r *repairer) confirm(lock *lockfile.Lock) *lockfile.Lock {
	for _, it := range r.items {
		if it.result != done && it.result != finish {
			continue
		}
		if it.Op == OpRemove {
			lock.Drop(it.Path, it.Key)
			continue
		}
		if r.target != nil {
			for _, e := range r.target.Entries {
				if _, ok := e.Hash(it.Path, it.Key); ok {
					lock.Put(e.Clone())
				}
			}
		}
		lock.SetHash(it.Path, it.Key, it.After)
	}
	for _, path := range r.pending.Created {
		lock.MarkCreated(path)
	}
	return lock
}

// correct takes out of the new lockfile what the repair doesn't get to do.
func (r *repairer) correct(state *repair) {
	lock := state.lock
	r.revert(lock)
	for _, it := range r.items {
		if it.result == conflict {
			lock.Drop(it.Path, it.Key)
		}
		// Folders made for a file that isn't coming, or that it left empty.
		if it.owned && it.Key == "" && (it.Op == OpRemove || it.result == notDone) {
			state.prune = append(state.prune, pruned{filepath.Dir(it.Path), it.owner.Root})
		}
	}
	for path, whole := range r.whole {
		created := r.prev.WasCreated(path) || slices.Contains(r.pending.Created, path)
		landed, writes := false, false
		for _, it := range r.items {
			if it.Path == path && it.Key != "" {
				landed = landed || it.result == done && it.Op != OpRemove
				writes = writes || it.result == finish
			}
		}
		_, err := os.Stat(path)
		absent := errors.Is(err, fs.ErrNotExist)
		switch {
		case absent && !writes:
			created = false
		case whole.Before == "" && !absent && !landed:
			created = false // the user made this file after the interrupted change
		}
		state.created[path] = created
		if created {
			lock.MarkCreated(path)
		} else {
			lock.ForgetCreated(path)
		}
	}
	for _, c := range mergedConfigs(r.plan, func(path string) bool { return state.created[path] }) {
		if c.remove {
			lock.ForgetCreated(c.path)
		}
	}
}

// incomplete says whether something of the pack can't be applied.
func (r *repairer) incomplete(pack string) bool {
	return slices.ContainsFunc(r.items, func(it *item) bool { return it.result == notDone && it.owner.Pack == pack })
}

// revert gives the items that weren't applied back to the entries that had them.
func (r *repairer) revert(lock *lockfile.Lock) {
	entries := map[string]lockfile.Entry{}
	for _, l := range []*lockfile.Lock{r.target, r.prev} {
		if l != nil {
			for _, e := range l.Entries {
				entries[e.Key()] = e
			}
		}
	}
	for _, id := range entries {
		prev, had := r.prev.Find(id.Pack, id.Agent, id.Module)
		var next lockfile.Entry
		if r.target != nil {
			next, _ = r.target.Find(id.Pack, id.Agent, id.Module)
		}
		var back []*item
		changed := false // something of the entry did change
		touched := false // the interrupted change had something to do in it
		for _, it := range r.items {
			_, inPrev := prev.Hash(it.Path, it.Key)
			_, inNext := next.Hash(it.Path, it.Key)
			if !inPrev && !inNext {
				continue
			}
			touched = true
			if it.result == notDone {
				back = append(back, it)
			} else if it.result != conflict {
				changed = true
			}
		}
		if len(back) == 0 {
			// Same files in both versions: it stays at the old one, as the rest of the pack.
			if cur, _ := lock.Find(id.Pack, id.Agent, id.Module); had && !touched && reflect.DeepEqual(cur, next) && r.incomplete(id.Pack) {
				lock.Put(prev.Clone())
			}
			continue
		}
		if !changed {
			if lock.Delete(id.Pack, id.Agent, id.Module); had {
				lock.Put(prev.Clone())
			}
			continue
		}
		e, ok := lock.Find(id.Pack, id.Agent, id.Module)
		if !ok {
			e = prev.Clone()
			for _, it := range r.items {
				if it.result != notDone {
					e.Drop(it.Path, it.Key)
				}
			}
		}
		e = e.Clone()
		for _, it := range back {
			e.Drop(it.Path, it.Key)
			if sum, ok := prev.Hash(it.Path, it.Key); !ok {
				continue
			} else if it.Key == "" {
				e.Files = append(e.Files, lockfile.File{Path: it.Path, SHA256: sum})
			} else {
				e.Keys = append(e.Keys, lockfile.Key{Path: it.Path, Name: it.Key, SHA256: sum})
			}
		}
		if lock.Delete(id.Pack, id.Agent, id.Module); len(e.Files)+len(e.Keys) > 0 {
			lock.Put(e)
		}
	}
}
