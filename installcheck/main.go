// Command installcheck installs a released Station the way its README says and
// uses it once, on the machine it runs on:
//
//	go run ./installcheck                  the latest release
//	go run ./installcheck --version v0.1.29
//	go run ./installcheck --skip-go        only the release archive
//
// It writes only in a temporary folder, with a home of its own. It downloads
// from GitHub and the public Go proxy, so it isn't part of go test.
package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
)

const repo = "github.com/atlana-ai-hq/atlana-station"

func main() {
	version := flag.String("version", "", "the release to install, such as v0.1.29 (default: the latest)")
	skipGo := flag.Bool("skip-go", false, "don't check go install")
	flag.Parse()
	if err := run(*version, *skipGo); err != nil {
		fmt.Fprintln(os.Stderr, "installcheck: FAIL:", err)
		os.Exit(1)
	}
	fmt.Println("installcheck: ok")
}

func run(version string, skipGo bool) error {
	if version == "" {
		var err error
		if version, err = latest(); err != nil {
			return err
		}
	}
	if !regexp.MustCompile(`^v\d+\.\d+\.\d+$`).MatchString(version) {
		return fmt.Errorf("%q isn't a release version", version)
	}
	dir, err := os.MkdirTemp("", "installcheck")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	fmt.Printf("== station %s on %s/%s\n", version, runtime.GOOS, runtime.GOARCH)

	archive := filepath.Join(dir, "archive")
	if err := fromArchive(version, archive); err != nil {
		return fmt.Errorf("release archive: %w", err)
	}
	fmt.Println("ok   the archive matches checksums.txt")
	if err := use(filepath.Join(archive, exe("station")), version, filepath.Join(dir, "a")); err != nil {
		return fmt.Errorf("release archive: %w", err)
	}
	if err := says(filepath.Join(archive, exe("atlana")), version); err != nil {
		return fmt.Errorf("the atlana alias in the archive: %w", err)
	}
	fmt.Println("ok   the archive's station installs, checks and removes a pack")
	if skipGo {
		return nil
	}

	bin := filepath.Join(dir, "gobin")
	if err := goInstall(version, bin, filepath.Join(dir, "gomod")); err != nil {
		return fmt.Errorf("go install: %w", err)
	}
	if err := use(filepath.Join(bin, exe("station")), version, filepath.Join(dir, "b")); err != nil {
		return fmt.Errorf("go install: %w", err)
	}
	fmt.Println("ok   go install's station installs, checks and removes a pack")
	return nil
}

func exe(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

// latest reads the version from the redirect of the releases page, which has
// no hourly limit as GitHub's API does.
func latest() (string, error) {
	c := http.Client{Timeout: time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, err := c.Head("https://" + repo + "/releases/latest")
	if err != nil {
		return "", err
	}
	r.Body.Close()
	_, v, ok := strings.Cut(r.Header.Get("Location"), "/releases/tag/")
	if !ok {
		return "", fmt.Errorf("no latest release: %s", r.Status)
	}
	return v, nil
}

func fromArchive(version, to string) error {
	name := archiveName(version, runtime.GOOS, runtime.GOARCH)
	base := "https://" + repo + "/releases/download/" + version + "/"
	sums, err := get(base + "checksums.txt")
	if err != nil {
		return err
	}
	b, err := get(base + name)
	if err != nil {
		return err
	}
	if err := checkSum(sums, name, b); err != nil {
		return err
	}
	return extract(name, b, to)
}

func archiveName(version, goos, goarch string) string {
	ext := ".tar.gz"
	if goos == "windows" {
		ext = ".zip"
	}
	return fmt.Sprintf("station_%s_%s_%s%s", strings.TrimPrefix(version, "v"), goos, goarch, ext)
}

func get(url string) ([]byte, error) {
	c := http.Client{Timeout: 2 * time.Minute}
	r, err := c.Get(url)
	if err != nil {
		return nil, err
	}
	defer r.Body.Close()
	if r.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, r.Status)
	}
	return io.ReadAll(r.Body)
}

func checkSum(sums []byte, name string, b []byte) error {
	for line := range strings.Lines(string(sums)) {
		if f := strings.Fields(line); len(f) == 2 && strings.TrimPrefix(f[1], "*") == name {
			if got := fmt.Sprintf("%x", sha256.Sum256(b)); got != f[0] {
				return fmt.Errorf("%s has checksum %s, checksums.txt says %s", name, got, f[0])
			}
			return nil
		}
	}
	return fmt.Errorf("checksums.txt has no line for %s", name)
}

