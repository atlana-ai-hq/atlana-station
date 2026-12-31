package mcpserver

import (
	"errors"
	"fmt"
	"strings"
)

// tool maps an MCP tool to atlana command-line arguments.
type tool struct {
	Name        string
	Description string
	Properties  map[string]prop
	Required    []string
	build       func(a map[string]string) []string
}

type prop struct {
	Type        string `json:"type"`
	Description string `json:"description"`
}

var tools = []tool{
	{
		Name:        "doctor",
		Description: "Detect which AI agents are installed on this machine and which pack modules each adapter supports.",
		build:       func(map[string]string) []string { return []string{"doctor"} },
	},
	{
		Name:        "validate",
		Description: "Validate Atlana packs (atlana.yaml against the schema, plus every SKILL.md) under a path.",
		Properties: map[string]prop{
			"path": {"string", "Pack or folder of packs to validate. Default: the server's working directory."},
		},
		build: func(a map[string]string) []string { return withOptional([]string{"validate"}, a["path"]) },
	},
	{
		Name:        "status",
		Description: "Show the packs atlana installed (from atlana.lock) and whether any installed file was edited since.",
		build:       func(map[string]string) []string { return []string{"status"} },
	},
	{
		Name: "plan_install",
		Description: "Preview the plan for installing a pack (same as `station install --dry-run`): which files would be " +
			"created, updated or left alone in each agent. Never applies it. Remote github: sources are fetched into " +
			"the ~/.cache/atlana cache to be read.",
		Properties: map[string]prop{
			"pack":  {"string", "Local path, github:owner/repo//path@ref, or <registry-name>//path@ref."},
			"agent": {"string", "Comma-separated agent ids (see doctor). Default: the detected agents."},
			"only":  {"string", "Comma-separated modules: rules,skills,agents,hooks,commands,mcp. Hooks are planned only when listed."},
			"scope": {"string", "user (default) or project."},
		},
		Required: []string{"pack"},
		build: func(a map[string]string) []string {
			args := []string{"install", a["pack"], "--dry-run"}
			for _, f := range []string{"agent", "only", "scope"} {
				if a[f] != "" {
					args = append(args, "--"+f, a[f])
				}
			}
			return args
		},
	},
	{
		Name:        "plan_uninstall",
		Description: "Preview what `station uninstall` would remove for a pack recorded in atlana.lock. Never applies it.",
		Properties: map[string]prop{
			"pack":  {"string", "Pack name as shown by status."},
			"agent": {"string", "Comma-separated agent ids. Default: every agent the pack is installed in."},
			"scope": {"string", "user (default) or project."},
		},
		Required: []string{"pack"},
		build: func(a map[string]string) []string {
			args := []string{"uninstall", a["pack"], "--dry-run"}
			for _, f := range []string{"agent", "scope"} {
				if a[f] != "" {
					args = append(args, "--"+f, a[f])
				}
			}
			return args
		},
	},
	{
		Name:        "registry_list",
		Description: "List the projects in the local Hub registry (hub.yaml). Private ones appear only when the user's git can reach them.",
		build:       func(map[string]string) []string { return []string{"registry", "list", "--json"} },
	},
	{
		Name: "scan",
		Description: "Check a folder for private names (the user's local list) and private packs before publishing. " +
			"Reports only where a match is, never the name itself.",
		Properties: map[string]prop{
			"path": {"string", "Folder to scan. Default: the server's working directory."},
		},
		build: func(a map[string]string) []string { return withOptional([]string{"scan"}, a["path"]) },
	},
}

func withOptional(args []string, v string) []string {
	if v != "" {
		args = append(args, v)
	}
	return args
}

func findTool(name string) (tool, bool) {
	for _, t := range tools {
		if t.Name == name {
			return t, true
		}
	}
	return tool{}, false
}

// args checks the call's arguments and turns them into command-line arguments.
func (t tool) args(raw map[string]any) ([]string, error) {
	a := map[string]string{}
	for k, v := range raw {
		if _, ok := t.Properties[k]; !ok {
			return nil, fmt.Errorf("unknown argument %q for %s", k, t.Name)
		}
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("argument %q must be a string", k)
		}
		s = strings.TrimSpace(s)
		// A value starting with "-" would be read as a flag by the command.
		if strings.HasPrefix(s, "-") {
			return nil, fmt.Errorf("argument %q can't start with \"-\"", k)
		}
		a[k] = s
	}
	for _, r := range t.Required {
		if a[r] == "" {
			return nil, errors.New("missing required argument " + r)
		}
	}
	return t.build(a), nil
}

func toolList() []map[string]any {
	out := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		props := t.Properties
		if props == nil {
			props = map[string]prop{}
		}
		schema := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
		if len(t.Required) > 0 {
			schema["required"] = t.Required
		}
		out = append(out, map[string]any{
			"name":        t.Name,
			"description": t.Description,
			"inputSchema": schema,
			"annotations": map[string]any{"readOnlyHint": true},
		})
	}
	return out
}
