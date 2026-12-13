// Package moon validates moon folders (moon.yaml) in the atlana-moons
// format, so catalogues of shared moons can be checked with public tools.
// The checks match `moons validate` for one moon: the moons/v1 schema, the
// provider rules, and that skills, scripts and pack MCP servers it names
// exist inside the folder. Whether its channels are declared depends on the
// project it is installed into, so that is left to moons.
package moon

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
	"gopkg.in/yaml.v3"

	"github.com/atlana-ai-hq/atlana-station/internal/i18n"
	"github.com/atlana-ai-hq/atlana-station/internal/manifest"
	"github.com/atlana-ai-hq/atlana-station/spec"
)

// FileName is the moon file.
const FileName = "moon.yaml"

// Moon is the part of moon.yaml the checks need.
type Moon struct {
	APIVersion string `yaml:"apiVersion"`
	Name       string `yaml:"name"`
	Provider   string `yaml:"provider"`
	Auth       string `yaml:"auth"`
	Endpoint   string `yaml:"endpoint"`
	Role       string `yaml:"role"`
	Access     string `yaml:"access"`
	Fallback   []struct {
		Provider string `yaml:"provider"`
		Auth     string `yaml:"auth"`
		Endpoint string `yaml:"endpoint"`
	} `yaml:"fallback"`
	Skills  []string `yaml:"skills"`
	Scripts []struct {
		Name string `yaml:"name"`
		Run  string `yaml:"run"`
	} `yaml:"scripts"`
	Tools struct {
		MCP []struct {
			Server  string `yaml:"server"`
			Pack    string `yaml:"pack"`
			Command string `yaml:"command"`
		} `yaml:"mcp"`
	} `yaml:"tools"`
	Memory *struct {
		Mode      string `yaml:"mode"`
		Namespace string `yaml:"namespace"`
	} `yaml:"memory"`
}

// Issue is one problem, with the field it is about ("" for the file).
type Issue struct {
	File, Field, Message string
}

func (i Issue) String() string {
	if i.Field == "" {
		return i.File + ": " + i.Message
	}
	return i.File + ": " + i.Field + ": " + i.Message
}

var (
	printer    = message.NewPrinter(language.English)
	schemaOnce sync.Once
	schema     *jsonschema.Schema
	schemaErr  error
)

func moonSchema() (*jsonschema.Schema, error) {
	schemaOnce.Do(func() {
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(spec.MoonSchema))
		if err != nil {
			schemaErr = err
			return
		}
		c := jsonschema.NewCompiler()
		if err := c.AddResource("moon.schema.json", doc); err != nil {
			schemaErr = err
			return
		}
		schema, schemaErr = c.Compile("moon.schema.json")
	})
	return schema, schemaErr
}

