package cli

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/atlana-ai-hq/atlana-station/internal/constellations"
	"github.com/atlana-ai-hq/atlana-station/internal/i18n"
	"github.com/atlana-ai-hq/atlana-station/internal/source"
)

// catalogueSources is ATLANA_CONSTELLATIONS (comma-separated), else the
// public catalogue.
func (a *App) catalogueSources() []string {
	var out []string
	if a.Env.Getenv != nil {
		for _, s := range strings.Split(a.Env.Getenv("ATLANA_CONSTELLATIONS"), ",") {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
	}
	if len(out) == 0 {
		out = []string{constellations.Default}
	}
	return out
}

// loadCatalogues locks each catalogue's repo only until it has been read.
func (a *App) loadCatalogues(lk *locks) ([]constellations.Loaded, error) {
	defer lk.releaseRepo()
	return constellations.Load(a.lockedFetch(lk), a.catalogueSources())
}

// resolveConstellation installs a pack by its catalogue name.
func (a *App) resolveConstellation(name string, lk *locks) (string, string, error) {
	cats, err := a.loadCatalogues(lk)
	if err != nil {
		return "", "", err
	}
	found, err := constellations.Lookup(cats, name)
	if err != nil {
		return "", "", err
	}
	if found.Kind == constellations.KindMoon {
		return "", "", i18n.Errorf("%s is a moon: install it with `moons add %s` (atlana installs packs)", found.Name, found.Name)
	}
	o, err := found.Origin(found.Repo, found.Commit)
	if err != nil {
		return "", "", err
	}
	fmt.Fprintln(a.Stdout, i18n.Sprintf("%s is in %s; its content is untrusted, so read the plan before applying it.", found.Name, found.Catalogue))
	return a.fetch(o, lk)
}

func (a *App) constellationsCmd(args []string) error {
	if len(args) == 0 {
		return i18n.Errorf("%w: use `station constellations search|check`", ErrUsage)
	}
	switch args[0] {
	case "search":
		return a.constellationsSearch(args[1:])
	case "check":
		return a.constellationsCheck(args[1:])
	}
	return i18n.Errorf("%w: use `station constellations search|check`", ErrUsage)
}

func (a *App) constellationsSearch(args []string) error {
	fs := flag.NewFlagSet("constellations search", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	kind := fs.String("kind", "", i18n.T("only moons or only packs"))
	words, err := parseInterspersed(fs, args)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUsage, err)
	}
	if *kind != "" && *kind != constellations.KindMoon && *kind != constellations.KindPack {
		return i18n.Errorf("%w: --kind is moon or pack", ErrUsage)
	}
	lk, err := a.newLocks(planFlags{})
	if err != nil {
		return err
	}
	cats, err := a.loadCatalogues(lk)
	if err != nil {
		return err
	}
	found := constellations.Search(cats, words, *kind)
	if len(found) == 0 {
		fmt.Fprintln(a.Stdout, i18n.T("nothing in the catalogues matches"))
		return nil
	}
	tw := tabwriter.NewWriter(a.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, i18n.T("NAME\tKIND\tDESCRIPTION\tCATALOGUE"))
	for _, f := range found {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", f.Name, f.Kind, f.Description, strings.TrimPrefix(f.Catalogue, "github:"))
	}
	tw.Flush()
	fmt.Fprintln(a.Stdout, i18n.T("Packs: `station install <name>`. Moons: `moons add <name>`. A name in several catalogues: owner/repo/name."))
	return nil
}

func (a *App) constellationsCheck(args []string) error {
	fs := flag.NewFlagSet("constellations check", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	offline := fs.Bool("offline", false, i18n.T("check the format and in-repo entries only; download nothing"))
	pos, err := parseInterspersed(fs, args)
	if err != nil || len(pos) > 1 {
		return i18n.Errorf("%w: use `station constellations check [constellations.json] [--offline]`", ErrUsage)
	}
	file := constellations.File
	if len(pos) == 1 {
		file = pos[0]
	}
	if !filepath.IsAbs(file) {
		file = filepath.Join(a.Env.WorkDir, file)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var fetch constellations.Fetch
	if !*offline {
		lk, err := a.newLocks(planFlags{})
		if err != nil {
			return err
		}
		defer lk.release()
		locked := a.lockedFetch(lk)
		fetch = func(o source.Origin) (source.Result, error) {
			fmt.Fprintln(a.Stderr, i18n.Sprintf("Fetching %s…", o))
			return locked(o)
		}
	}
	problems := constellations.Check(b, filepath.Dir(file), fetch)
	for _, p := range problems {
		fmt.Fprintln(a.Stdout, p.String())
	}
	if len(problems) > 0 {
		return i18n.Errorf("%s has %d problem(s)", filepath.Base(file), len(problems))
	}
	c, _ := constellations.Parse(b)
	fmt.Fprintln(a.Stdout, i18n.Sprintf("%s is valid: %d entries", filepath.Base(file), len(c.Entries)))
	return nil
}
