// Package constellations reads and checks catalogues of shared moons and
// packs: a constellations.json at the root of a git repo. The public one is
// github:atlana-ai-hq/constellations; teams keep their own. Entries are
// untrusted: checking one downloads it and validates it, installing one
// goes through the normal install plan.
package constellations

import (
	"bytes"
	"encoding/json"
	"errors"
	"path"
	"sort"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"golang.org/x/text/language"
	"golang.org/x/text/message"

	"github.com/atlana-ai-hq/atlana-station/internal/i18n"
	"github.com/atlana-ai-hq/atlana-station/internal/source"
	"github.com/atlana-ai-hq/atlana-station/spec"
)

// Default is the public catalogue.
const Default = "github:atlana-ai-hq/constellations"

// File is the catalogue file at the root of its repo.
const File = "constellations.json"

// Kinds of entries.
const (
	KindMoon = "moon"
	KindPack = "pack"
)

// Entry is one shared moon or pack.
type Entry struct {
	Name        string   `json:"name"`
	Kind        string   `json:"kind"`
	Source      string   `json:"source"`
	Description string   `json:"description"`
	Tags        []string `json:"tags,omitempty"`
	Author      string   `json:"author,omitempty"`
	Role        string   `json:"role,omitempty"` // moons only: the role its moon.yaml sets
}

// InRepo says whether the entry lives inside the catalogue repo (./path).
func (e Entry) InRepo() bool { return strings.HasPrefix(e.Source, "./") }

// Catalogue is constellations.json.
type Catalogue struct {
	V       int     `json:"v"`
	Entries []Entry `json:"entries"`
}

var (
	printer     = message.NewPrinter(language.English)
	compileOnce sync.Once
	compiled    *jsonschema.Schema
	compileErr  error
)

func schema() (*jsonschema.Schema, error) {
	compileOnce.Do(func() {
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(spec.ConstellationsSchema))
		if err != nil {
			compileErr = err
			return
		}
		c := jsonschema.NewCompiler()
		if err := c.AddResource("constellations.schema.json", doc); err != nil {
			compileErr = err
			return
		}
		compiled, compileErr = c.Compile("constellations.schema.json")
	})
	return compiled, compileErr
}

// Parse validates b and decodes it; every problem is returned.
func Parse(b []byte) (Catalogue, []string) {
	sch, err := schema()
	if err != nil {
		return Catalogue{}, []string{err.Error()}
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		return Catalogue{}, []string{i18n.Sprintf("%s isn't valid JSON: %v", File, err)}
	}
	var problems []string
	if err := sch.Validate(inst); err != nil {
		var ve *jsonschema.ValidationError
		if errors.As(err, &ve) {
			for _, l := range leaves(ve) {
				problems = append(problems, "/"+strings.Join(l.InstanceLocation, "/")+": "+l.ErrorKind.LocalizedString(printer))
			}
		} else {
			problems = append(problems, err.Error())
		}
		return Catalogue{}, problems
	}
	var c Catalogue
	if err := json.Unmarshal(b, &c); err != nil {
		return Catalogue{}, []string{err.Error()}
	}
	seen := map[string]bool{}
	for _, e := range c.Entries {
		if seen[e.Name] {
			problems = append(problems, i18n.Sprintf("%s is listed twice", e.Name))
		}
		seen[e.Name] = true
		if e.InRepo() {
			if _, err := inRepoPath(e.Source); err != nil {
				problems = append(problems, e.Name+": "+err.Error())
			}
		} else if _, err := source.Parse(e.Source); err != nil {
			problems = append(problems, e.Name+": "+err.Error())
		}
	}
	return c, problems
}

func leaves(ve *jsonschema.ValidationError) []*jsonschema.ValidationError {
	if len(ve.Causes) == 0 {
		return []*jsonschema.ValidationError{ve}
	}
	var out []*jsonschema.ValidationError
	for _, c := range ve.Causes {
		out = append(out, leaves(c)...)
	}
	return out
}

// inRepoPath cleans "./moons/x" to "moons/x", refusing paths that leave
// the repo.
func inRepoPath(s string) (string, error) {
	p := path.Clean(strings.TrimPrefix(s, "./"))
	if p == "." || p == ".." || strings.HasPrefix(p, "../") || path.IsAbs(p) || strings.Contains(p, "\\") {
		return "", i18n.Errorf("source %q must stay inside the catalogue repo", s)
	}
	return p, nil
}