// Check validates the moon in dir. It never writes.
func Check(dir string) (Moon, []Issue) {
	file := filepath.Join(dir, FileName)
	var issues []Issue
	add := func(field, msg string) { issues = append(issues, Issue{file, field, msg}) }
	var m Moon
	raw, err := os.ReadFile(file)
	if err != nil {
		add("", i18n.T("no moon.yaml here"))
		return m, issues
	}
	sch, err := moonSchema()
	if err != nil {
		add("", err.Error())
		return m, issues
	}
	var doc any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		add("", i18n.Sprintf("invalid YAML: %v", err))
		return m, issues
	}
	if doc == nil {
		doc = map[string]any{}
	}
	b, err := json.Marshal(doc)
	if err != nil {
		add("", i18n.Sprintf("can't be represented as JSON: %v", err))
		return m, issues
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		add("", i18n.Sprintf("can't be represented as JSON: %v", err))
		return m, issues
	}
	if err := sch.Validate(inst); err != nil {
		var ve *jsonschema.ValidationError
		if errors.As(err, &ve) {
			for _, leaf := range leaves(ve) {
				add(strings.Join(leaf.InstanceLocation, "."), leaf.ErrorKind.LocalizedString(printer))
			}
		} else {
			add("", err.Error())
		}
	}
	_ = yaml.Unmarshal(raw, &m)

	// Provider rules (US-15, US-22 and US-23 in atlana-moons), for the moon's
	// model and each backup model. A backup without provider uses the moon's.
	providerRules("", m.Provider, m.Auth, m.Endpoint, add)
	for i, f := range m.Fallback {
		p, auth, endpoint := f.Provider, f.Auth, f.Endpoint
		if p == "" {
			p = m.Provider
			if endpoint == "" && p == "local" {
				endpoint = m.Endpoint
			}
		}
		providerRules(fmt.Sprintf("fallback.%d.", i), p, auth, endpoint, add)
	}

	for i, s := range m.Skills {
		field := fmt.Sprintf("skills.%d", i)
		p, err := inside(dir, s)
		if err != nil {
			add(field, err.Error())
			continue
		}
		if fi, err := os.Stat(p); err != nil || !fi.IsDir() {
			add(field, i18n.Sprintf("skill %q not found", s))
			continue
		}
		for _, is := range manifest.ValidateSkill(p) {
			if !is.Warning {
				add(field, is.Message)
			}
		}
	}
	for i, srv := range m.Tools.MCP {
		if srv.Pack == "" {
			continue
		}
		field := fmt.Sprintf("tools.mcp.%d.pack", i)
		if srv.Command != "" {
			add(field, i18n.T("give either command or pack, not both"))
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, "packs", srv.Pack, "mcp.json"))
		if err != nil {
			add(field, i18n.Sprintf("pack %q isn't installed in this moon (run `moons add <source> --to <moon>`)", srv.Pack))
			continue
		}
		var mj struct {
			MCPServers map[string]struct {
				Command string `json:"command"`
			} `json:"mcpServers"`
		}
		if err := json.Unmarshal(b, &mj); err != nil {
			add(field, i18n.Sprintf("pack %q has an invalid mcp.json: %v", srv.Pack, err))
			continue
		}
		if def, ok := mj.MCPServers[srv.Server]; !ok || def.Command == "" {
			add(field, i18n.Sprintf("pack %q has no MCP server %q", srv.Pack, srv.Server))
		}
	}
	accessRules(m, add)
	// The schema rejects these too; this says why in plain words.
	if m.Memory != nil && m.Memory.Namespace == "shared" {
		add("memory.namespace", i18n.T("the namespace shared is reserved; use mode: shared to write to it"))
	}
	names := map[string]bool{}
	for i, s := range m.Scripts {
		if names[s.Name] {
			add(fmt.Sprintf("scripts.%d.name", i), i18n.Sprintf("duplicate script name %q", s.Name))
		}
		names[s.Name] = true
		prog := scriptProgram(s.Run)
		if prog == "" {
			continue
		}
		field := fmt.Sprintf("scripts.%d.run", i)
		p, err := inside(dir, prog)
		if err != nil {
			add(field, err.Error())
			continue
		}
		if fi, err := os.Stat(p); err != nil || fi.IsDir() {
			add(field, i18n.Sprintf("script %q not found", prog))
		}
	}
	return m, issues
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

// scriptProgram is the file a script runs ("" for `sh -c ...`).
func scriptProgram(run string) string {
	f := strings.Fields(run)
	if len(f) == 0 {
		return ""
	}
	if len(f) >= 2 && (f[0] == "sh" || f[0] == "bash") && f[1] == "-c" {
		return ""
	}
	return f[0]
}

// inside resolves rel in dir, refusing paths (or links) that leave it.
func inside(dir, rel string) (string, error) {
	if filepath.IsAbs(rel) {
		return "", i18n.Errorf("path %q must be relative to the moon folder", rel)
	}
	p := filepath.Join(dir, rel)
	if !within(dir, p) {
		return "", i18n.Errorf("path %q is outside the moon folder", rel)
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return p, nil
	}
	if real, err := filepath.EvalSymlinks(p); err == nil && !within(realDir, real) {
		return "", i18n.Errorf("path %q leaves the moon folder through a symbolic link", rel)
	}
	return p, nil
}

