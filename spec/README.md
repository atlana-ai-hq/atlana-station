# Atlana specification v1

> `apiVersion: atlana/v1` · status: **stable**. Breaking changes only in an `atlana/v2`. `atlana/v1alpha1` (same format) is still accepted, with a warning ([ADR 0008](../docs/adr/0008-apiversion-v1.md)). Leia em [português](README.pt-BR.md).

The Atlana format is a **thin** layer on top of open standards. The main rule: **don't invent a format where a standard already exists**.

| Content | Standard used | Status |
|---|---|---|
| Skills | [Agent Skills](https://agentskills.io/specification) (`SKILL.md`), unchanged | validated and installed (Cursor, Claude Code, Codex, Antigravity, Crush, OpenCode; exported for Grok Bot) |
| Rules | `AGENTS.md` and other `.md` files (source), in atlana's own files per agent | validated and installed (Claude Code, Cursor, Codex, OpenCode, Antigravity) |
| MCP | `mcp.json` in the Agent Plugins format (`mcpServers`) | validated (keys and secrets) and installed by merge (Claude Code, Cursor, Codex, OpenCode, Antigravity) |
| Subagents | Atlana format (`agents/<name>.md`) | validated and installed (Claude Code, OpenCode, Antigravity, Cursor, Codex) |
| Hooks | Atlana format (`hooks/<name>/hook.yaml`) | validated and installed (Claude Code, OpenCode, Antigravity); fallback in the others |
| Commands | Atlana format (`commands/<name>.md`) | validated and installed (Claude Code, Cursor, OpenCode, Antigravity) |

## 1. Pack

The unit of distribution is the **pack**: a directory with an `atlana.yaml` at its root.

```
packs/<name>/
├── atlana.yaml                # manifest (required)
├── AGENTS.md                  # rules (optional)
├── skills/<name>/SKILL.md     # Agent Skills
├── agents/<name>.md           # subagents
├── hooks/<name>/hook.yaml     # hooks + script
├── commands/<name>.md         # slash commands
└── mcp.json                   # MCP servers
```

## 2. `atlana.yaml`

Schema: [`schemas/atlana.schema.json`](schemas/atlana.schema.json) (JSON Schema 2020-12). The CLI embeds **this same file**, so the published schema and the one it validates against never diverge.

```yaml
apiVersion: atlana/v1          # required
kind: Pack                     # required
name: hello                    # required; Agent Skills name rules
version: 0.1.0                 # required; SemVer 2.0
description: What the pack does. # required; 1-1024 characters
license: MIT
visibility: public             # public | private
authors: [atlana-ai-hq]

modules:                       # each module can be installed on its own (--only)
  rules: [AGENTS.md]           # paths relative to the pack
  skills: [conventional-commit-message]
  agents: []
  hooks: []
  commands: []
  mcp: []                      # keys of mcp.json → mcpServers

requires:
  packs: [other-pack@^1]
  bins: [git]
  env: [GITHUB_TOKEN]          # variable NAMES only; never values

targets:
  include: []                  # empty = every agent
  exclude: [grok]
  overrides: {}                # per-agent adjustments (reserved)
```

Extra rules (checked by the CLI, beyond the schema):

- Unknown top-level fields are an error. Use the `x-` prefix for extensions.
- Every item in `modules` must exist in the pack (`skills/<n>/SKILL.md`, `agents/<n>.md`, `hooks/<n>/hook.yaml`, `commands/<n>.md`, a key in `mcp.json`).
- `rules` paths must be relative and stay inside the pack.
- A directory in `skills/` that isn't in `modules.skills` produces a **warning** (it isn't installed).

## 3. Skills

They follow the Agent Skills spec with no extensions:

- `name`: required, 1-64 characters `a-z`, `0-9` and `-`, with no leading, trailing or double hyphen, and **equal to the directory name**.
- `description`: required, 1-1024 characters.
- Optional: `license`, `compatibility` (≤ 500), `metadata` (text → text map), `allowed-tools` (text).
- Other fields produce a warning: some agents accept extras, but they aren't portable.

