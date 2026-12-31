package moon

import (
	"bytes"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/atlana-ai-hq/atlana-station/internal/i18n"
)

// Spec is a new moon, from `station new moon` flags. The flags and the file
// they make match `moons new <name>` in atlana-moons byte for byte; both
// repos keep testdata/new-moon/hello.yaml to hold them together.
type Spec struct {
	Name, Provider, Auth, Endpoint, Model, Purpose string
	Role                                           string // "" for no role
	Tasks, Channels                                []string
	Budget, MaxTokens                              int // 0: no budget; DefaultMaxTokens
}

// DefaultMaxTokens is the context window a new moon starts with.
const DefaultMaxTokens = 100000

// ErrExists means moon.yaml is already there and --force wasn't given.
var ErrExists = errors.New("exists")

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,40}$`)

// Problems lists what is wrong with the spec before anything is written.
func (s Spec) Problems() []string {
	var p []string
	if !namePattern.MatchString(s.Name) {
		p = append(p, i18n.T("the name uses 2-41 lowercase letters, digits and dashes, starting with a letter or digit"))
	}
	if s.Provider == "" {
		p = append(p, i18n.T("--provider is required"))
	}
	if strings.TrimSpace(s.Purpose) == "" {
		p = append(p, i18n.T("--purpose is required"))
	}
	if len(s.tasks()) == 0 {
		p = append(p, i18n.T("name at least one task with --task"))
	}
	if s.Provider == "local" {
		if u, err := url.Parse(s.Endpoint); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			p = append(p, i18n.T("--provider local needs --endpoint, the http(s) URL of an OpenAI-compatible server"))
		}
	} else if s.Endpoint != "" {
		p = append(p, i18n.T("--endpoint is only for --provider local"))
	}
	if s.Auth != "" && s.Auth != "subscription" && s.Auth != "api_key" {
		p = append(p, i18n.T("--auth is subscription or api_key"))
	}
	switch s.Role {
	case "", "worker", "orchestrator", "watcher":
	default:
		p = append(p, i18n.T("invalid_role: --role is worker, orchestrator or watcher"))
	}
	if s.Budget < 0 || s.MaxTokens < 0 {
		p = append(p, i18n.T("token counts can't be negative"))
	}
	return p
}

func (s Spec) tasks() []string {
	out := []string{}
	for _, t := range s.Tasks {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// moonYAML is the field order moons writes (moonspec.Marshal).
type moonYAML struct {
	APIVersion string   `yaml:"apiVersion"`
	Name       string   `yaml:"name"`
	Provider   string   `yaml:"provider"`
	Auth       string   `yaml:"auth,omitempty"`
	Endpoint   string   `yaml:"endpoint,omitempty"`
	Model      string   `yaml:"model,omitempty"`
	Role       string   `yaml:"role,omitempty"`
	Context    ctxYAML  `yaml:"context"`
	Goals      goals    `yaml:"goals"`
	Channels   []string `yaml:"channels,omitempty"`
	Budget     *budget  `yaml:"budget,omitempty"`
}

type ctxYAML struct {
	MaxTokens int `yaml:"max_tokens"`
}

type goals struct {
	Purpose string   `yaml:"purpose"`
	Tasks   []string `yaml:"tasks"`
}

type budget struct {
	MaxTokensPerSession int `yaml:"max_tokens_per_session"`
}

// Render is the moon.yaml for the spec.
func Render(s Spec) ([]byte, error) {
	y := moonYAML{APIVersion: "moons/v1", Name: s.Name, Provider: s.Provider, Model: s.Model, Role: s.Role,
		Context: ctxYAML{MaxTokens: DefaultMaxTokens}, Goals: goals{Purpose: s.Purpose, Tasks: s.tasks()},
		Channels: s.Channels}
	if s.MaxTokens > 0 {
		y.Context.MaxTokens = s.MaxTokens
	}
	if s.Provider == "local" {
		y.Endpoint = s.Endpoint
	} else if s.Auth == "api_key" { // subscription is the default and is left out
		y.Auth = s.Auth
	}
	if s.Budget > 0 {
		y.Budget = &budget{MaxTokensPerSession: s.Budget}
	}
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(y); err != nil {
		return nil, err
	}
	return b.Bytes(), enc.Close()
}

// Create writes <dir>/<name>/moon.yaml. The file is checked in a temp folder
// first; nothing is left behind when it fails.
func Create(dir string, s Spec, force bool) (string, []Issue, error) {
	target := filepath.Join(dir, s.Name)
	file := filepath.Join(target, FileName)
	if _, err := os.Stat(file); err == nil && !force {
		return file, nil, ErrExists
	}
	b, err := Render(s)
	if err != nil {
		return "", nil, err
	}
	tmp, err := os.MkdirTemp("", "atlana-new-moon-")
	if err != nil {
		return "", nil, err
	}
	defer os.RemoveAll(tmp)
	if err := os.WriteFile(filepath.Join(tmp, FileName), b, 0o644); err != nil {
		return "", nil, err
	}
	if _, issues := Check(tmp); len(issues) > 0 {
		for i := range issues {
			issues[i].File = file
		}
		return file, issues, nil
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		return "", nil, err
	}
	f, err := os.CreateTemp(target, ".moon-*.yaml")
	if err != nil {
		return "", nil, err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(b); err != nil {
		f.Close()
		return "", nil, err
	}
	if err := f.Close(); err != nil {
		return "", nil, err
	}
	if err := os.Chmod(f.Name(), 0o644); err != nil {
		return "", nil, err
	}
	return file, nil, os.Rename(f.Name(), file)
}
