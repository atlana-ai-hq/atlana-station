# How to move what you already have to the Atlana format

> Leia em [português](migration.pt-BR.md).

If you already have skills, rules or MCP servers spread across `.claude/`, `.cursor/`, `.gemini/config/` (Antigravity) or `.codex/`, you can gather them into one pack and install everything from one place.

## 1. Create the pack

```bash
cp -R templates/pack ~/my-packs/my-pack
```

Delete the examples you won't use (folders and their entries in `modules`).

## 2. Skills

Agent skills already follow the Agent Skills standard, so just copy the folder:

```bash
cp -R ~/.claude/skills/my-skill ~/my-packs/my-pack/skills/
```

List `my-skill` in `modules.skills`. Check that the frontmatter's `name` is the same as the folder name. `validate` flags fields outside the standard (they work in some agents, but they aren't portable).

## 3. Rules

Gather what's in `CLAUDE.md`, `.cursor/rules/*.mdc` or `AGENTS.md` today into the pack's `AGENTS.md` (or several `.md` files) and list them in `modules.rules`.

- Remove the frontmatter from `.mdc` files; Atlana generates a new one for Cursor.
- Remove references to paths on your machine.

After installing with Atlana, delete the old copy from your `CLAUDE.md`, so the agent doesn't read the same rule twice.

## 4. Subagents

From `.claude/agents/<name>.md`, `.gemini/config/agents/<name>/agent.md` (Antigravity), `.cursor/agents/<name>.md` or `.codex/agents/<name>.toml` (`developer_instructions` becomes the body) to `agents/<name>.md`:

| Before (Claude) | Before (Antigravity) | In the pack |
|---|---|---|
| `Read` | `read_file` | `read` |
| `Grep`, `Glob` | `read_file` | `search` |
| `Edit` | `edit_file` | `edit` |
| `Write` | `write_file` | `write` |
| `Bash` | `run_command` | `shell` |
| `WebFetch`, `WebSearch` | `search_web` | `web` |
| `model: haiku` / `opus` | model name | `model: fast` / `smart` |

The body (the prompt) stays the same.

## 5. MCP

Copy the `mcpServers` entry from your config to the pack's `mcp.json` and replace each secret value with `${NAME}`:

```json
"env": { "GITHUB_TOKEN": "${GITHUB_TOKEN}" }
```

List `GITHUB_TOKEN` in `requires.env` and the server's key in `modules.mcp`.

On the first install, a server that's already in your config with the same name is a **conflict**, because Atlana doesn't overwrite what it didn't install. Remove the old entry from the config and install again.

## 6. Hooks

A hook in `settings.json` becomes `hooks/<name>/hook.yaml` + a script. The script now gets the normalized JSON (`tool`, `path`, `command`…) instead of each agent's payload, so the same hook works in Claude Code, Antigravity and OpenCode. Keep `exit 2` to deny.

## 7. Commands

From `.claude/commands/<name>.md` (or `.cursor/commands/`) to `commands/<name>.md`. Keep `description`, replace `$1`… with `$ARGUMENTS` and remove `allowed-tools`/`model`, which aren't portable. Codex custom prompts become skills.

## 8. Install and check

```bash
station validate ~/my-packs/my-pack
station install ~/my-packs/my-pack --dry-run
```

The plan shows what will be created and the conflicts with what already exists. Resolve the conflicts (by deleting the old copy) and apply.