## 4. Hooks

```yaml
name: protect-plan-files     # equal to the hooks/<name>/ directory
event: pre_tool              # pre_tool | post_tool | post_tool_failure | prompt_submit | session_start | stop | session_end
match:                       # only in pre_tool, post_tool and post_tool_failure; empty = everything
  tool: [edit, write]        # shell | edit | write | read | mcp
  path: [".plan/**"]         # globs relative to the project (*, ?, **)
run: ./run.sh                # relative to the hook, executable; gets the normalized JSON on stdin
timeout: 10                  # 1 to 60 seconds (default 30)
fallback: rule               # agent without hooks: rule (uses the rule.md next to it) | skip (default) | fail
input: normalized            # normalized (default) | raw: the agent's own payload, unchanged
```

The script gets `{"event","agent","tool","path","command","prompt","cwd"}` on stdin. **Exit 2 denies the action**, and stderr becomes the reason shown to the agent; any other error or a timeout only produces a warning. Stdout is discarded.

With `input: raw` the script gets the agent's own payload instead, byte for byte (for Claude Code, its hook JSON with `session_id`, `tool_response` and so on). Use it for tools that need fields the normalized JSON drops, such as session recorders; the script then depends on that agent's format. `match` still works, on the normalized fields. `post_tool_failure` and `session_end` exist only in Claude Code (`PostToolUseFailure`, `SessionEnd`); other agents skip them with a note in the plan (ADR 0021).

**Hooks are never installed silently.** An `install` without `--only` skips the hooks with a warning; you need `--only hooks`, and the plan says what will run.

## 5. Subagents

```markdown
---
name: planner                           # equal to the file name agents/<name>.md
description: Runs planning in an isolated context.
tools: [read, search, shell:readonly]   # read | search | edit | write | shell | shell:readonly | web | mcp
model: inherit                          # inherit (default) | fast | smart
---

The subagent's prompt (required).
```

Without `tools`, the subagent inherits every tool. A tool with no safe equivalent in the agent is left out, with a warning. If none is left, the subagent isn't installed, because in the agent an empty list means "all".

## 6. Installation guarantees

Every implementation of the CLI must honor:

