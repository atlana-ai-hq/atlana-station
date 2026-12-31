# Especificação Atlana v1

> Tradução em português. A versão de referência é a [em inglês](README.md).

> `apiVersion: atlana/v1` · status: **estável**. Mudanças incompatíveis só numa `atlana/v2`. `atlana/v1alpha1` (mesmo formato) ainda é aceita, com aviso ([ADR 0008](../docs/adr/0008-apiversion-v1.md)).

O formato Atlana é uma camada **fina** por cima de padrões abertos. A regra principal é: **não inventar formato onde já existe padrão**.

| Conteúdo | Padrão usado | Status na v0.1 |
|---|---|---|
| Skills | [Agent Skills](https://agentskills.io/specification) (`SKILL.md`), sem mudanças | validado e instalado (Cursor, Claude Code, Codex, Antigravity, Crush, OpenCode; exportado para o Grok Bot) |
| Rules | `AGENTS.md` e outros `.md` (fonte), em arquivos próprios por agente | validado e instalado (Claude Code, Cursor, Codex, OpenCode, Antigravity) |
| MCP | `mcp.json` no formato de Agent Plugins (`mcpServers`) | validado (chaves e segredos) e instalado por merge (Claude Code, Cursor, Codex, OpenCode, Antigravity) |
| Subagents | formato Atlana (`agents/<nome>.md`) | validado e instalado (Claude Code, OpenCode, Antigravity, Cursor, Codex) |
| Hooks | formato Atlana (`hooks/<nome>/hook.yaml`) | validado e instalado (Claude Code, OpenCode, Antigravity); fallback nos outros |
| Commands | formato Atlana (`commands/<nome>.md`) | validado e instalado (Claude Code, Cursor, OpenCode, Antigravity) |

## 1. Pack

A unidade de distribuição é o **pack**: um diretório com um `atlana.yaml` na raiz.

```
packs/<nome>/
├── atlana.yaml                # manifesto (obrigatório)
├── AGENTS.md                  # rules (opcional)
├── skills/<nome>/SKILL.md     # Agent Skills
├── agents/<nome>.md           # subagents
├── hooks/<nome>/hook.yaml     # hooks + script
├── commands/<nome>.md         # slash commands
└── mcp.json                   # servidores MCP
```

## 2. `atlana.yaml`

Schema: [`schemas/atlana.schema.json`](schemas/atlana.schema.json) (JSON Schema 2020-12). A CLI embute **este mesmo arquivo**, então o schema publicado e o validado nunca divergem.

```yaml
apiVersion: atlana/v1    # obrigatório
kind: Pack                     # obrigatório
name: hello                    # obrigatório; regras de nome de Agent Skills
version: 0.1.0                 # obrigatório; SemVer 2.0
description: O que o pack faz. # obrigatório; 1-1024 caracteres
license: MIT
visibility: public             # public | private
authors: [atlana-ai-hq]

modules:                       # cada módulo é instalável sozinho (--only)
  rules: [AGENTS.md]           # caminhos relativos ao pack
  skills: [conventional-commit-message]
  agents: []
  hooks: []
  commands: []
  mcp: []                      # chaves de mcp.json → mcpServers

requires:
  packs: [outro-pack@^1]
  bins: [git]
  env: [GITHUB_TOKEN]          # só NOMES de variáveis; valores nunca

targets:
  include: []                  # vazio = todos os agentes
  exclude: [grok]
  overrides: {}                # ajustes por agente (reservado)
```

Regras adicionais (checadas pela CLI, além do schema):

- Campos desconhecidos na raiz são erro. Use o prefixo `x-` para extensões.
- Cada item de `modules` precisa existir no pack (`skills/<n>/SKILL.md`, `agents/<n>.md`, `hooks/<n>/hook.yaml`, `commands/<n>.md`, chave em `mcp.json`).
- Caminhos de `rules` precisam ser relativos e ficar dentro do pack.
- Um diretório em `skills/` que não está em `modules.skills` gera **aviso** (não é instalado).

## 3. Skills

Seguem a spec Agent Skills sem extensões:

- `name`: obrigatório, 1-64 caracteres `a-z`, `0-9` e `-`, sem hífen no início, no fim ou duplo, e **igual ao nome do diretório**.
- `description`: obrigatório, 1-1024 caracteres.
- Opcionais: `license`, `compatibility` (≤ 500), `metadata` (mapa texto → texto), `allowed-tools` (texto).
- Outros campos geram aviso: alguns agentes aceitam extras, mas não é portável.

## 4. Hooks

```yaml
name: protect-plan-files     # igual ao diretório hooks/<nome>/
event: pre_tool              # pre_tool | post_tool | post_tool_failure | prompt_submit | session_start | stop | session_end
match:                       # só em pre_tool, post_tool e post_tool_failure; vazio = tudo
  tool: [edit, write]        # shell | edit | write | read | mcp
  path: [".plan/**"]         # globs relativos ao projeto (*, ?, **)
run: ./run.sh                # relativo ao hook, executável; recebe o JSON normalizado no stdin
timeout: 10                  # 1 a 60 segundos (padrão 30)
fallback: rule               # agente sem hooks: rule (usa rule.md ao lado) | skip (padrão) | fail
input: normalized            # normalized (padrão) | raw: o payload do próprio agente, sem mudança
```

O script recebe no stdin `{"event","agent","tool","path","command","prompt","cwd"}`. **Exit 2 nega a ação**, e o stderr vira o motivo mostrado ao agente; qualquer outro erro ou estouro de tempo só gera aviso. O stdout é descartado.

Com `input: raw` o script recebe o payload do próprio agente, byte a byte (no Claude Code, o JSON do hook com `session_id`, `tool_response` etc.). Use para ferramentas que precisam de campos que o JSON normalizado descarta, como gravadores de sessão; o script passa a depender do formato daquele agente. O `match` continua valendo, sobre os campos normalizados. `post_tool_failure` e `session_end` só existem no Claude Code (`PostToolUseFailure`, `SessionEnd`); os outros agentes pulam esses eventos com uma nota no plano (ADR 0021).

**Hooks nunca entram em silêncio.** Um `install` sem `--only` pula os hooks com um aviso; é preciso `--only hooks`, e o plano diz o que vai rodar.

## 5. Subagents

```markdown
---
name: planner                           # igual ao nome do arquivo agents/<nome>.md
description: Roda o planejamento em contexto isolado.
tools: [read, search, shell:readonly]   # read | search | edit | write | shell | shell:readonly | web | mcp
model: inherit                          # inherit (padrão) | fast | smart
---

Prompt do subagent (obrigatório).
```

Sem `tools`, o subagent herda todas as ferramentas. Uma ferramenta sem equivalente seguro no agente é deixada de fora, com aviso. Se nenhuma sobra, o subagent não é instalado, porque no agente uma lista vazia significa "todas".

## 6. Instalação: garantias

Toda implementação da CLI precisa respeitar:

1. **Plano antes de aplicar.** `install` e `uninstall` mostram cada arquivo que vão criar, atualizar ou remover. `--dry-run` para aí; sem terminal, só aplica com `--yes`.
2. **Nunca sobrescrever o que não é do Atlana.** Um arquivo que já existe só é atualizado se o `atlana.lock` diz que é nosso **e** o hash bate (ninguém editou). Senão é conflito e nada é escrito.
3. **Lockfile.** `~/.config/atlana/atlana.lock` (escopo `user`, respeita `XDG_CONFIG_HOME`) ou `./atlana.lock` (escopo `project`), com pack, versão, origem, agente, módulo e `sha256` de cada arquivo. Itens mantidos dentro de arquivos que não são do Atlana (servidores MCP) ficam em `keys`: caminho, nome e `sha256` do valor normalizado.
4. **Uninstall exato.** Remove só arquivos do lock cujo hash ainda bate. Arquivos editados são mantidos e avisados. Uma config de agente que não existia antes de o atlana mesclar um item nela fica listada em `created` no lock, e o uninstall, ou um update que tira o último item dela, a apaga quando só sobram contêineres vazios (um arquivo em que a pessoa pôs configurações próprias fica). Um update remove o que saiu do pack pelas mesmas regras, inclusive módulos que a versão nova não declara mais. Um item com vários donos (packs ou agentes) só é removido com o último deles, e donos que saem no mesmo plano não contam; quando um dono o atualiza, o lock registra o `sha256` novo para todos.
5. **Segredos nunca são gravados.** Manifestos listam nomes de variáveis, e em `mcp.json` os valores de `env` e `headers` só podem ser `${NOME}` (headers aceitam também `Bearer ${NOME}`). Valor literal é erro no `validate`.
6. **Merge não destrutivo.** Configs de agentes são editadas servidor a servidor; as outras chaves e servidores ficam como estavam. Se o arquivo mudou entre o plano e o apply, nada é gravado.
7. **Concorrência.** Só um processo altera um escopo por vez. Os comandos que gravam (`install`, `uninstall`, `repair`) pegam um lock exclusivo em `.atlana.lock.lck`, ao lado do `atlana.lock`. Eles o pegam antes do plano, mantêm durante a pergunta `[y/N]` e soltam depois de salvar o lock. O arquivo guarda o PID de quem segura o lock e nunca é apagado. `--lock-timeout` diz quanto esperar: por padrão para sempre num terminal, e 60s sem terminal ou com `--yes`; `0` falha na hora e `none` espera para sempre. O lock do cache de uma origem remota vem sempre antes do lock do escopo (§11). Antes da primeira gravação, o apply confere de novo cada destino, cada remoção, cada arquivo do pack e os donos no lock contra o plano, e os bytes do lock contra o `LockBase` do plano. Se algo mudou, nada é gravado. `status` e `doctor` não pegam lock e não criam arquivos. O `--dry-run` nunca pega o lock do escopo e não altera nada nele; numa origem remota, pega o lock do cache, de antes do fetch até o plano ser calculado. O `station mcp` segue as mesmas regras: seus planos são dry-runs, então pega só o lock do cache, até o plano ser calculado, e nunca o lock do escopo.
8. **Atomicidade.** Cada arquivo é escrito num arquivo temporário (`.atlana-tmp-*`) na pasta do destino, sincronizado (fsync), renomeado por cima do destino, e depois a pasta é sincronizada (uma vez por fase; não acontece no Windows nem em sistemas de arquivos que recusam). Os arquivos do pack têm o hash calculado durante a cópia, e um hash diferente do plano para o apply. A ordem do commit é: install, arquivos do pack → configs dos agentes → remoção dos arquivos descartados → lock; uninstall, configs dos agentes → arquivos → lock. Assim uma config nunca aponta para um script de hook que não existe.
9. **Recuperação.** Antes do primeiro rename, a CLI grava `.atlana.lock.pending` (modo 0600, só hashes, nunca conteúdo nem segredos; schema [`schemas/pending-v1.json`](schemas/pending-v1.json)). Ela só apaga o arquivo depois de salvar o lock. Antes de substituir um lock válido, guarda uma cópia em `.atlana.lock.bak`. Se houver uma alteração pendente ou um lock corrompido, `install` e `uninstall` recusam e apontam para `station repair --scope <s>`, e o `status` só avisa (com o lock corrompido, ele lê o `.bak`). O repair **segue em frente** e nunca desfaz. Para cada caminho: se já tem o hash novo, está feito; se ainda tem o hash antigo (ou falta um arquivo a criar), a mudança é aplicada de novo a partir do mesmo pack, se ele ainda bate; uma remoção cujo arquivo sumiu está feita; e qualquer outro conteúdo é **conflito**: nunca é sobrescrito, e o atlana deixa de ser dono daquele caminho ou chave. O repair sai com 0 quando está tudo limpo, com 3 se houve conflitos e com 1 se algo não pôde ser aplicado porque o pack não está disponível ou mudou. Sem backup, começa um lock vazio e guarda o corrompido como `atlana.lock.corrupt-<hora UTC>`. Ctrl+C antes do commit cancela e limpa (saída 130). Durante o commit, a CLI termina a mudança primeiro; um segundo Ctrl+C para na hora e deixa a mudança para o `repair`. Veja a ADR 0025.

## 7. Onde cada agente recebe skills (v0.1)

| Agente | `--scope user` | `--scope project` |
|---|---|---|
| Cursor (`cursor`) | `~/.cursor/skills/<skill>/` | `.cursor/skills/<skill>/` |
| Claude Code (`claude`) | `~/.claude/skills/<skill>/` | `.claude/skills/<skill>/` |
| Codex CLI (`codex`) | `~/.agents/skills/<skill>/` | `.agents/skills/<skill>/` |
| Antigravity (`antigravity`) | `~/.gemini/config/skills/<skill>/` | `.agents/skills/<skill>/` (a mesma pasta do Codex) |
| Grok Bot (`grok`), só exporta | `$XDG_CONFIG_HOME/atlana/exports/grok/skills/<skill>/` (padrão `~/.config/...`) | `.atlana/exports/grok/skills/<skill>/` |
| Crush (`crush`) | `$CRUSH_SKILLS_DIR` ou `$XDG_CONFIG_HOME/crush/skills/<skill>/` | `.crush/skills/<skill>/` |
| OpenCode (`opencode`) | `$XDG_CONFIG_HOME/opencode/skills/<skill>/` | `.opencode/skills/<skill>/` |

O OpenCode também lê `.claude/skills` e `.agents/skills` (user e project). Se o mesmo pack vai para o Claude Code ou o Codex no mesmo escopo (no mesmo comando ou já no lock), o atlana não grava uma terceira cópia em `skills/` do OpenCode e remove as que ele mesmo gravou antes. Com `OPENCODE_DISABLE_EXTERNAL_SKILLS` (ou `OPENCODE_DISABLE_CLAUDE_CODE*`, para o Claude) no ambiente, a cópia volta.

O Grok Bot não tem pasta local de skills: o adaptador exporta as skills sem mudanças, e a pessoa envia cada pasta pelo próprio Grok. O lock registra os arquivos exportados como qualquer outra instalação.

## 8. Onde cada agente recebe rules (v0.1)

Cada arquivo de `modules.rules` é instalado como arquivo próprio do Atlana. O `CLAUDE.md` e o `AGENTS.md` da pessoa nunca são tocados (ADR 0003).

| Agente | `--scope user` | `--scope project` | Ativação |
|---|---|---|---|
| Claude Code (`claude`) | `~/.claude/rules/atlana-<pack>/<arquivo>` | `.claude/rules/atlana-<pack>/<arquivo>` | automática |
| Cursor (`cursor`) | não suportado (rules de usuário ficam no app) | `.cursor/rules/atlana-<pack>-<slug>.mdc` | automática (`alwaysApply: true`) |
| Antigravity (`antigravity`) | `~/.gemini/config/rules/atlana-<pack>-<arquivo>.md` | `.agents/rules/atlana-<pack>-<arquivo>.md` | arquivo plano com `trigger: always_on`; carregado sozinho |
| OpenCode (`opencode`) | `$XDG_CONFIG_HOME/opencode/atlana/atlana-<pack>/<arquivo>.md` (plano: `docs/x.md` vira `docs-x.md`) | `.opencode/atlana/atlana-<pack>/<arquivo>.md` | um item por pack em `instructions` do `opencode.json(c)`: caminho absoluto `…/atlana-<pack>/*.md` (user) ou `.opencode/atlana/atlana-<pack>/*.md` (project) |
| Codex CLI (`codex`) | `$CODEX_HOME/atlana/atlana-<pack>/<arquivo>` (padrão `~/.codex`) | `.codex/atlana/atlana-<pack>/<arquivo>` | manual, no `AGENTS.md` |

No `.mdc` do Cursor, o `<slug>` é o caminho sem extensão com `/` trocado por `-`, e um frontmatter do arquivo de origem é substituído pelo do Cursor.

## 9. Onde cada agente recebe servidores MCP (v0.1)

Cada servidor de `modules.mcp` entra por merge (ADR 0004). `${PLUGIN_ROOT}` vira o diretório do pack.

| Agente | `--scope user` | `--scope project` | Tradução |
|---|---|---|---|
| Claude Code (`claude`) | `~/.claude.json` → `mcpServers` | `.mcp.json` → `mcpServers` | igual; `url` sem `type` ganha `type: http` |
| Cursor (`cursor`) | `~/.cursor/mcp.json` → `mcpServers` | `.cursor/mcp.json` → `mcpServers` | `${VAR}` vira `${env:VAR}` |
| Antigravity (`antigravity`) | `~/.gemini/config/mcp_config.json` → `mcpServers` | não suportado | não expande `${VAR}`: `"NOME": "${NOME}"` em `env` sai da entrada (o servidor herda a variável do `agy`); outro `${VAR}` (ex.: `Bearer ${TOKEN}` em `headers`) recusa o servidor; `sse` é recusado |
| OpenCode (`opencode`) | `$XDG_CONFIG_HOME/opencode/opencode.json` (ou `.jsonc`, se existir) → `mcp` | `opencode.json` na raiz → `mcp` | stdio vira `type: local` com `command` em array e `environment`; HTTP/SSE vira `type: remote`; `${VAR}` vira `{env:VAR}`; `cwd` é recusado |
| Codex CLI (`codex`) | `$CODEX_HOME/config.toml` (padrão `~/.codex`) → `[mcp_servers.<nome>]` | `.codex/config.toml` | `env` vira `env_vars` (a variável precisa ter o mesmo nome); `Authorization: Bearer ${X}` vira `bearer_token_env_var`; outros headers, `env_http_headers` |

No Codex, se o `config.toml` declara `mcp_servers` de outro jeito (tabela `[mcp_servers]`, inline ou chave com ponto), a instalação para com conflito.

## 10. Onde cada agente recebe subagents e hooks (v0.1)

| Agente | Subagents | Hooks |
|---|---|---|
| Claude Code (`claude`) | `.claude/agents/<nome>.md` (tools `Read, Grep…`; model `inherit/haiku/opus`) | `.claude/settings.json` → `hooks` (`PreToolUse`, `PostToolUse`, `PostToolUseFailure`, `UserPromptSubmit`, `SessionStart`, `Stop`, `SessionEnd`) |
| Antigravity (`antigravity`) | `~/.gemini/config/agents/<nome>/agent.md` ou `.agents/agents/<nome>/agent.md` (`subagent: true`, `mainAgent: false`; tools `read_file`, `edit_file`, `write_file`, `run_command`, `search_web`; sem `tools` no pack = lista completa; `model` fica o da sessão, com aviso) | `hooks.json` da mesma raiz, hook nomeado `atlana` (`PreToolUse`, `PostToolUse`, `SessionStart`, `Stop`; sem `prompt_submit`). O `matcher` de `PreToolUse`/`PostToolUse` é a união das ferramentas que os hooks instalados filtram (ex.: `run_command` para `tool: [shell]`), ou `*` se algum hook não filtra; as outras ferramentas nem chamam o dispatcher. O dispatcher responde em JSON no stdout: `{"decision":"deny"}` quando um hook nega em `pre_tool`, `{"decision":"ask"}` quando nenhum nega (o Antigravity trata a falta de decisão como negação; `ask` devolve ao fluxo normal de permissões) e `{}` nos outros eventos; nunca `allow` |
| OpenCode (`opencode`) | `$XDG_CONFIG_HOME/opencode/agents/<nome>.md` ou `.opencode/agents/<nome>.md` (`mode: subagent`; `permission` com `edit`, `bash`, `webfetch`; `shell:readonly` vira `bash: ask`; leitura e busca sempre liberadas; `fast`/`smart` usam o modelo da sessão) | plugin gerado por pack em `$XDG_CONFIG_HOME/opencode/plugins/atlana-<pack>.js` (ou `.opencode/plugins/`), que chama `station hook dispatch --pack <pack>`: `tool.execute.before` (nega com exit 2), `tool.execute.after`, `session.created`, `session.idle`; sem `prompt_submit` |
| Cursor (`cursor`) | `.cursor/agents/<nome>.md` (`model: inherit`; sem lista de ferramentas: `readonly: true` quando o pack não pede `edit`, `write` nem `shell`, senão todas as da sessão, com aviso). O Cursor também lê `.claude/agents`: se o pack vai para o Claude Code no mesmo escopo, nada é gravado em `.cursor/agents` | `~/.cursor/hooks.json` ou `.cursor/hooks.json` (`version: 1`; itens flat `{command}`; `sessionStart`, `beforeSubmitPrompt`, `preToolUse`, `postToolUse`, `postToolUseFailure`, `stop`, `sessionEnd`) |
| Codex (`codex`) | `.codex/agents/<nome>.toml` (`name`, `description`, `developer_instructions`). O sandbox e as aprovações são sempre os da sessão: sem `edit`/`write`, o prompt ganha "Don't edit or create files.", com aviso; sem `shell`, `[features] shell_tool = false`; `model` fica o da sessão | `$CODEX_HOME/hooks.json` ou `.codex/hooks.json` (nomes de evento do Claude Code; sem evento de falha — comando que falha chega como `PostToolUse` com `outcome: unknown`; confiar uma vez no Codex) |
| Grok Bot | pulado, com aviso | `skip` (não tem rules) |

Os caminhos valem para `--scope user` (em `~`) e `--scope project` (no projeto). Os scripts são copiados para `$XDG_CONFIG_HOME/atlana/hooks/<agente>/<pack>/<hook>/` (user) ou `.atlana/hooks/<agente>/<pack>/<hook>/` (project). Na config do agente entra **um item por evento**, compartilhado entre packs, que chama `station hook dispatch`. O binário precisa continuar no caminho em que estava no `install` (use `go install`, não `go run`).

No Claude Code e no Antigravity, `shell:readonly` e `mcp` não têm equivalente e ficam de fora (não há curinga portável).

## 11. Origens remotas e registry (v0.1)

`station install` aceita, nesta ordem:

1. **Origem GitHub:** `github:owner/repo[//caminho][@ref]`. O `ref` pode ser branch, tag ou commit; sem ele, vale a branch padrão.
2. **Caminho local** de um pack.
3. **Nome do registry:** `<nome>[//caminho][@ref]`.

A busca usa o `git` da pessoa, com o prompt de senha desligado. Primeiro HTTPS (com o `gh auth git-credential` somado aos credential helpers, se o `gh` estiver no PATH) e depois SSH (`BatchMode`). O repo fica em cache em `$XDG_CACHE_HOME/atlana/sources/github/<owner>/<repo>` (padrão `~/.cache/...`). O lock grava a origem com o **commit exato** (`github:o/r//caminho@<sha>`). Nenhum token é lido ou gravado.

Cada repo em cache é protegido pelo próprio lock, `<repo>.lck`, ao lado da pasta do repo. Ele é pego antes do fetch ou do checkout e mantido até o lock do escopo (§6.7) ser solto, para que o checkout lido pelo plano não mude antes do apply. O lock do repo de um catálogo é solto assim que o catálogo é lido. O clone é atômico: é feito em `<repo>.tmp-<pid>` e renomeado para o lugar sob o lock do cache. Uma pasta `.tmp-*` que sobrou, ou um `.git` sem um commit `HEAD` válido, é removido e clonado de novo.

O registry fica em `$XDG_CONFIG_HOME/atlana/hub.yaml`:

```yaml
apiVersion: atlana/v1
kind: HubRegistry
projects:
  - name: atlana                 # nome de pack (minúsculas e hífens), único
    origin: github:atlana-ai-hq/atlana-station   # só o repo, sem //caminho nem @ref
    visibility: public           # public | private
```

`station registry list` só mostra projetos `private` quando `git ls-remote` consegue acessá-los com a autenticação atual (`--all` mostra todos, com o estado). Campos desconhecidos são erro, e isso inclui qualquer tentativa de guardar um token.

### Moons e Constellations

- **Moons.** Uma pasta com `moon.yaml` (atlana-moons, apiVersion `moons/v1`, schema `schemas/moon.schema.json`) é um moon. O `station validate` verifica: o schema, as regras de provider (`provider: local` precisa de `endpoint:` e não usa `auth:`) e se as skills, scripts e servidores MCP de packs que ele cita existem dentro da pasta. O bloco opcional `memory` (memória de sessões do atlana-basalto) tem `mode` (`shared`, `isolated` ou `off`; omitido é off), `namespace` (só com `isolated`; padrão `moon:<nome>`; `shared` é reservado), `read_from` (namespaces extras para ler) e `retention_days`. O campo opcional `role` (papel) é `worker` (o padrão), `orchestrator`, `watcher` ou o nome de um papel personalizado (letras minúsculas, dígitos e hífens) que o atlana-moons define em `roles:` no `moons.yaml`; o atlana não vê esse arquivo, então o moons verifica o nome e os limites do papel. O campo opcional `access` (acesso) diz o que o moon pode mudar com as ferramentas próprias do provider: `read` (ler arquivos da sua pasta), `ask` (também editar arquivos e rodar comandos, perguntando ao usuário a cada vez) ou `write` (editar arquivos da sua pasta sem perguntar; comandos ainda são perguntados). Omitido é nenhum: só chat e ferramentas MCP, como antes. `write` é só para um worker; um watcher ou um orchestrator só pode `read`. Só CLIs de assinatura fazem isso: `claude` os três, `openai` (Codex) `read` e `write`; chaves de API e outros providers nenhum. A mesma regra vale para cada modelo de `fallback`. Um script pode ter `read_only: true`, e um servidor MCP pode listar as ferramentas `read_only`: em um moon com `role`, o atlana-moons só permite essas.
- **Catálogos.** O `constellations.json` (schema `schemas/constellations.schema.json`) lista moons e packs compartilhados: `{"v": 1, "entries": [{name, kind: moon|pack, source, description, tags?, author?, role?}]}`. O `role` (papel) é só para moons: `worker`, `orchestrator` ou `watcher`, e o `station constellations check` falha se o `moon.yaml` do moon não define o mesmo papel. O atlana 0.1.25 e o moons 0.1.5 ou mais antigos recusam um catálogo que usa `role`. O `source` é `github:owner/repo//caminho@ref` ou `./caminho` dentro do repo do catálogo. O `station constellations check` valida o arquivo e cada item; o `station install <nome>` instala packs dos catálogos em `ATLANA_CONSTELLATIONS` (padrão `github:atlana-ai-hq/constellations`). Veja a ADR 0020.

## 12. Plugins nativos: `station build` (v0.1)

`station build <pack> --target <t>[,<t>] [--out dist] [--only …]` gera um artefato por target em `<out>/<target>/<nome>/`, para quem não quer a CLI. Os hooks só entram com `--only hooks`, como no `install`.

| Target | Manifesto | Skills | Rules | Subagents | Hooks | MCP |
|---|---|---|---|---|---|---|
| `claude-plugin` | `.claude-plugin/plugin.json` | `skills/` | não (plugins não carregam `CLAUDE.md`) | `agents/` | `hooks/hooks.json` | `.mcp.json` (`${CLAUDE_PLUGIN_ROOT}`) |
| `cursor-plugin` | `.cursor-plugin/plugin.json` | `skills/` | `rules/*.mdc` | não | `fallback` (`rule` vira `.mdc`) | `mcp.json` (sem servidores que usam `${PLUGIN_ROOT}`) |
| `agent-plugin` | `plugin.json` (Agent Plugins 1.0.0) | `skills/` | não | não | não | `mcp.json` (só servidores sem `${VAR}`) |

- **Hooks em plugin:** chamam `station hook dispatch` com a pasta `hooks/atlana` do plugin, então quem instala precisa do `station` no PATH.
- **`agent-plugin`:** segue os campos fechados da spec e os `$schema` exatos. Como a spec não expande variáveis de ambiente e proíbe segredos, servidores que dependem de `${VAR}` ficam de fora, com aviso.
- **Arquivos de apoio:** arquivos e pastas do pack fora dos módulos (ex.: `bin/`, `LICENSE`, `README.md`) são copiados para a raiz do artefato. Sem `README.md` no pack, o build gera um.
- **Sobrescrita:** o diretório de saída só é substituído se tiver o marcador `.atlana-build.json`; qualquer outro conteúdo é recusado.

## 13. Commands

`commands/<nome>.md` é um slash command: frontmatter com `description` (obrigatório) e `argument-hint` (opcional), e o corpo é o prompt. `$ARGUMENTS` é o texto digitado depois do comando. O nome vem do arquivo.

| Agente | Destino (user / project) | Tradução |
|---|---|---|
| Claude Code | `~/.claude/commands/` / `.claude/commands/` | igual |
| Antigravity | `~/.gemini/config/skills/<nome>/SKILL.md` / `.agents/skills/` | vira skill (no Antigravity a skill é o `/<nome>`; workflows estão descontinuados); `$ARGUMENTS` vira uma instrução |
| Cursor | `~/.cursor/commands/` / `.cursor/commands/` | Markdown puro; o Cursor anexa o texto digitado (aviso se o corpo usa `$ARGUMENTS`) |
| OpenCode | `$XDG_CONFIG_HOME/opencode/commands/` / `.opencode/commands/` | `description` + corpo; sem `argument-hint` |
| Codex, Crush, Grok | não instalado | os custom prompts do Codex foram descontinuados: use uma skill |

`$1`…`$9` só funcionam no Claude Code e no OpenCode; o `validate` avisa. No `station build`, commands entram no plugin do Claude.

## 14. Idioma da CLI

As mensagens da CLI são em inglês. Com `ATLANA_LANG=pt-BR`, ou um `LC_ALL`, `LC_MESSAGES` ou `LANG` que comece com `pt`, elas saem em português; `ATLANA_LANG=en` força o inglês. Os arquivos que o atlana grava nos agentes (rules geradas, plugins, o prefixo do prompt do Codex) são sempre em inglês, para que o hash não dependa do locale.

Comandos e flags de recuperação (§6.7–6.9):

- `station repair [--scope user|project] [--dry-run] [--yes]`: conclui uma alteração interrompida ou recupera um lock corrompido, só seguindo em frente. Mostra um plano antes, como o `install`. Sai com 0 quando está tudo limpo, com 3 se conflitos foram mantidos e com 1 se algo não pôde ser aplicado.
- `--lock-timeout <duração|0|none>` (`install`, `uninstall`, `repair`): quanto esperar enquanto outro processo do station segura o escopo. O padrão é esperar para sempre num terminal, ou 60s sem terminal ou com `--yes`. `0` falha na hora e `none` espera para sempre.
