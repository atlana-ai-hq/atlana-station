package manifest

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

const validManifest = `apiVersion: atlana/v1
kind: Pack
name: demo
version: 1.2.3
description: Test pack.
modules:
  skills: [say-hi]
`

const validSkill = `---
name: say-hi
description: Says hi.
---
corpo
`

func newPack(t *testing.T, manifest, skill string) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, FileName), manifest)
	if skill != "" {
		writeFile(t, filepath.Join(dir, "skills", "say-hi", "SKILL.md"), skill)
	}
	return dir
}

func hasIssue(rep *Report, substr string) bool {
	for _, i := range rep.Issues {
		if strings.Contains(i.Message, substr) {
			return true
		}
	}
	return false
}

func TestLoadValid(t *testing.T) {
	p, rep, err := Load(newPack(t, validManifest, validSkill))
	if err != nil {
		t.Fatalf("want a valid pack, got %v: %v", err, rep.Issues)
	}
	if p.Name != "demo" || p.Version != "1.2.3" || p.Visibility != "public" {
		t.Fatalf("campos inesperados: %+v", p)
	}
	if got := p.Modules.Items(ModuleSkills); len(got) != 1 || got[0] != "say-hi" {
		t.Fatalf("skills = %v", got)
	}
}

func TestLoadSchemaErrors(t *testing.T) {
	cases := map[string]string{
		"apiVersion errada":  strings.Replace(validManifest, "atlana/v1", "atlana/v9", 1),
		"invalid name":       strings.Replace(validManifest, "name: demo", "name: Demo_Pack", 1),
		"version not semver": strings.Replace(validManifest, "1.2.3", "v1", 1),
		"campo desconhecido": validManifest + "foo: bar\n",
		"secret in env":      validManifest + "requires:\n  env: [\"API_KEY=abc\"]\n",
		"unknown module":     strings.Replace(validManifest, "skills: [say-hi]", "plugins: [x]", 1),
	}
	for name, m := range cases {
		t.Run(name, func(t *testing.T) {
			_, rep, err := Load(newPack(t, m, validSkill))
			if err != ErrInvalid {
				t.Fatalf("want ErrInvalid, got %v", err)
			}
			if !hasIssue(rep, "schema") {
				t.Fatalf("want a schema error, got %v", rep.Issues)
			}
		})
	}
}

func TestExtensionFieldsAllowed(t *testing.T) {
	if _, rep, err := Load(newPack(t, validManifest+"x-notes: livre\n", validSkill)); err != nil {
		t.Fatalf("campos x- deveriam ser aceitos: %v", rep.Issues)
	}
}

func TestLoadMissingSkill(t *testing.T) {
	_, rep, err := Load(newPack(t, validManifest, ""))
	if err != ErrInvalid || !hasIssue(rep, "doesn't exist") {
		t.Fatalf("want a missing skill, got %v %v", err, rep.Issues)
	}
}

func TestUndeclaredSkillIsWarning(t *testing.T) {
	dir := newPack(t, validManifest, validSkill)
	writeFile(t, filepath.Join(dir, "skills", "extra", "SKILL.md"), "---\nname: extra\ndescription: x\n---\n")
	_, rep, err := Load(dir)
	if err != nil {
		t.Fatalf("a warning shouldn't fail: %v", rep.Issues)
	}
	if !hasIssue(rep, "isn't in modules.skills") {
		t.Fatalf("want a warning, got %v", rep.Issues)
	}
}

func TestDeclaredModulesMustExist(t *testing.T) {
	m := validManifest + "  agents: [planner]\n  mcp: [registry]\n  rules: [AGENTS.md]\n"
	_, rep, err := Load(newPack(t, m, validSkill))
	if err != ErrInvalid {
		t.Fatalf("want ErrInvalid")
	}
	for _, want := range []string{"agents/planner.md", "mcp.json doesn't exist", `"AGENTS.md" doesn't exist`} {
		if !hasIssue(rep, want) {
			t.Errorf("missing error %q in %v", want, rep.Issues)
		}
	}
}