1. **Plan before applying.** `install` and `uninstall` show every file they'll create, update or remove. `--dry-run` stops there; without a terminal, they apply only with `--yes`.
2. **Never overwrite what isn't Atlana's.** An existing file is only updated if `atlana.lock` says it's ours **and** the hash matches (nobody edited it). Otherwise it's a conflict and nothing is written.
3. **Lockfile.** `~/.config/atlana/atlana.lock` (`user` scope, honors `XDG_CONFIG_HOME`) or `./atlana.lock` (`project` scope), with pack, version, source, agent, module and the `sha256` of each file. Items kept inside files that aren't Atlana's (MCP servers) go in `keys`: path, name and the `sha256` of the normalized value.
4. **Exact uninstall.** It removes only files from the lock whose hash still matches. Edited files are kept, with a warning. An agent config that didn't exist before atlana merged an item into it is listed in the lock's `created`, and uninstall, or an update that takes out its last item, deletes it once nothing but empty containers is left (a file the user added their own settings to stays). An update removes what left the pack by the same rules, including modules the new version no longer declares. An item with several owners (packs or agents) is removed only with the last one, and owners leaving in the same plan don't count; when one owner updates it, the lock records the new `sha256` for all of them.
5. **Secrets are never written.** Manifests list variable names, and in `mcp.json` the values of `env` and `headers` can only be `${NAME}` (headers also accept `Bearer ${NAME}`). A literal value is an error in `validate`.
6. **Non-destructive merge.** Agent configs are edited one server at a time; the other keys and servers stay as they were. If the file changed between the plan and the apply, nothing is written.
7. **Concurrency.** Only one process changes a scope at a time. Commands that write (`install`, `uninstall`, `repair`) take an exclusive lock on `.atlana.lock.lck`, next to `atlana.lock`. They take it before the plan, keep it through the `[y/N]` prompt and release it after the lock is saved. The file holds the holder's PID and is never deleted. `--lock-timeout` says how long to wait: by default forever in a terminal, and 60s without one or with `--yes`; `0` fails at once and `none` waits forever. A remote source's cache lock is always taken before the scope lock (§11). Before the first write, the apply re-checks every destination, every removal, every pack file and the owners in the lock against the plan, and the raw lock bytes against the plan's `LockBase`. On any difference, nothing is written. `status` and `doctor` take no locks and create no files. `--dry-run` never takes the scope lock and leaves the scope untouched; for a remote source it takes the cache lock, from before the fetch until the plan has been computed. `station mcp` follows the same rules: its plans are dry-runs, so it takes only the cache lock, until the plan has been computed, and never the scope lock.
8. **Atomicity.** Every file is written to a temp file (`.atlana-tmp-*`) in the destination's folder, synced (fsync), renamed over the destination, and then the folder is synced (once per phase; skipped on Windows and on filesystems that refuse it). Pack files are hashed during the copy, and a hash that differs from the plan stops the apply. The commit order is: install, pack files → agent configs → removals of dropped files → lock; uninstall, agent configs → files → lock. That way a config never points at a hook script that isn't there.
9. **Recovery.** Before the first rename, the CLI writes `.atlana.lock.pending` (mode 0600, hashes only, never contents or secrets; schema [`schemas/pending-v1.json`](schemas/pending-v1.json)). It deletes the file only after the lock is saved. Before replacing a valid lock, it keeps a copy in `.atlana.lock.bak`. If a pending change or a corrupt lock is found, `install` and `uninstall` refuse and point to `station repair --scope <s>`, while `status` only warns (it reads the `.bak` if the lock is corrupt). Repair **rolls forward** and never rolls back. For each path: if it already has the new hash, it's done; if it still has the old hash (or a file to create is missing), the change is applied again from the same pack, if that pack still matches; a removal whose file is gone is done; and any other content is a **conflict**: it's never overwritten, and atlana drops its ownership of that path or key. Repair exits 0 when clean, 3 with conflicts, and 1 if something couldn't be applied because its pack isn't available or changed. With no backup, it starts an empty lock and keeps the corrupt one as `atlana.lock.corrupt-<UTC time>`. Ctrl+C before the commit cancels and cleans up (exit 130). During the commit, the CLI finishes the change first; a second Ctrl+C stops at once and leaves the change for `repair`. See ADR 0025.

## 7. Where each agent gets skills

| Agent | `--scope user` | `--scope project` |
|---|---|---|
| Cursor (`cursor`) | `~/.cursor/skills/<skill>/` | `.cursor/skills/<skill>/` |
| Claude Code (`claude`) | `~/.claude/skills/<skill>/` | `.claude/skills/<skill>/` |
| Codex CLI (`codex`) | `~/.agents/skills/<skill>/` | `.agents/skills/<skill>/` |
| Antigravity (`antigravity`) | `~/.gemini/config/skills/<skill>/` | `.agents/skills/<skill>/` (the same folder as Codex) |
| Grok Bot (`grok`), export only | `$XDG_CONFIG_HOME/atlana/exports/grok/skills/<skill>/` (default `~/.config/...`) | `.atlana/exports/grok/skills/<skill>/` |
| Crush (`crush`) | `$CRUSH_SKILLS_DIR` or `$XDG_CONFIG_HOME/crush/skills/<skill>/` | `.crush/skills/<skill>/` |
| OpenCode (`opencode`) | `$XDG_CONFIG_HOME/opencode/skills/<skill>/` | `.opencode/skills/<skill>/` |

