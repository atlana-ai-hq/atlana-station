package installer

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/atlana-ai-hq/atlana-station/internal/adapter"
	"github.com/atlana-ai-hq/atlana-station/internal/durable"
	"github.com/atlana-ai-hq/atlana-station/internal/i18n"
	"github.com/atlana-ai-hq/atlana-station/internal/lockfile"
	"github.com/atlana-ai-hq/atlana-station/spec"
)

// ErrPendingChange is returned while an interrupted change waits for `station repair`.
var ErrPendingChange = i18n.Sentinel("an interrupted change is pending")

// ErrCorruptPending is returned for a pending file that station didn't write.
var ErrCorruptPending = i18n.Sentinel("the pending change file is corrupted; nothing was done")

// repairError points to `station repair`; it's the sentinel in is.
type repairError struct {
	msg string
	is  error
}

func (e *repairError) Error() string        { return e.msg }
func (e *repairError) Is(target error) bool { return target == e.is }

func repairCommand(scope adapter.Scope) string {
	return "`station repair --scope " + string(scope) + "`"
}

func pendingChange(lockPath string, scope adapter.Scope) error {
	return &repairError{i18n.Sprintf("an interrupted change was found in %s; run %s", lockfile.PendingPath(lockPath), repairCommand(scope)), ErrPendingChange}
}

func corruptLock(lockPath string, scope adapter.Scope) error {
	return &repairError{i18n.Sprintf("%s is corrupted; run %s", lockPath, repairCommand(scope)), lockfile.ErrCorrupt}
}

func hasPending(lockPath string) bool {
	_, err := os.Lstat(lockfile.PendingPath(lockPath))
	return !errors.Is(err, fs.ErrNotExist)
}

// loadForChange reads the lockfile for a command that changes the scope, which
// must not start on top of an interrupted change or a corrupt lockfile.
func loadForChange(lockPath string, scope adapter.Scope) (*lockfile.Lock, string, error) {
	if hasPending(lockPath) {
		return nil, "", pendingChange(lockPath, scope)
	}
	lock, base, err := lockfile.LoadBase(lockPath)
	if errors.Is(err, lockfile.ErrCorrupt) {
		err = corruptLock(lockPath, scope)
	}
	return lock, base, err
}

// pendingFile is .atlana.lock.pending (spec/schemas/pending-v1.json).
type pendingFile struct {
	Version   int             `json:"version"`
	PID       int             `json:"pid"`
	StartedAt string          `json:"startedAt"`
	Kind      Kind            `json:"kind"`
	Pack      string          `json:"pack"`
	Scope     adapter.Scope   `json:"scope"`
	LockBase  string          `json:"lockBase"`
	Created   []string        `json:"created"`
	TempDirs  []string        `json:"tempDirs"`
	Actions   []pendingAction `json:"actions"`
}

// pendingAction is a change to a file (key "") or to an item inside a config.
// A config also has an action for the whole file, with the hash of the merge,
// and so does atlana.lock.
type pendingAction struct {
	Path   string `json:"path"`
	Key    string `json:"key"`
	Op     Op     `json:"op"`
	Before string `json:"before"`
	After  string `json:"after"`
}

func newPendingAction(path, key, before, after string) pendingAction {
	op := OpUpdate
	switch {
	case after == "":
		op = OpRemove
	case before == "":
		op = OpCreate
	}
	return pendingAction{path, key, op, before, after}
}

// pendingOf describes the plan. Items two agents share are listed once.
func pendingOf(plan *Plan, configs []configWrite, lockAfter string, now time.Time) *pendingFile {
	p := &pendingFile{
		Version: 1, PID: os.Getpid(), StartedAt: now.UTC().Format(time.RFC3339),
		Kind: plan.Kind, Pack: plan.PackName + "@" + strings.Join(strings.Fields(strings.ReplaceAll(plan.PackVersion, "@", "")), ""),
		Scope: plan.Scope, LockBase: plan.LockBase,
		Created: []string{}, TempDirs: []string{filepath.Dir(plan.LockPath)}, Actions: []pendingAction{},
	}
	tempDir := func(path string) {
		if dir := filepath.Dir(path); !slices.Contains(p.TempDirs, dir) {
			p.TempDirs = append(p.TempDirs, dir)
		}
	}
	index := map[[2]string]int{}
	for _, a := range plan.Actions {
		if a.Op == OpUnchanged {
			continue
		}
		before, after := a.Base, a.SHA256
		if a.Key != "" {
			before = a.KeyBase
		}
		if a.Op == OpRemove {
			after = ""
		} else {
			tempDir(a.Path)
		}
		id := [2]string{a.Path, a.Key}
		if i, ok := index[id]; ok {
			p.Actions[i] = newPendingAction(a.Path, a.Key, p.Actions[i].Before, after)
			continue
		}
		index[id] = len(p.Actions)
		p.Actions = append(p.Actions, newPendingAction(a.Path, a.Key, before, after))
	}
	for _, c := range configs {
		after := ""
		if !c.remove {
			after = hashBytes(c.content)
			tempDir(c.path)
			if c.base == "" {
				p.Created = append(p.Created, c.path)
			}
		}
		p.Actions = append(p.Actions, newPendingAction(c.path, "", c.base, after))
	}
	p.Actions = append(p.Actions, newPendingAction(plan.LockPath, "", plan.LockBase, lockAfter))
	return p
}