func TestRulesPathEscape(t *testing.T) {
	m := validManifest + "  rules: [\"../fora.md\"]\n"
	_, rep, _ := Load(newPack(t, m, validSkill))
	if !hasIssue(rep, "inside the pack") {
		t.Fatalf("want ../ blocked, got %v", rep.Issues)
	}
}

func TestSafeRel(t *testing.T) {
	for p, want := range map[string]bool{
		"a.md": true, "./run.sh": true, "a/../b.md": true, "..a/b": true,
		"": false, "..": false, "../a": false, "a/../../b": false, "/a": false, `..\a`: false, `a\b`: false,
	} {
		if safeRel(p) != want {
			t.Errorf("safeRel(%q) = %v", p, !want)
		}
	}
	if runtime.GOOS == "windows" && (safeRel("C:a") || safeRel("C:/a")) {
		t.Error("a path with a drive isn't inside the pack")
	}
}

func TestFind(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "packs", "a", FileName), "x")
	writeFile(t, filepath.Join(root, "packs", "b", FileName), "x")
	writeFile(t, filepath.Join(root, "testdata", "c", FileName), "x")
	got, err := Find(root)
	if err != nil || len(got) != 2 {
		t.Fatalf("Find = %v, %v", got, err)
	}
}

func TestParseModule(t *testing.T) {
	if _, err := ParseModule("skills"); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseModule("plugins"); err == nil {
		t.Fatal("want an error")
	}
}

func TestTargetsAllows(t *testing.T) {
	tg := Targets{Exclude: []string{"codex"}}
	if tg.Allows("codex") || !tg.Allows("cursor") {
		t.Fatal("exclude not honored")
	}
	tg = Targets{Include: []string{"claude"}}
	if !tg.Allows("claude") || tg.Allows("cursor") {
		t.Fatal("include not honored")
	}
}

// The packs checked into the repo must always be valid.
func TestRepoPacksAreValid(t *testing.T) {
	dirs, err := Find(filepath.Join("..", "..", "packs"))
	if err != nil {
		t.Fatal(err)
	}
	if len(dirs) == 0 {
		t.Fatal("no pack found in packs/")
	}
	for _, d := range dirs {
		if _, rep, err := Load(d); err != nil {
			t.Errorf("%s: %v %v", d, err, rep.Issues)
		}
	}
}

func TestMCPSecretsAreOnlyReferences(t *testing.T) {
	m := validManifest + "  mcp: [ok, leak, remote, both]\nrequires:\n  env: [TOKEN]\n"
	dir := newPack(t, m, validSkill)
	writeFile(t, filepath.Join(dir, "mcp.json"), `{"mcpServers": {
  "ok": {"command": "npx", "env": {"TOKEN": "${TOKEN}", "OTHER": "${UNDECLARED}"}},
  "leak": {"command": "npx", "env": {"TOKEN": "sk-123"}},
  "remote": {"url": "https://x", "headers": {"Authorization": "Bearer ${TOKEN}", "X-Key": "abc"}},
  "both": {"command": "a", "url": "b"}
}}`)
	_, rep, _ := Load(dir)
	for _, want := range []string{
		"mcpServers.leak.env.TOKEN: use only a variable reference",
		"mcpServers.remote.headers.X-Key: use only a variable reference",
		"mcpServers.both: needs exactly one of command and url",
		"uses ${UNDECLARED}, which isn't in requires.env",
	} {
		if !hasIssue(rep, want) {
			t.Errorf("missing %q: %+v", want, rep.Issues)
		}
	}
	if hasIssue(rep, "mcpServers.ok.env.TOKEN") || hasIssue(rep, "Authorization") {
		t.Errorf("valid references shouldn't produce errors: %+v", rep.Issues)
	}
}

