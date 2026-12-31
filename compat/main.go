// Command compat checks that released versions of Station, Moons, Basalto and
// Constellations work together (docs/compatibility.md). It installs each
// version in a temporary folder and runs the real binaries there, with a fake
// home, made-up data and a fake local model: no login, no AI provider.
//
//	go run ./compat                          every set in versions.json
//	go run ./compat --set current            one set
//	go run ./compat --set newest             the newest releases, pinned or not
//	go run ./compat --set current --station ./station   a build instead of a release
//
// Other repositories run it at a fixed version:
//
//	go run github.com/atlana-ai-hq/atlana-station/compat@<version> --set current --moons ./moons
package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

//go:embed versions.json
var versionsJSON []byte

// Set is one combination of versions and the checks it must pass.
type Set struct {
	Name           string            `json:"name"`
	About          string            `json:"about"`
	Station        string            `json:"station,omitempty"`
	Moons          string            `json:"moons,omitempty"`
	Basalto        string            `json:"basalto,omitempty"`
	Constellations string            `json:"constellations,omitempty"` // a full commit: the catalogue has no releases
	BackTo         map[string]string `json:"back_to,omitempty"`        // older versions the rollback check returns to
	Checks         []string          `json:"checks"`

	pack string // where Station installs Basalto's pack from
}

// Versions is versions.json.
type Versions struct {
	V        int    `json:"v"`
	Verified string `json:"verified"`
	Sets     []Set  `json:"sets"`
}

func load() (Versions, error) {
	var v Versions
	if err := json.Unmarshal(versionsJSON, &v); err != nil {
		return v, err
	}
	if v.V != 1 {
		return v, fmt.Errorf("versions.json has v %d; this program reads v 1", v.V)
	}
	return v, nil
}

const org = "github.com/atlana-ai-hq/"

var products = []string{"station", "moons", "basalto"}