// Origin is where the entry is downloaded from. An in-repo entry comes from
// the catalogue's repo at the catalogue's commit.
func (e Entry) Origin(catalogue source.Origin, commit string) (source.Origin, error) {
	if !e.InRepo() {
		return source.Parse(e.Source)
	}
	p, err := inRepoPath(e.Source)
	if err != nil {
		return source.Origin{}, err
	}
	ref := commit
	if ref == "" {
		ref = catalogue.Ref
	}
	return source.Origin{Owner: catalogue.Owner, Repo: catalogue.Repo, Path: p, Ref: ref}, nil
}

// Found is an entry and the catalogue it is in.
type Found struct {
	Entry
	Catalogue string        // the catalogue's github: source
	Repo      source.Origin // the catalogue's repo
	Commit    string        // the catalogue's commit
}

// Search returns the entries matching every word (name, description, tags;
// case-insensitive), optionally of one kind, by name then catalogue.
func Search(cats []Loaded, words []string, kind string) []Found {
	var out []Found
	for _, c := range cats {
		for _, e := range c.Entries {
			if kind != "" && e.Kind != kind {
				continue
			}
			hay := strings.ToLower(e.Name + " " + e.Description + " " + strings.Join(e.Tags, " "))
			ok := true
			for _, w := range words {
				if !strings.Contains(hay, strings.ToLower(w)) {
					ok = false
					break
				}
			}
			if ok {
				out = append(out, Found{Entry: e, Catalogue: c.Source, Repo: c.Origin, Commit: c.Commit})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Catalogue < out[j].Catalogue
	})
	return out
}

// Lookup finds name ("name" or "owner/repo/name" to pick a catalogue).
// Several matches are an error that lists them.
func Lookup(cats []Loaded, name string) (Found, error) {
	want, only := name, ""
	if i := strings.LastIndex(name, "/"); i >= 0 {
		only, want = "github:"+name[:i], name[i+1:]
	}
	var hits []Found
	for _, c := range cats {
		if only != "" && c.Origin.RepoID() != only {
			continue
		}
		for _, e := range c.Entries {
			if e.Name == want {
				hits = append(hits, Found{Entry: e, Catalogue: c.Source, Repo: c.Origin, Commit: c.Commit})
			}
		}
	}
	switch len(hits) {
	case 0:
		return Found{}, i18n.Errorf("%s isn't in any catalogue; try `station constellations search %s`", name, want)
	case 1:
		return hits[0], nil
	}
	var names []string
	for _, h := range hits {
		names = append(names, strings.TrimPrefix(h.Repo.RepoID(), "github:")+"/"+h.Name)
	}
	return Found{}, i18n.Errorf("%s is in several catalogues; pick one: %s", name, strings.Join(names, ", "))
}

// Loaded is a fetched catalogue.
type Loaded struct {
	Catalogue
	Source string
	Origin source.Origin
	Commit string
}

// Fetch is how catalogues and entries are downloaded (source.Fetcher.Fetch
// in the CLI; tests replace it).
type Fetch func(source.Origin) (source.Result, error)

// Load fetches each catalogue. A catalogue that fails to load is an error:
// results from the others alone could install the wrong entry.
func Load(fetch Fetch, sources []string) ([]Loaded, error) {
	if len(sources) == 0 {
		sources = []string{Default}
	}
	var out []Loaded
	for _, s := range sources {
		o, err := source.Parse(s)
		if err != nil {
			return nil, err
		}
		res, err := fetch(o)
		if err != nil {
			return nil, i18n.Errorf("can't read catalogue %s: %w", s, err)
		}
		b, err := readFile(res.Dir, File)
		if err != nil {
			return nil, i18n.Errorf("%s has no %s", s, File)
		}
		c, problems := Parse(b)
		if len(problems) > 0 {
			return nil, i18n.Errorf("%s from %s is invalid: %s", File, s, strings.Join(problems, "; "))
		}
		out = append(out, Loaded{Catalogue: c, Source: s, Origin: o, Commit: res.Commit})
	}
	return out, nil
}