func TestSubagentValidation(t *testing.T) {
	m := validManifest + "  agents: [planner, bad]\n"
	dir := newPack(t, m, validSkill)
	writeFile(t, filepath.Join(dir, "agents", "planner.md"), "---\nname: planner\ndescription: Plans.\ntools: [read, search, shell:readonly]\nmodel: fast\n---\n\nYou plan.\n")
	writeFile(t, filepath.Join(dir, "agents", "bad.md"), "---\nname: other\ndescription: \"\"\ntools: [teleport]\nmodel: huge\n---\n")
	p, rep, _ := Load(dir)
	for _, want := range []string{`name "other" must match`, "description is required", `unknown tool "teleport"`, `invalid model "huge"`, "body (the subagent's prompt) is empty"} {
		if !hasIssue(rep, want) {
			t.Errorf("missing %q: %+v", want, rep.Issues)
		}
	}
	if hasIssue(rep, "planner.md") {
		t.Errorf("planner is valid: %+v", rep.Issues)
	}
	s, err := p.Subagent("planner")
	if err != nil || s.Model != "fast" || s.Body != "You plan.\n" || len(s.Tools) != 3 {
		t.Fatalf("subagent: %+v %v", s, err)
	}
}

func TestHookValidation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("hooks are shell scripts, which Windows can't run")
	}
	m := validManifest + "  hooks: [guard, bad]\n"
	dir := newPack(t, m, validSkill)
	writeFile(t, filepath.Join(dir, "hooks", "guard", "hook.yaml"), "name: guard\nevent: pre_tool\nmatch:\n  tool: [edit, write]\n  path: [\".plan/**\"]\nrun: ./run.sh\nfallback: rule\n")
	writeFile(t, filepath.Join(dir, "hooks", "guard", "run.sh"), "#!/bin/sh\nexit 0\n")
	os.Chmod(filepath.Join(dir, "hooks", "guard", "run.sh"), 0o755)
	writeFile(t, filepath.Join(dir, "hooks", "guard", "rule.md"), "Don't edit .plan/.\n")
	writeFile(t, filepath.Join(dir, "hooks", "bad", "hook.yaml"), "name: bad\nevent: stop\nmatch:\n  tool: [fly]\nrun: ../escape.sh\ntimeout: 99\nfallback: rule\ninput: verbatim\n")
	_, rep, _ := Load(dir)
	for _, want := range []string{`invalid match.tool "fly"`, "match only applies to pre_tool", `run "../escape.sh"`, "timeout must", "fallback: rule needs hooks/bad/rule.md", `invalid input "verbatim"`} {
		if !hasIssue(rep, want) {
			t.Errorf("missing %q: %+v", want, rep.Issues)
		}
	}
	for _, is := range rep.Issues {
		if strings.Contains(is.File, "guard") {
			t.Errorf("guard is valid: %v", is)
		}
	}

	writeFile(t, filepath.Join(dir, "hooks", "guard", "hook.yaml"), "name: guard\nevent: post_tool_failure\nmatch:\n  tool: [shell]\nrun: ./run.sh\ninput: raw\nfallback: rule\n")
	if _, rep, _ := Load(dir); hasIssueIn(rep, "guard") {
		t.Errorf("raw post_tool_failure hook is valid: %+v", rep.Issues)
	}
	writeFile(t, filepath.Join(dir, "hooks", "guard", "hook.yaml"), "name: guard\nevent: session_end\nrun: ./run.sh\ninput: raw\nfallback: rule\n")
	if _, rep, _ := Load(dir); hasIssueIn(rep, "guard") {
		t.Errorf("session_end hook is valid: %+v", rep.Issues)
	}

	writeFile(t, filepath.Join(dir, "hooks", "guard", "run.sh"), "#!/bin/sh\n")
	os.Chmod(filepath.Join(dir, "hooks", "guard", "run.sh"), 0o644)
	if _, rep, _ := Load(dir); !hasIssue(rep, "must be executable") {
		t.Error("run without +x should fail")
	}
}