func within(dir, p string) bool {
	r, err := filepath.Rel(dir, p)
	return err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator))
}

// providerRules checks what the schema can't say: a local model needs an
// endpoint and no auth, other providers take no endpoint, and OpenRouter
// takes an API key only.
func providerRules(prefix, provider, auth, endpoint string, add func(field, msg string)) {
	if provider == "local" {
		if endpoint == "" {
			add(prefix+"endpoint", i18n.T("a local moon needs `endpoint:`, the URL of an OpenAI-compatible server (for example http://localhost:11434)"))
		}
		if auth != "" && auth != "local" {
			add(prefix+"auth", i18n.T("a local moon takes no `auth:`; leave it out"))
		}
		return
	}
	if endpoint != "" {
		add(prefix+"endpoint", i18n.Sprintf("`endpoint:` is only for `provider: local`, not %s", provider))
	}
	if auth == "local" {
		add(prefix+"auth", i18n.Sprintf("`auth: local` is only for `provider: local`, not %s", provider))
	}
	if provider == "openrouter" && auth != "" && auth != "api_key" {
		add(prefix+"auth", i18n.T("OpenRouter needs an API key: use `auth: api_key` or leave auth out"))
	}
}

// accessLevels is what each provider's subscription CLI can do with access
// (atlana-moons US-37): claude asks through its permission prompt tool,
// Codex (openai) has a sandbox but no prompt. API keys and other providers
// are chat only.
var accessLevels = map[string][]string{
	"claude": {"read", "ask", "write"},
	"openai": {"read", "write"},
}

// accessProviders names the providers that can do level, for the message.
func accessProviders(level string) []string {
	var out []string
	for _, p := range []string{"claude", "openai"} {
		if slices.Contains(accessLevels[p], level) {
			out = append(out, p)
		}
	}
	return out
}

// canAccess reports whether provider with auth (empty is a subscription)
// can do level.
func canAccess(provider, auth, level string) bool {
	if auth != "" && auth != "subscription" {
		return false
	}
	return slices.Contains(accessLevels[provider], level)
}

// accessRules checks access against the role and every model the moon may
// run on: write only for a worker (the default role), a watcher or an
// orchestrator at most read, and only what the provider's CLI can do.
func accessRules(m Moon, add func(field, msg string)) {
	level := m.Access
	if level != "read" && level != "ask" && level != "write" {
		return // absent, or already refused by the schema
	}
	switch role := m.Role; {
	case level == "write" && role != "" && role != "worker":
		add("access", i18n.Sprintf("`access: write` is only for a worker, not a %s; use read or ask", role))
	case level == "ask" && (role == "watcher" || role == "orchestrator"):
		add("access", i18n.Sprintf("a %s may only read: use `access: read` or leave it out", role))
	}
	check := func(field, provider, auth string) {
		if canAccess(provider, auth, level) {
			return
		}
		can := strings.Join(accessProviders(level), ", ")
		if slices.Contains(accessLevels[provider], level) { // right provider, wrong auth
			add(field, i18n.Sprintf("`access: %s` works only through a subscription CLI (%s), not auth %s", level, can, auth))
			return
		}
		add(field, i18n.Sprintf("%s can't do `access: %s`; use a subscription of %s, or leave access out", provider, level, can))
	}
	check("access", m.Provider, m.Auth)
	for i, f := range m.Fallback {
		p, auth := f.Provider, f.Auth
		if p == "" {
			p = m.Provider
			if auth == "" {
				auth = m.Auth
			}
		}
		check(fmt.Sprintf("fallback.%d", i), p, auth)
	}
}