func (p *pendingFile) save(lockPath string) error {
	raw, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return durable.WriteFile(lockfile.PendingPath(lockPath), lockfile.TempPrefix(lockPath), bytes.NewReader(append(raw, '\n')), 0o600)
}

var pendingSchema = sync.OnceValues(func() (*jsonschema.Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(spec.PendingSchema))
	if err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("pending-v1.json", doc); err != nil {
		return nil, err
	}
	return c.Compile("pending-v1.json")
})

// loadPending reads the pending change of the lockfile at lockPath and the hash
// of its bytes; nil if there's none. Anything that station didn't write is
// ErrCorruptPending: a project can come from someone else, so its pending file
// must not name paths outside the project.
func loadPending(lockPath string, scope adapter.Scope) (*pendingFile, string, error) {
	path := lockfile.PendingPath(lockPath)
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) && !hasPending(lockPath) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	p, err := decodePending(raw, lockPath, scope)
	if err != nil {
		return nil, "", fmt.Errorf("%s: %w (%v)", path, ErrCorruptPending, err)
	}
	return p, lockfile.Sum(raw), nil
}

func decodePending(raw []byte, lockPath string, scope adapter.Scope) (*pendingFile, error) {
	sch, err := pendingSchema()
	if err != nil {
		return nil, err
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	if err := sch.Validate(doc); err != nil {
		return nil, err
	}
	p := &pendingFile{}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(p); err != nil {
		return nil, err
	}
	if _, err := time.Parse(time.RFC3339, p.StartedAt); err != nil {
		return nil, err
	}
	if p.Scope != scope {
		return nil, fmt.Errorf("scope %q", p.Scope)
	}
	if len(p.Actions) == 0 || filepath.Base(p.lock().Path) != lockfile.FileName || !sameDir(filepath.Dir(p.lock().Path), filepath.Dir(lockPath)) {
		return nil, errors.New("not a change to this lockfile")
	}
	paths := append(slices.Clone(p.Created), p.TempDirs...)
	for _, a := range p.Actions {
		paths = append(paths, a.Path)
	}
	root := filepath.Dir(p.lock().Path)
	for _, path := range paths {
		if !filepath.IsAbs(path) || path != filepath.Clean(path) {
			return nil, fmt.Errorf("path %q", path)
		}
		if scope == adapter.ScopeProject && path != root && !strings.HasPrefix(path, strings.TrimSuffix(root, string(filepath.Separator))+string(filepath.Separator)) {
			return nil, fmt.Errorf("%q is outside the project", path)
		}
	}
	if scope == adapter.ScopeProject {
		// The names are inside, but a folder on the way can be a link that isn't.
		dirs := slices.Clone(p.TempDirs)
		for _, a := range p.Actions {
			if dir := filepath.Dir(a.Path); !slices.Contains(dirs, dir) {
				dirs = append(dirs, dir)
			}
		}
		real, err := filepath.EvalSymlinks(root)
		if err != nil {
			return nil, err
		}
		for _, dir := range dirs {
			got, err := realDir(dir)
			if err != nil {
				return nil, err
			}
			if got != real && !strings.HasPrefix(got, strings.TrimSuffix(real, string(filepath.Separator))+string(filepath.Separator)) {
				return nil, fmt.Errorf("%q is a link to %q, outside the project", dir, got)
			}
		}
	}
	return p, nil
}

// realDir resolves the links of dir, or of its closest parent that exists.
func realDir(dir string) (string, error) {
	for {
		got, err := filepath.EvalSymlinks(dir)
		if !errors.Is(err, fs.ErrNotExist) || dir == filepath.Dir(dir) {
			return got, err
		}
		dir = filepath.Dir(dir)
	}
}

// lock is the change to atlana.lock itself, always the last action.
func (p *pendingFile) lock() pendingAction { return p.Actions[len(p.Actions)-1] }

// sameDir also accepts one folder reached by two names (a symbolic link).
func sameDir(a, b string) bool {
	if a == b {
		return true
	}
	x, errX := os.Stat(a)
	y, errY := os.Stat(b)
	return errX == nil && errY == nil && os.SameFile(x, y)
}