func TestTemplateIsValidAndUsesEveryModule(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("hooks are shell scripts, which Windows can't run")
	}
	p, rep, err := Load(filepath.Join("..", "..", "templates", "pack"))
	if err != nil {
		t.Fatalf("the template must pass validate: %v %v", err, rep.Issues)
	}
	if len(rep.Issues) != 0 {
		t.Errorf("the template must have no warnings: %v", rep.Issues)
	}
	for _, m := range []Module{ModuleRules, ModuleSkills, ModuleAgents, ModuleHooks} {
		if len(p.Modules.Items(m)) == 0 {
			t.Errorf("the template should show %s", m)
		}
	}
	if _, err := p.MCPServers(); err != nil {
		t.Errorf("the template's mcp.json: %v", err)
	}
}

func TestLegacyAPIVersionWarns(t *testing.T) {
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "atlana.yaml"), []byte("apiVersion: atlana/v1alpha1\nkind: Pack\nname: old\nversion: 0.1.0\ndescription: Old.\n"), 0o644)
	_, rep, err := Load(d)
	if err != nil {
		t.Fatalf("v1alpha1 is still accepted: %v %v", err, rep.Issues)
	}
	if len(rep.Issues) != 1 || !rep.Issues[0].Warning || !strings.Contains(rep.Issues[0].Message, "deprecated") {
		t.Fatalf("want a warning: %v", rep.Issues)
	}
	os.WriteFile(filepath.Join(d, "atlana.yaml"), []byte("apiVersion: atlana/v2\nkind: Pack\nname: old\nversion: 0.1.0\ndescription: Old.\n"), 0o644)
	if _, _, err := Load(d); err == nil {
		t.Fatal("v2 doesn't exist")
	}
}

func TestCommandValidation(t *testing.T) {
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "atlana.yaml"), []byte("apiVersion: atlana/v1\nkind: Pack\nname: cmds\nversion: 0.1.0\ndescription: Commands.\nmodules:\n  commands: [ok, pos, bad, empty]\n"), 0o644)
	os.MkdirAll(filepath.Join(d, "commands"), 0o755)
	os.WriteFile(filepath.Join(d, "commands", "ok.md"), []byte("---\ndescription: Ok.\nargument-hint: \"[x]\"\n---\n\nDo $ARGUMENTS.\n"), 0o644)
	os.WriteFile(filepath.Join(d, "commands", "pos.md"), []byte("---\ndescription: Positional.\n---\nUse $1 and $2.\n"), 0o644)
	os.WriteFile(filepath.Join(d, "commands", "bad.md"), []byte("no frontmatter\n"), 0o644)
	os.WriteFile(filepath.Join(d, "commands", "empty.md"), []byte("---\ndescription: \"\"\nextra: 1\n---\n"), 0o644)
	_, rep, err := Load(d)
	if err == nil {
		t.Fatal("want errors")
	}
	var errs, warns []string
	for _, is := range rep.Issues {
		if is.Warning {
			warns = append(warns, is.String())
		} else {
			errs = append(errs, is.String())
		}
	}
	got := strings.Join(errs, "\n")
	if len(errs) != 2 || !strings.Contains(got, "bad.md") || !strings.Contains(got, "empty.md") {
		t.Errorf("erros: %v", errs)
	}
	if len(warns) != 1 || !strings.Contains(warns[0], "pos.md") {
		t.Errorf("avisos: %v", warns)
	}
	c, err := ParseCommand(filepath.Join(d, "commands", "ok.md"), "ok")
	if err != nil || c.Description != "Ok." || c.ArgumentHint != "[x]" || c.Body != "Do $ARGUMENTS.\n" {
		t.Fatalf("%+v %v", c, err)
	}
}

func hasIssueIn(rep *Report, file string) bool {
	for _, is := range rep.Issues {
		if strings.Contains(is.File, file) {
			return true
		}
	}
	return false
}