// extract writes the two programs of an archive; it needs nothing else.
func extract(name string, b []byte, to string) error {
	if err := os.MkdirAll(to, 0o755); err != nil {
		return err
	}
	write := func(path string, r io.Reader) error {
		if n := filepath.Base(path); n == exe("station") || n == exe("atlana") {
			body, err := io.ReadAll(r)
			if err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(to, n), body, 0o755)
		}
		return nil
	}
	if strings.HasSuffix(name, ".zip") {
		z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
		if err != nil {
			return err
		}
		for _, f := range z.File {
			r, err := f.Open()
			if err != nil {
				return err
			}
			err = write(f.Name, r)
			r.Close()
			if err != nil {
				return err
			}
		}
		return nil
	}
	gz, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return err
	}
	t := tar.NewReader(gz)
	for {
		h, err := t.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := write(h.Name, t); err != nil {
			return err
		}
	}
}

// goInstall uses an empty module cache and the public proxy, as on a machine
// that never saw this repository.
func goInstall(version, bin, cache string) error {
	c := exec.Command("go", "install", repo+"/cmd/station@"+version)
	c.Dir = os.TempDir() // outside this module
	c.Env = append(os.Environ(), "GOBIN="+bin, "GOMODCACHE="+cache, "GOFLAGS=-modcacherw", "GOPROXY=https://proxy.golang.org",
		"GOPRIVATE=", "GONOPROXY=", "GONOSUMDB=", "GOTOOLCHAIN=auto", "GOWORK=off")
	if out, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("%w\n%s", err, out)
	}
	return nil
}

func says(bin, version string) error {
	out, err := exec.Command(bin, "--version").Output()
	if err != nil {
		return err
	}
	if f := strings.Fields(string(out)); len(f) < 2 || f[1] != strings.TrimPrefix(version, "v") {
		return fmt.Errorf("--version says %q, want %s", strings.TrimSpace(string(out)), version)
	}
	return nil
}

// use follows the README with a home that has Claude Code's folder: find the
// agent, preview a pack, install it, check it and remove it.
func use(bin, version, dir string) error {
	if err := says(bin, version); err != nil {
		return err
	}
	home := filepath.Join(dir, "home")
	mine := filepath.Join(home, ".claude", "skills", "mine", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(mine), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(mine, []byte("---\nname: mine\ndescription: The user's own skill.\n---\n"), 0o644); err != nil {
		return err
	}
	station := func(args ...string) (string, error) {
		c := exec.Command(bin, args...)
		c.Dir, c.Env = home, homeEnv(home)
		out, err := c.CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("station %s: %w\n%s", strings.Join(args, " "), err, out)
		}
		return string(out), nil
	}
	if out, err := station("doctor"); err != nil || !regexp.MustCompile(`(?m)^Claude Code +claude +yes`).MatchString(out) {
		return errors.Join(err, fmt.Errorf("doctor doesn't find Claude Code:\n%s", out))
	}
	before, err := files(home)
	if err != nil {
		return err
	}
	pack := "github:atlana-ai-hq/atlana-station//packs/authoring@" + version
	if _, err := station("install", pack, "--agent", "claude", "--dry-run"); err != nil {
		return err
	}
	if after, err := files(home); err != nil || !slices.Equal(before, after) {
		return errors.Join(err, fmt.Errorf("--dry-run changed files: %v", after))
	}
	if _, err := station("install", pack, "--agent", "claude", "--yes"); err != nil {
		return err
	}
	out, err := station("status")
	if err != nil {
		return err
	}
	if !regexp.MustCompile(`(?m)^authoring .* ok\s*$`).MatchString(out) {
		return fmt.Errorf("status doesn't show the pack as ok:\n%s", out)
	}
	if after, err := files(home); err != nil || len(after) <= len(before) {
		return errors.Join(err, errors.New("install wrote no files"))
	}
	if _, err := station("uninstall", "authoring", "--yes"); err != nil {
		return err
	}
	if after, err := files(home); err != nil || !slices.Equal(before, after) {
		return errors.Join(err, fmt.Errorf("uninstall left %v, want %v", after, before))
	}
	return nil
}

// homeEnv keeps the PATH, for git, and what Windows needs to start programs.
func homeEnv(home string) []string {
	env := []string{"HOME=" + home, "USERPROFILE=" + home, "LANG=C", "GIT_CONFIG_NOSYSTEM=1",
		"XDG_CONFIG_HOME=" + filepath.Join(home, ".config"), "XDG_CACHE_HOME=" + filepath.Join(home, ".cache"),
		"APPDATA=" + filepath.Join(home, "AppData", "Roaming"), "LOCALAPPDATA=" + filepath.Join(home, "AppData", "Local")}
	for _, k := range []string{"PATH", "SystemRoot", "ComSpec", "PATHEXT", "TEMP", "TMP", "TMPDIR"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// files lists what is in the home with each file's content hash, without
// Station's own lock and cache, which stay on purpose.
func files(home string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(home, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel == ".config/atlana" || rel == ".cache" || rel == "AppData" || rel == "Library" {
				return fs.SkipDir
			}
			return nil
		}
		b, err := os.ReadFile(p)
		out = append(out, fmt.Sprintf("%s %x", rel, sha256.Sum256(b)))
		return err
	})
	return out, err
}
