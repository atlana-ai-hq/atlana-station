# How to write an Atlana pack

> Leia em [português](authoring.pt-BR.md).

A pack is a folder with an `atlana.yaml` and the content of each module. You write it once, and `station` installs it into each agent in that agent's format. Atlana doesn't ship ready-made skills: the content is yours.

## 1. Start from the skeleton

```bash
cp -R templates/pack ~/my-packs/my-pack
cd ~/my-packs/my-pack
station validate .
```

The skeleton has one example of each module. Delete what you won't use, removing both the folder **and** its entry in `modules`.

## 2. `atlana.yaml`

| Field | What it is |
|---|---|
| `name` | the pack's name: lowercase letters, digits and hyphens |
| `version` | SemVer; bump it with every change you distribute |
| `visibility` | `public` or `private`. `station scan` flags a `private` pack in a public repo |
| `modules` | what the pack offers; only what's listed is installed |
| `requires.env` | the **names** of the variables `mcp.json` uses. Never the values |
| `targets` | `include`/`exclude` agents, e.g. `exclude: [grok]` |

The full spec is in [`spec/README.md`](../spec/README.md).

## 3. Modules

**Skills** (`skills/<name>/SKILL.md`): the [Agent Skills](https://agentskills.io) standard, with no extensions. The frontmatter's `name` is the same as the folder name. The `description` says *when* to use the skill, because that's what the agent reads to decide. Support files (`references/`, scripts) go in the same folder.

**Rules** (`AGENTS.md` or other `.md` files): general instructions. Atlana writes them to its own files and never touches your `CLAUDE.md` or `AGENTS.md`. For Codex, the CLI tells you how to turn them on.

**Subagents** (`agents/<name>.md`): use the abstract tools (`read`, `search`, `edit`, `write`, `shell`, `shell:readonly`, `web`, `mcp`) and `model: inherit | fast | smart`. A tool with no safe equivalent in the agent is left out, with a warning.

**Hooks** (`hooks/<name>/hook.yaml` + a script): the script gets normalized JSON on stdin (`event`, `agent`, `tool`, `path`, `command`, `prompt`, `cwd`, plus `session_id`, `ts`, `tool_name`, `outcome`, `exit_code` and `error` when the agent sends them; see ADR 0022), and `exit 2` denies the action. With `input: raw` it gets the agent's own payload instead. Set a `fallback` for agents without hooks (`rule` uses the `rule.md` next to it). Hooks are installed only with `--only hooks`. Remind the people who use the pack that hooks run commands on their machine.

**Commands** (`commands/<name>.md`): slash commands. Frontmatter with `description` (and `argument-hint`, if you want); the body is the prompt, with `$ARGUMENTS` in place of the text typed after the command. Avoid `$1`…`$9`, which only some agents understand.

**MCP** (`mcp.json`, Agent Plugins format): in `env` and `headers` use only `${NAME}` (or `Bearer ${NAME}`), and list the name in `requires.env`. A literal value is an error in `validate`. `${PLUGIN_ROOT}` is the pack's directory.

## 4. Test before publishing

```bash
station validate .
station install . --agent claude --scope project --dry-run   # see the plan
station install . --agent claude --scope project --yes
station status
station uninstall my-pack --scope project --yes
```

## 5. Publish

Put the pack in a git repository (one repo can hold several packs in subfolders). Anyone with access installs it directly:

```bash
station install github:your-username/your-packs//my-pack@v0.1.0
```

Private repo? It works with your `gh auth login` or SSH, with no token in a file. For short names, use `station registry add`.

Before making a repo public, run `station scan` (see [release.md](release.md#private-names)).