func main() {
	if err := run(os.Args[1:]); err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(os.Stderr, "compat:", err)
		}
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("compat", flag.ContinueOnError)
	name := fs.String("set", "all", "the set to check: all, newest or a name from versions.json")
	list := fs.Bool("list", false, "print the sets and stop")
	pack := fs.String("pack", "", "install Basalto's pack from this folder, not from its release")
	keep := fs.Bool("keep", false, "keep the temporary folder")
	use := map[string]*string{}
	for _, p := range products {
		use[p] = fs.String(p, "", "use this "+p+" version, or the path of a binary")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	v, err := load()
	if err != nil {
		return err
	}
	if *list {
		fmt.Print(table(v))
		return nil
	}
	if runtime.GOOS == "windows" {
		return errors.New("runs on macOS and Linux only")
	}
	sets, err := pick(v, *name)
	if err != nil {
		return err
	}
	work, err := os.MkdirTemp("", "compat")
	if err != nil {
		return err
	}
	if *keep {
		fmt.Println("files are in", work)
	} else {
		defer os.RemoveAll(work)
	}
	for i := range sets {
		// A build has no released pack: it is tested with its set's, or --pack.
		sets[i].pack = "github:atlana-ai-hq/atlana-basalto//pack/" + packName + "@" + sets[i].Basalto
		if *pack != "" {
			if sets[i].pack, err = filepath.Abs(*pack); err != nil {
				return err
			}
		}
	}
	bins := &binaries{dir: filepath.Join(work, "bin"), got: map[string]*binary{}}
	for i := range sets {
		for _, p := range products {
			if at := sets[i].version(p); *use[p] != "" && *at != "" {
				*at = *use[p]
			}
		}
	}
	bins.installAll(sets)
	failed := 0
	for i, s := range sets {
		fmt.Printf("\n== %s: %s\n   %s\n", s.Name, s.About, s.versions())
		dir := filepath.Join(work, fmt.Sprint(i))
		for _, check := range s.Checks {
			start := time.Now()
			e, err := newEnv(filepath.Join(dir, check), s, bins)
			if err == nil {
				err = checks[check](e)
				e.close()
			}
			if err != nil {
				failed++
				fmt.Printf("FAIL %s: %v\n", check, err)
				continue
			}
			fmt.Printf("ok   %s (%.1fs)\n", check, time.Since(start).Seconds())
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d checks failed", failed)
	}
	fmt.Println("\ncompat: ok")
	return nil
}

func pick(v Versions, name string) ([]Set, error) {
	switch name {
	case "all":
		return v.Sets, nil
	case "newest":
		s := v.Sets[0]
		s.Name, s.About = "newest", "whatever is released today, pinned or not"
		for _, p := range products {
			out, err := goTool("", "list", "-m", "-f", "{{.Version}}", org+"atlana-"+p+"@latest")
			if err != nil {
				return nil, err
			}
			*s.version(p) = strings.TrimSpace(out)
		}
		s.Constellations = "main"
		// Going back is a promise about pinned versions.
		s.Checks = slices.DeleteFunc(slices.Clone(s.Checks), func(c string) bool { return c == "rollback" })
		return []Set{s}, nil
	}
	for _, s := range v.Sets {
		if s.Name == name {
			return []Set{s}, nil
		}
	}
	return nil, fmt.Errorf("no set named %q (see --list)", name)
}

func (s *Set) version(product string) *string {
	switch product {
	case "station":
		return &s.Station
	case "moons":
		return &s.Moons
	default:
		return &s.Basalto
	}
}

func (s Set) versions() string {
	var out []string
	for _, p := range products {
		if at := *s.version(p); at != "" {
			out = append(out, p+" "+at)
		}
	}
	if s.Constellations != "" {
		out = append(out, "constellations "+short(s.Constellations))
	}
	return strings.Join(out, ", ")
}

func short(commit string) string {
	if len(commit) == 40 {
		return commit[:7]
	}
	return commit
}

// table is the Markdown table of docs/compatibility.md; a test keeps them equal.
func table(v Versions) string {
	var b strings.Builder
	b.WriteString("| Set | Station | Moons | Basalto | Constellations | Checks |\n| --- | --- | --- | --- | --- | --- |\n")
	dash := func(s string) string {
		if s == "" {
			return "–"
		}
		return short(s)
	}
	for _, s := range v.Sets {
		fmt.Fprintf(&b, "| `%s`: %s | %s | %s | %s | %s | %s |\n", s.Name, s.About,
			dash(s.Station), dash(s.Moons), dash(s.Basalto), dash(s.Constellations), strings.Join(s.Checks, ", "))
	}
	return b.String()
}

// binaries installs each product version once.
type binaries struct {
	dir string
	mu  sync.Mutex
	got map[string]*binary
}

type binary struct {
	once sync.Once
	path string
	err  error
}

// installAll installs what the sets need, three at a time: that is most of
// the run. An error comes back later, from path, in the check that needs it.
func (b *binaries) installAll(sets []Set) {
	slots := make(chan struct{}, 3)
	var wg sync.WaitGroup
	get := func(product, at string) {
		if at == "" {
			return
		}
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			_, _ = b.path(product, at)
		})
	}
	for _, s := range sets {
		for _, p := range products {
			get(p, *s.version(p))
			if slices.Contains(s.Checks, "rollback") {
				get(p, s.BackTo[p])
			}
		}
	}
	wg.Wait()
}

// path returns the binary of a product at a version such as v0.1.29, or the
// binary itself when at is a path.
func (b *binaries) path(product, at string) (string, error) {
	key := product + "@" + at
	b.mu.Lock()
	bin := b.got[key]
	if bin == nil {
		bin = &binary{}
		b.got[key] = bin
	}
	b.mu.Unlock()
	bin.once.Do(func() {
		if strings.ContainsRune(at, filepath.Separator) {
			if bin.path, bin.err = filepath.Abs(at); bin.err == nil {
				_, bin.err = os.Stat(bin.path)
			}
			return
		}
		dir := filepath.Join(b.dir, key)
		_, bin.err = goTool(dir, "install", org+"atlana-"+product+"/cmd/"+product+"@"+at)
		bin.path = filepath.Join(dir, product)
	})
	return bin.path, bin.err
}

// goTool runs go against the public proxy and checksum database, whatever
// GOPRIVATE says, so a private or stale copy of a version can't stand in for
// the one people get.
func goTool(bin string, args ...string) (string, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir = os.TempDir() // outside any module
	cmd.Env = append(os.Environ(), "GOBIN="+bin, "GOFLAGS=", "GOWORK=off", "GOPROXY=https://proxy.golang.org",
		"GOPRIVATE=", "GONOPROXY=none", "GONOSUMDB=none", "GOSUMDB=sum.golang.org")
	var errOut strings.Builder
	cmd.Stderr = &errOut
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(errOut.String())
		if strings.Contains(msg, "checksum mismatch") {
			msg += "\nThis machine's Go module cache holds other code under that version. Set GOMODCACHE to an empty folder, or delete that version from the cache."
		}
		return "", fmt.Errorf("go %s: %w\n%s", strings.Join(args, " "), err, msg)
	}
	return string(out), nil
}