OpenCode also reads `.claude/skills` and `.agents/skills` (user and project). If the same pack goes to Claude Code or Codex in the same scope (in the same command or already in the lock), atlana doesn't write a third copy to OpenCode's `skills/` and removes the copies it wrote there before. With `OPENCODE_DISABLE_EXTERNAL_SKILLS` (or `OPENCODE_DISABLE_CLAUDE_CODE*`, for Claude) in the environment, the copy comes back.

Grok Bot has no local skills folder: the adapter exports the skills unchanged, and the user uploads each folder in Grok itself. The lock records the exported files like any other install.

## 8. Where each agent gets rules

Each file in `modules.rules` is installed as Atlana's own file. The user's `CLAUDE.md` and `AGENTS.md` are never touched (ADR 0003).

| Agent | `--scope user` | `--scope project` | Activation |
|---|---|---|---|
| Claude Code (`claude`) | `~/.claude/rules/atlana-<pack>/<file>` | `.claude/rules/atlana-<pack>/<file>` | automatic |
| Cursor (`cursor`) | not supported (user rules live in the app) | `.cursor/rules/atlana-<pack>-<slug>.mdc` | automatic (`alwaysApply: true`) |
| Antigravity (`antigravity`) | `~/.gemini/config/rules/atlana-<pack>-<file>.md` | `.agents/rules/atlana-<pack>-<file>.md` | flat file with `trigger: always_on`; loaded on its own |
| OpenCode (`opencode`) | `$XDG_CONFIG_HOME/opencode/atlana/atlana-<pack>/<file>.md` (flat: `docs/x.md` becomes `docs-x.md`) | `.opencode/atlana/atlana-<pack>/<file>.md` | one item per pack in `instructions` of `opencode.json(c)`: absolute path `…/atlana-<pack>/*.md` (user) or `.opencode/atlana/atlana-<pack>/*.md` (project) |
| Codex CLI (`codex`) | `$CODEX_HOME/atlana/atlana-<pack>/<file>` (default `~/.codex`) | `.codex/atlana/atlana-<pack>/<file>` | manual, in `AGENTS.md` |

In Cursor's `.mdc`, `<slug>` is the path without extension with `/` replaced by `-`, and any frontmatter in the source file is replaced by Cursor's.

## 9. Where each agent gets MCP servers

Each server in `modules.mcp` is merged in (ADR 0004). `${PLUGIN_ROOT}` becomes the pack's directory.

| Agent | `--scope user` | `--scope project` | Translation |
|---|---|---|---|
| Claude Code (`claude`) | `~/.claude.json` → `mcpServers` | `.mcp.json` → `mcpServers` | unchanged; a `url` without `type` gets `type: http` |
| Cursor (`cursor`) | `~/.cursor/mcp.json` → `mcpServers` | `.cursor/mcp.json` → `mcpServers` | `${VAR}` becomes `${env:VAR}` |
| Antigravity (`antigravity`) | `~/.gemini/config/mcp_config.json` → `mcpServers` | not supported | doesn't expand `${VAR}`: `"NAME": "${NAME}"` in `env` is dropped from the entry (the server inherits the variable from `agy`); any other `${VAR}` (e.g. `Bearer ${TOKEN}` in `headers`) refuses the server; `sse` is refused |
| OpenCode (`opencode`) | `$XDG_CONFIG_HOME/opencode/opencode.json` (or `.jsonc`, if it exists) → `mcp` | `opencode.json` at the root → `mcp` | stdio becomes `type: local` with `command` as an array and `environment`; HTTP/SSE becomes `type: remote`; `${VAR}` becomes `{env:VAR}`; `cwd` is refused |
| Codex CLI (`codex`) | `$CODEX_HOME/config.toml` (default `~/.codex`) → `[mcp_servers.<name>]` | `.codex/config.toml` | `env` becomes `env_vars` (the variable must keep its name); `Authorization: Bearer ${X}` becomes `bearer_token_env_var`; other headers, `env_http_headers` |

