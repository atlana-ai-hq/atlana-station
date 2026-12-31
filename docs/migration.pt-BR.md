# Como migrar o que você já tem para o formato Atlana

> Tradução em português. A versão de referência é a [em inglês](migration.md).

Se você já tem skills, regras ou servidores MCP espalhados em `.claude/`, `.cursor/`, `.gemini/config/` (Antigravity) ou `.codex/`, dá para juntar tudo num pack e instalar de um lugar só.

## 1. Crie o pack

```bash
cp -R templates/pack ~/meus-packs/meu-pack
```

Apague os exemplos que você não vai usar (pastas e entradas em `modules`).

## 2. Skills

As skills dos agentes já seguem o padrão Agent Skills, então é só copiar a pasta:

```bash
cp -R ~/.claude/skills/minha-skill ~/meus-packs/meu-pack/skills/
```

Liste `minha-skill` em `modules.skills`. Confira se o `name` do frontmatter é igual ao nome da pasta. O `validate` acusa campos fora do padrão (eles funcionam em alguns agentes, mas não são portáveis).

## 3. Rules

Junte o conteúdo que hoje está em `CLAUDE.md`, `.cursor/rules/*.mdc` ou `AGENTS.md` num `AGENTS.md` do pack (ou em vários `.md`) e liste-os em `modules.rules`.

- Tire o frontmatter dos `.mdc`; o Atlana gera um novo para o Cursor.
- Tire referências a caminhos da sua máquina.

Depois de instalar com o Atlana, apague a cópia antiga do seu `CLAUDE.md`, para o agente não ler a mesma regra duas vezes.

## 4. Subagents

De `.claude/agents/<nome>.md`, `.gemini/config/agents/<nome>/agent.md` (Antigravity), `.cursor/agents/<nome>.md` ou `.codex/agents/<nome>.toml` (o `developer_instructions` vira o corpo) para `agents/<nome>.md`:

| Antes (Claude) | Antes (Antigravity) | No pack |
|---|---|---|
| `Read` | `read_file` | `read` |
| `Grep`, `Glob` | `read_file` | `search` |
| `Edit` | `edit_file` | `edit` |
| `Write` | `write_file` | `write` |
| `Bash` | `run_command` | `shell` |
| `WebFetch`, `WebSearch` | `search_web` | `web` |
| `model: haiku` / `opus` | nome do modelo | `model: fast` / `smart` |

O corpo (o prompt) fica igual.

## 5. MCP

Copie a entrada de `mcpServers` da sua config para o `mcp.json` do pack e troque cada valor secreto por `${NOME}`:

```json
"env": { "GITHUB_TOKEN": "${GITHUB_TOKEN}" }
```

Liste `GITHUB_TOKEN` em `requires.env` e a chave do servidor em `modules.mcp`.

Na primeira instalação, o servidor que já está na sua config com o mesmo nome dá **conflito**, porque o Atlana não sobrescreve o que não instalou. Remova a entrada antiga da config e instale de novo.

## 6. Hooks

Um hook de `settings.json` vira `hooks/<nome>/hook.yaml` + script. O script passa a receber o JSON normalizado (`tool`, `path`, `command`…), em vez do payload de cada agente. Assim o mesmo hook funciona no Claude Code, no Antigravity e no OpenCode. Mantenha `exit 2` para negar.

## 7. Commands

De `.claude/commands/<nome>.md` (ou `.cursor/commands/`) para `commands/<nome>.md`. Mantenha `description`, troque `$1`… por `$ARGUMENTS` e tire `allowed-tools`/`model`, que não são portáveis. Custom prompts do Codex viram skills.

## 8. Instale e confira

```bash
station validate ~/meus-packs/meu-pack
station install ~/meus-packs/meu-pack --dry-run
```

O plano mostra o que vai ser criado e os conflitos com o que já existe. Resolva os conflitos (apagando a cópia antiga) e aplique.
