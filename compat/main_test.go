package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The sets are complete and pinned: a branch or "latest" would make a run
// today differ from the same run tomorrow.
func TestSetsArePinned(t *testing.T) {
	v, err := load()
	if err != nil {
		t.Fatal(err)
	}
	version, commit := regexp.MustCompile(`^v\d+\.\d+\.\d+$`), regexp.MustCompile(`^[0-9a-f]{40}$`)
	needs := map[string][]string{
		"pack": {"station", "basalto"}, "catalogue": {"station"}, "catalogue-refused": {"station"},
		"moons": {"station", "moons"}, "memory": {"moons", "basalto"},
		"refusals": {"station", "moons", "basalto"}, "rollback": {"station", "basalto"},
	}
	names := map[string]bool{}
	for _, s := range v.Sets {
		if names[s.Name] || s.Name == "" || s.Name == "all" || s.Name == "newest" {
			t.Errorf("bad or repeated set name %q", s.Name)
		}
		names[s.Name] = true
		for _, p := range products {
			if at := *s.version(p); at != "" && !version.MatchString(at) {
				t.Errorf("%s: %s %q isn't a release", s.Name, p, at)
			}
		}
		if s.Constellations != "" && !commit.MatchString(s.Constellations) {
			t.Errorf("%s: constellations %q isn't a full commit", s.Name, s.Constellations)
		}
		for _, c := range s.Checks {
			if checks[c] == nil {
				t.Errorf("%s: unknown check %q", s.Name, c)
			}
			for _, p := range needs[c] {
				if *s.version(p) == "" {
					t.Errorf("%s: the check %s needs a %s version", s.Name, c, p)
				}
				if c == "rollback" && !version.MatchString(s.BackTo[p]) {
					t.Errorf("%s: rollback needs an older %s", s.Name, p)
				}
			}
			if strings.HasPrefix(c, "catalogue") && s.Constellations == "" {
				t.Errorf("%s: the check %s needs a constellations commit", s.Name, c)
			}
		}
	}
	if v.Sets[0].Name != "current" {
		t.Error("the first set must be current: newest copies its checks")
	}
}

func TestDocHasTheVersions(t *testing.T) {
	v, err := load()
	if err != nil {
		t.Fatal(err)
	}
	doc, err := os.ReadFile("../docs/compatibility.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.ReplaceAll(string(doc), "\r\n", "\n"), table(v)) {
		t.Errorf("docs/compatibility.md doesn't have this table (go run ./compat --list):\n%s", table(v))
	}
	if !strings.Contains(string(doc), v.Verified) {
		t.Errorf("docs/compatibility.md doesn't have the date %s", v.Verified)
	}
}
