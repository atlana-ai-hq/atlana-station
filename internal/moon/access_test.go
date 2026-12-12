package moon

import (
	"strings"
	"testing"
)

// Access (atlana-moons US-37).
func TestAccessValues(t *testing.T) {
	for access, valid := range map[string]bool{"read": true, "ask": true, "write": true, "bogus": false, "Write": false, `""`: false} {
		dir := t.TempDir()
		write(t, dir, map[string]string{"moon.yaml": base + "access: " + access + "\n"})
		_, issues := Check(dir)
		if valid && len(issues) > 0 {
			t.Errorf("%q: %v", access, issues)
		}
		if !valid && (len(issues) != 1 || !strings.Contains(issues[0].String(), "access")) {
			t.Errorf("%q: want one access issue, got %v", access, issues)
		}
	}
}

func TestAccessByRole(t *testing.T) {
	ok := map[string]map[string]bool{
		"":             {"read": true, "ask": true, "write": true},
		"worker":       {"read": true, "ask": true, "write": true},
		"watcher":      {"read": true},
		"orchestrator": {"read": true},
	}
	for role, allowed := range ok {
		for _, access := range []string{"read", "ask", "write"} {
			extra := "access: " + access + "\n"
			if role != "" {
				extra += "role: " + role + "\n"
			}
			dir := t.TempDir()
			write(t, dir, map[string]string{"moon.yaml": base + extra})
			_, issues := Check(dir)
			if allowed[access] && len(issues) > 0 {
				t.Errorf("role %q access %s: %v", role, access, issues)
			}
			if !allowed[access] && (len(issues) != 1 || issues[0].Field != "access") {
				t.Errorf("role %q access %s: want one access issue, got %v", role, access, issues)
			}
		}
	}
}

func TestAccessByProvider(t *testing.T) {
	head := "apiVersion: moons/v1\nname: moon-a\ncontext:\n  max_tokens: 60000\ngoals:\n  purpose: Reviews Go.\n  tasks: [review]\n"
	for _, c := range []struct {
		provider string
		can      string // the access levels it supports
	}{
		{"provider: claude\n", "read ask write"},
		{"provider: claude\nauth: subscription\n", "read ask write"},
		{"provider: claude\nauth: api_key\n", ""},
		{"provider: openai\n", "read write"},
		{"provider: openai\nauth: api_key\n", ""},
		{"provider: grok\n", ""},
		{"provider: opencode\n", ""},
		{"provider: gemini\n", ""},
		{"provider: openrouter\nauth: api_key\n", ""},
		{"provider: local\nendpoint: http://localhost:11434\n", ""},
	} {
		for _, access := range []string{"read", "ask", "write"} {
			dir := t.TempDir()
			write(t, dir, map[string]string{"moon.yaml": head + c.provider + "access: " + access + "\n"})
			_, issues := Check(dir)
			if strings.Contains(c.can, access) {
				if len(issues) > 0 {
					t.Errorf("%q %s: %v", c.provider, access, issues)
				}
				continue
			}
			if len(issues) != 1 || issues[0].Field != "access" {
				t.Errorf("%q %s: want one access issue, got %v", c.provider, access, issues)
				continue
			}
			if want := "claude"; !strings.Contains(issues[0].Message, want) {
				t.Errorf("%q %s: the message should name %s: %q", c.provider, access, want, issues[0].Message)
			}
		}
	}
}

func TestAccessChecksFallbacks(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, map[string]string{"moon.yaml": base + "access: ask\nfallback:\n  - model: claude-haiku-5-5\n  - provider: openai\n  - provider: grok\n"})
	_, issues := Check(dir)
	if len(issues) != 2 || issues[0].Field != "fallback.1" || issues[1].Field != "fallback.2" {
		t.Errorf("want fallback.1 and fallback.2 refused, got %v", issues)
	}
	if !strings.Contains(issues[0].Message, "claude") {
		t.Errorf("message should name claude: %q", issues[0].Message)
	}
}

func TestNoAccessIsUnchanged(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, map[string]string{"moon.yaml": "apiVersion: moons/v1\nname: moon-a\nprovider: grok\nrole: watcher\ncontext:\n  max_tokens: 60000\ngoals:\n  purpose: Reviews Go.\n  tasks: [review]\n"})
	if _, issues := Check(dir); len(issues) > 0 {
		t.Errorf("a moon without access must pass as before: %v", issues)
	}
}