In Codex, if `config.toml` declares `mcp_servers` some other way (an `[mcp_servers]` table, inline or a dotted key), the install stops with a conflict.

## 10. Where each agent gets subagents and hooks

| Agent | Subagents | Hooks |
|---|---|---|
| Claude Code (`claude`) | `.claude/agents/<name>.md` (tools `Read, Grep…`; model `inherit/haiku/opus`) | `.claude/settings.json` → `hooks` (`PreToolUse`, `PostToolUse`, `PostToolUseFailure`, `UserPromptSubmit`, `SessionStart`, `Stop`, `SessionEnd`) |
| Antigravity (`antigravity`) | `~/.gemini/config/agents/<name>/agent.md` or `.agents/agents/<name>/agent.md` (`subagent: true`, `mainAgent: false`; tools `read_file`, `edit_file`, `write_file`, `run_command`, `search_web`; no `tools` in the pack = the full list; `model` stays the session's, with a warning) | `hooks.json` in the same root, in a hook named `atlana` (`PreToolUse`, `PostToolUse`, `SessionStart`, `Stop`; no `prompt_submit`). The `PreToolUse`/`PostToolUse` `matcher` is the union of the tools the installed hooks filter on (e.g. `run_command` for `tool: [shell]`), or `*` if some hook doesn't filter; the other tools don't even call the dispatcher. The dispatcher answers with JSON on stdout: `{"decision":"deny"}` when a hook denies in `pre_tool`, `{"decision":"ask"}` when none does (Antigravity treats no decision as a denial; `ask` hands the call back to the normal permission flow) and `{}` in the other events; never `allow` |
| OpenCode (`opencode`) | `$XDG_CONFIG_HOME/opencode/agents/<name>.md` or `.opencode/agents/<name>.md` (`mode: subagent`; `permission` with `edit`, `bash`, `webfetch`; `shell:readonly` becomes `bash: ask`; read and search always allowed; `fast`/`smart` use the session's model) | one generated plugin per pack in `$XDG_CONFIG_HOME/opencode/plugins/atlana-<pack>.js` (or `.opencode/plugins/`), which calls `station hook dispatch --pack <pack>`: `tool.execute.before` (denies with exit 2), `tool.execute.after`, `session.created`, `session.idle`; no `prompt_submit` |
| Cursor (`cursor`) | `.cursor/agents/<name>.md` (`model: inherit`; no tool list: `readonly: true` when the pack asks for no `edit`, `write` or `shell`, otherwise every tool of the session, with a warning). Cursor also reads `.claude/agents`: if the pack goes to Claude Code in the same scope, nothing is written to `.cursor/agents` | `~/.cursor/hooks.json` or `.cursor/hooks.json` (`version: 1`; flat `{command}` items; `sessionStart`, `beforeSubmitPrompt`, `preToolUse`, `postToolUse`, `postToolUseFailure`, `stop`, `sessionEnd`) |
| Codex (`codex`) | `.codex/agents/<name>.toml` (`name`, `description`, `developer_instructions`). The sandbox and approvals are always the session's: without `edit`/`write`, the prompt gets "Don't edit or create files.", with a warning; without `shell`, `[features] shell_tool = false`; `model` stays the session's | `$CODEX_HOME/hooks.json` or `.codex/hooks.json` (Claude Code event names; no failure event — failed commands arrive as `PostToolUse` with `outcome: unknown`; trust once inside Codex) |
| Grok Bot | skipped, with a warning | `skip` (it has no rules) |

The paths apply to `--scope user` (in `~`) and `--scope project` (in the project). The scripts are copied to `$XDG_CONFIG_HOME/atlana/hooks/<agent>/<pack>/<hook>/` (user) or `.atlana/hooks/<agent>/<pack>/<hook>/` (project). The agent's config gets **one item per event**, shared between packs, which calls `station hook dispatch`. The binary must stay at the path it had at `install` time (use `go install`, not `go run`).

In Claude Code and Antigravity, `shell:readonly` and `mcp` have no equivalent and are left out (there's no portable wildcard).

## 11. Remote sources and registry

`station install` accepts, in this order:

1. **GitHub source:** `github:owner/repo[//path][@ref]`. The `ref` can be a branch, tag or commit; without it, the default branch is used.
2. **Local path** of a pack.
3. **Registry name:** `<name>[//path][@ref]`.

Fetching uses the user's own `git`, with the password prompt turned off. First HTTPS (with `gh auth git-credential` added to the credential helpers, if `gh` is on the PATH) and then SSH (`BatchMode`). The repo is cached in `$XDG_CACHE_HOME/atlana/sources/github/<owner>/<repo>` (default `~/.cache/...`). The lock records the source with the **exact commit** (`github:o/r//path@<sha>`). No token is read or written.

Each cached repo is protected by its own lock, `<repo>.lck` next to the repo's folder. It's taken before fetch or checkout and kept until the scope lock (§6.7) is released, so the checkout a plan read can't change before the apply. A catalogue repo's lock is released once the catalogue has been read. The clone is atomic: it's made in `<repo>.tmp-<pid>` and renamed into place under the cache lock. A leftover `.tmp-*` folder, or a `.git` without a valid `HEAD` commit, is removed and cloned again.

The registry lives in `$XDG_CONFIG_HOME/atlana/hub.yaml`:

```yaml
apiVersion: atlana/v1
kind: HubRegistry
projects:
  - name: atlana                 # pack name (lowercase and hyphens), unique
    origin: github:atlana-ai-hq/atlana-station   # just the repo, no //path or @ref
    visibility: public           # public | private
```

`station registry list` only shows `private` projects when `git ls-remote` can reach them with the current authentication (`--all` shows all of them, with their state). Unknown fields are an error, and that includes any attempt to store a token.

### Moons and Constellations

- **Moons.** A folder with `moon.yaml` (atlana-moons, apiVersion `moons/v1`, schema `schemas/moon.schema.json`) is a moon. `station validate` checks it: the schema, the provider rules (`provider: local` needs `endpoint:` and takes no `auth:`), and that its skills, scripts and pack MCP servers exist inside the folder. The optional `memory` block (atlana-basalto session memory) has `mode` (`shared`, `isolated` or `off`; omitted means off), `namespace` (only with `isolated`; default `moon:<name>`; `shared` is reserved), `read_from` (extra namespaces to read) and `retention_days`. The optional `role` is `worker` (the default), `orchestrator`, `watcher`, or the name of a custom role (lowercase letters, digits and dashes) that atlana-moons defines under `roles:` in `moons.yaml`; atlana can't see that file, so moons checks the name and the custom role's limits. The optional `access` says what the moon may change with its provider's built-in tools: `read` (read files in its folder), `ask` (also edit files and run commands, asking the user each time) or `write` (edit files in its folder without asking; commands are still asked). Omitted means none: chat and MCP tools only, as before. `write` is only for a worker; a watcher or an orchestrator may only `read`. Only subscription CLIs can do it: `claude` all three, `openai` (Codex) `read` and `write`; API keys and other providers none. The same rule applies to every `fallback` model. A script may set `read_only: true`, and an MCP server may list its `read_only` tools: in a moon with a `role`, atlana-moons allows only those.
- **Catalogues.** `constellations.json` (schema `schemas/constellations.schema.json`) lists shared moons and packs: `{"v": 1, "entries": [{name, kind: moon|pack, source, description, tags?, author?, role?}]}`. `role` is only for moons: `worker`, `orchestrator` or `watcher`, and `station constellations check` fails unless the moon's `moon.yaml` sets the same role. atlana 0.1.25 and moons 0.1.5 or older refuse a catalogue that uses `role`. `source` is `github:owner/repo//path@ref` or `./path` inside the catalogue repo. `station constellations check` validates the file and every entry; `station install <name>` installs packs from the catalogues in `ATLANA_CONSTELLATIONS` (default `github:atlana-ai-hq/constellations`). See ADR 0020.

## 12. Native plugins: `station build`

`station build <pack> --target <t>[,<t>] [--out dist] [--only …]` generates one artifact per target in `<out>/<target>/<name>/`, for people who don't want the CLI. Hooks are included only with `--only hooks`, as in `install`.

| Target | Manifest | Skills | Rules | Subagents | Hooks | MCP |
|---|---|---|---|---|---|---|
| `claude-plugin` | `.claude-plugin/plugin.json` | `skills/` | no (plugins don't load `CLAUDE.md`) | `agents/` | `hooks/hooks.json` | `.mcp.json` (`${CLAUDE_PLUGIN_ROOT}`) |
| `cursor-plugin` | `.cursor-plugin/plugin.json` | `skills/` | `rules/*.mdc` | no | `fallback` (`rule` becomes `.mdc`) | `mcp.json` (without servers that use `${PLUGIN_ROOT}`) |
| `agent-plugin` | `plugin.json` (Agent Plugins 1.0.0) | `skills/` | no | no | no | `mcp.json` (only servers without `${VAR}`) |

- **Hooks in a plugin:** they call `station hook dispatch` with the plugin's `hooks/atlana` folder, so whoever installs it needs `station` on the PATH.
- **`agent-plugin`:** follows the spec's closed set of fields and its exact `$schema` values. Since the spec doesn't expand environment variables and forbids secrets, servers that depend on `${VAR}` are left out, with a warning.
- **Support files:** files and folders of the pack outside the modules (e.g. `bin/`, `LICENSE`, `README.md`) are copied to the artifact's root. Without a `README.md` in the pack, the build generates one (in English).
- **Overwriting:** the output directory is only replaced if it has the `.atlana-build.json` marker; any other content is refused.

## 13. Commands

`commands/<name>.md` is a slash command: frontmatter with `description` (required) and `argument-hint` (optional), and the body is the prompt. `$ARGUMENTS` is the text typed after the command. The name comes from the file.

| Agent | Destination (user / project) | Translation |
|---|---|---|
| Claude Code | `~/.claude/commands/` / `.claude/commands/` | unchanged |
| Antigravity | `~/.gemini/config/skills/<name>/SKILL.md` / `.agents/skills/` | becomes a skill (in Antigravity the skill is `/<name>`; workflows are deprecated); `$ARGUMENTS` becomes an instruction |
| Cursor | `~/.cursor/commands/` / `.cursor/commands/` | plain Markdown; Cursor appends the typed text (warning if the body uses `$ARGUMENTS`) |
| OpenCode | `$XDG_CONFIG_HOME/opencode/commands/` / `.opencode/commands/` | `description` + body; no `argument-hint` |
| Codex, Crush, Grok | not installed | Codex custom prompts are deprecated: use a skill |

`$1`…`$9` only work in Claude Code and OpenCode; `validate` warns. In `station build`, commands go into the Claude plugin.

## 14. CLI language

The CLI's messages are in English. With `ATLANA_LANG=pt-BR`, or a `LC_ALL`, `LC_MESSAGES` or `LANG` starting with `pt`, they're in Brazilian Portuguese; `ATLANA_LANG=en` forces English. Files atlana writes into agents (generated rules, plugins, the Codex prompt prefix) are always in English, so their hashes don't depend on the locale.

Commands and flags for recovery (§6.7–6.9):

- `station repair [--scope user|project] [--dry-run] [--yes]`: finishes an interrupted change or recovers a corrupt lock, rolling forward only. It shows a plan first, like `install`. Exit 0 when clean, 3 if conflicts were kept, 1 if something couldn't be applied.
- `--lock-timeout <duration|0|none>` (`install`, `uninstall`, `repair`): how long to wait while another station process holds the scope. The default is to wait forever in a terminal, or 60s without one or with `--yes`. `0` fails at once and `none` waits forever.
