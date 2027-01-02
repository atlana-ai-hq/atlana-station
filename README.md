<p align="center"><img src="docs/assets/readme-logo.png" alt="Atlana Station" width="96" height="96"></p>

<h1 align="center">Atlana Station</h1>
<p align="center"><sub>Part of <a href="https://github.com/atlana-ai-hq"><img src="https://raw.githubusercontent.com/atlana-ai-hq/.github/main/brand/favicon.svg" width="14" height="14" alt=""> Atlana</a></sub></p>

**Atlana Station — one format, every agent.** Write skills, subagents, hooks and MCP servers once, in the Atlana format, and install only what you want into Cursor, Claude Code, Codex, Antigravity, OpenCode and other AI coding agents.

> Status: **v0.1**, format `atlana/v1`. See what each agent gets in [Supported agents](#supported-agents).

[Website](https://atlana-website.vercel.app/) · [Português](README.pt-BR.md)

## Why

Every AI agent keeps the same things in different places and formats (`.cursor/`, `.claude/`, `.codex/`, `.opencode/`…). If you maintain a set of skills, you end up copying files by hand, with no record of what you installed where and no safe way to remove it.

Atlana fixes that with three pieces:

1. **Open format.** It uses the standards that already exist ([Agent Skills](https://agentskills.io), `AGENTS.md`, Agent Plugins `mcp.json`) and only defines what's missing (portable hooks and subagents) in a small `atlana.yaml` per pack. See the [spec](spec/README.md).
2. **One adapter per agent.** Each agent is a Go file that knows how to detect the agent and translate a pack into its paths and formats. Supporting a new agent means writing one adapter.
3. **Safe installs.** Every install shows a plan before applying it, never overwrites a file it didn't write, and records everything in an `atlana.lock`, so `status` and `uninstall` are exact.

## Install

| System | How |
|---|---|
| macOS | `go install` (below). The release binary isn't signed by Apple yet, so Gatekeeper blocks it. Don't remove the quarantine flag to work around it. |
| Linux and Windows | `go install`, or the binary from the [latest release](https://github.com/atlana-ai-hq/atlana-station/releases/latest) (check it against `checksums.txt`). On Windows, packs with hooks are refused: hooks are shell scripts |

With Go 1.21 or later, which downloads the Go version Station needs:

```bash
go install github.com/atlana-ai-hq/atlana-station/cmd/station@latest
```

On Linux, `brew install --cask atlana-ai-hq/tap/station` works too. On macOS it will be the recommended way once the binary is signed and notarized.

The command was called `atlana` before v0.1.19. `go install` gives you only `station`; the binaries still have `atlana` too, which prints a warning and will be removed.

**To remove Station**, first run `station status` and `station uninstall <pack>` for each pack, then delete the `station` program. Its lock and settings are in `~/.config/atlana`, and its cache in `~/.cache/atlana`.

## Usage

```bash
station doctor                         # which agents are installed and what each adapter supports
station validate packs                 # validate atlana.yaml + SKILL.md for every pack

# see the plan without touching anything
station install packs/hello --only skills --agent cursor,claude --dry-run

# apply it (asks first; use --yes in CI)
station install packs/hello --only skills --agent cursor,claude

station status                         # what is installed and whether someone edited it
station uninstall hello                # remove exactly what the lock recorded
station repair                         # finish an interrupted install/uninstall
```

If an install or uninstall is killed halfway, or `atlana.lock` gets corrupted, `status` warns and the commands that write refuse until you run `station repair` (with `--scope project` for a project). It shows its plan first, only finishes what was started, and never overwrites your edits: it reports them and exits 3. In a project, add `.atlana.lock.*` to `.gitignore`; those files are local state ([ADR 0025](docs/adr/0025-recoverable-installations.md)).

`install` and `uninstall` flags (`repair` takes `--scope`, `--dry-run`, `--yes` and `--lock-timeout`):

| Flag | What it does |
|---|---|
| `--agent cursor,claude` | target agents (default: the ones `doctor` detects) |
| `--only skills` | modules: `rules`, `skills`, `agents`, `hooks`, `commands`, `mcp` |
| `--scope user\|project` | `~` (default) or the current directory |
| `--dry-run` | only show the plan |
| `--yes` | apply without asking |
| `--lock-timeout 60s` | how long to wait while another station process changes the same scope: a duration, `0` (fail at once) or `none` (wait forever). Default: forever in a terminal; `60s` without one or with `--yes` |

Example plan (set `ATLANA_LANG=pt-BR` for messages in Portuguese):

```text
Plan: install hello@0.1.0 (scope user)
  create    [cursor/skills] ~/.cursor/skills/conventional-commit-message/SKILL.md
  create    [claude/skills] ~/.claude/skills/conventional-commit-message/SKILL.md
Summary: 2 create · lock: ~/.config/atlana/atlana.lock
```

### As an MCP server

`station mcp` is an MCP server over stdio, so an agent can call Station itself. Its tools are read-only: `doctor`, `validate`, `status`, `plan_install`, `plan_uninstall`, `registry_list` and `scan`. The two `plan_*` tools only run with `--dry-run`; applying a plan is always the user's step in the terminal.

To register it in every detected agent that takes MCP, install the `atlana-mcp` pack (`station` must be on the PATH the agent sees):

```bash
station install packs/atlana-mcp --only mcp
```

### Create a moon

`station new moon` writes a moon folder for [atlana-moons](https://atlana-website.vercel.app/moons) (default `./.moons/moons/<name>/moon.yaml`), checked before it is written:

```bash
station new moon hello --provider claude --purpose "A first moon to try." --task "Say hello"
```

`--provider`, `--purpose` and at least one `--task` are required. Optional: `--auth api_key`, `--endpoint` (only for `--provider local`), `--model`, `--role` (`worker`, `orchestrator` or `watcher`; left out, the moon has no role), `--channel`, `--budget`, `--max-tokens`, `--dir` and `--force`. `moons new <name>` takes the same flags and writes the same file; it also takes `--fallback` for backup models.

### Create from your agent

The `authoring` pack teaches your agent to create moons, skills and packs:

```bash
station install github:atlana-ai-hq/atlana-station//packs/authoring@v0.1.30
```

Then ask your agent: "create a moon", "create a skill" or "create a pack". It can also save a copy in your own packs repo, on a new branch with one commit; it never pushes. Tell Station where that repo lives first:

```bash
station registry add my-packs github:you/packs --path ~/code/packs
```

### Station and Moons

Station creates, checks and shares moons. [moons](https://atlana-website.vercel.app/moons) runs them: chat, providers, keys and usage. They are separate programs, so your keys and the runtime stay out of Station. If moons is installed, `station moons …` runs it for you with the same arguments, for example `station moons`, `station moons usage` or `station moons login claude`. Without moons, it prints where to get it.

`station validate` checks the whole moons/v1 format, including `provider: openrouter` (API key only) and `fallback:`, a list of up to 5 backup models with the same `provider`, `auth`, `model` and `endpoint` rules as the main model.

## Writing a pack

```
packs/hello/
├── atlana.yaml
└── skills/conventional-commit-message/SKILL.md
```

```yaml
apiVersion: atlana/v1
kind: Pack
name: hello
version: 0.1.0
description: Example pack with one generic skill.
license: MIT
modules:
  skills: [conventional-commit-message]
```

To create your own, start from [`templates/pack`](templates/pack) and follow the [authoring guide](docs/authoring.md). Already have skills and rules scattered across agents? See the [migration guide](docs/migration.md).

Run `station validate packs/hello` before opening a PR. The full schema is in [`spec/schemas/atlana.schema.json`](spec/schemas/atlana.schema.json).

## Supported agents

| Agent | Detection | Skills | Rules | Subagents | Hooks | MCP | Commands |
|---|---|---|---|---|---|---|---|
| Cursor | ✅ | ✅ | ✅ (project) | ✅ | ✅ | ✅ | ✅ |
| Claude Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ |
| Codex CLI | ✅ | ✅ | ✅ (manual) | ✅ (TOML) | ✅ (trust once) | ✅ | ➖ (use skills) |
| Antigravity (`agy`) | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ (user) | ✅ (as a skill) |
| OpenCode | ✅ | ✅ | ✅ (`instructions`) | ✅ | ✅ (plugin) | ✅ | ✅ |
| Crush | ✅ | ✅ | ➖ | ➖ | ➖ | ➖ | ➖ |
| Grok Bot | ✅ | ✅ (export) | ➖ | ➖ | ➖ | ➖ | ➖ |

➖ means Atlana doesn't install that module for that agent; the plan says so when it skips one.

- **Grok Bot:** `install --agent grok` exports the `SKILL.md` folders to `~/.config/atlana/exports/grok/skills/` (or `.atlana/exports/grok/skills/` with `--scope project`), and you upload each folder in Grok. Lock, `status` and `uninstall` work the same ([ADR 0002](docs/adr/0002-grok-exports-skills.md)).
- **Rules** never touch your `CLAUDE.md` or `AGENTS.md`: Atlana writes only its own files. Claude Code, Cursor, Antigravity and OpenCode load them automatically; for Codex you reference the file from your `AGENTS.md` ([ADR 0003](docs/adr/0003-rules-in-own-files.md)).
- **MCP servers** are merged into the agent's config (`~/.claude.json`/`.mcp.json`, `.cursor/mcp.json`, `.codex/config.toml`, `opencode.json`, `~/.gemini/config/mcp_config.json`): the rest of the file stays as it was, and the lock stores a hash per server, not per file. In `env` and `headers` a pack can only use `${VAR}` (or `Bearer ${VAR}`); literal values fail `validate`, so secrets never end up in a pack ([ADR 0004](docs/adr/0004-mcp-merge-with-ownership-in-lock.md)).
- **Hooks** are installed only with `--only hooks`. The scripts go to an Atlana folder, and the agent's config gets one entry per event that calls `station hook dispatch`. The dispatcher normalizes each agent's payload, applies `match` and passes `exit 2` (deny) through. Install the CLI with `go install`, because the binary's path is recorded in the config. For Cursor the entries go to `.cursor/hooks.json` (or `~/.cursor/hooks.json`) with `"version": 1` and flat `{command}` items. For Codex the entries go to `.codex/hooks.json`, and Codex runs a hook only after you trust it once inside Codex. Codex has no failure event, so a failed command is a `post_tool` with `outcome: unknown`. Agents without hooks follow the hook's `fallback` (`rule`, `skip` or `fail`) ([ADR 0005](docs/adr/0005-subagents-and-hooks-with-dispatcher.md)).

## Remote packs and native plugins

- **Remote packs:** `station install github:owner/repo//path@ref` fetches with your own `git` (private repos work with `gh auth login` or SSH), caches it, and records the exact commit in the lock. The local registry (`station registry add|list|remove`, in `~/.config/atlana/hub.yaml`) gives short names to sources (`station install my-packs//packs/work`) and hides private ones you can't access ([ADR 0006](docs/adr/0006-remote-sources-and-registry.md)). `--path <dir>` records where you cloned a source (`station registry add my-packs github:you/packs --path ~/code/packs`); the authoring skills save copies there. `station registry list --json` prints the entries for scripts and skills.
- **Native plugins:** if you don't want the CLI, `station build my-pack --target claude-plugin,cursor-plugin,agent-plugin` generates each plugin in `dist/` ([ADR 0007](docs/adr/0007-native-plugin-build.md)).

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). Which versions of Station, Moons and Basalto work together is in [compatibility](docs/compatibility.md). Architecture decisions live in [`docs/adr/`](docs/adr/), and instructions for coding agents in [`AGENTS.md`](AGENTS.md). To report a vulnerability, see [SECURITY.md](SECURITY.md). Everyone taking part follows the [Code of Conduct](CODE_OF_CONDUCT.md).

## License

[MIT](LICENSE)
