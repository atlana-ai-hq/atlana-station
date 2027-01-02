<p align="center"><img src="docs/assets/readme-logo.png" alt="Atlana Station" width="96" height="96"></p>

<h1 align="center">Atlana Station</h1>
<p align="center"><sub>Parte do <a href="https://github.com/atlana-ai-hq"><img src="https://raw.githubusercontent.com/atlana-ai-hq/.github/main/brand/favicon.svg" width="14" height="14" alt=""> Atlana</a></sub></p>

**Atlana Station — um formato, todos os agentes.** Escreva skills, subagents, hooks e servidores MCP uma vez, no formato Atlana, e instale só o que quiser no Cursor, no Claude Code, no Codex, no Antigravity, no OpenCode e em outros agentes.

> Status: **v0.1**, formato `atlana/v1`. Veja o que cada agente recebe em [Suporte atual](#suporte-atual).

[Site](https://atlana-website.vercel.app/) · [English](README.md)

## Por que

Cada agente de IA guarda as mesmas coisas em lugares e formatos diferentes (`.cursor/`, `.claude/`, `.codex/`, `.opencode/`…). Quem mantém um conjunto de skills acaba copiando arquivo à mão, sem saber o que instalou onde e sem um jeito seguro de desinstalar.

O Atlana resolve isso com três peças:

1. **Formato aberto.** Usa os padrões que já existem ([Agent Skills](https://agentskills.io), `AGENTS.md`, `mcp.json` de Agent Plugins) e só define o que falta (hooks e subagents genéricos) num `atlana.yaml` pequeno por pack. Veja a [spec](spec/README.pt-BR.md).
2. **Adaptadores por agente.** Cada agente é um arquivo em Go que sabe detectar o agente e traduzir o pack para os caminhos dele. Suportar um agente novo é escrever um adaptador.
3. **Instalação segura.** Mostra o plano antes de aplicar, nunca sobrescreve arquivo que não é dele e registra tudo num `atlana.lock`, então `status` e `uninstall` são exatos.

## Instalação

| Sistema | Como instalar |
|---|---|
| macOS | `go install` (abaixo). O binário do release ainda não é assinado pela Apple, e o Gatekeeper bloqueia a execução. Não remova a quarentena para contornar. |
| Linux e Windows | `go install` ou o binário do [release](https://github.com/atlana-ai-hq/atlana-station/releases/latest) (confira com `checksums.txt`). No Windows, packs com hooks são recusados: hooks são scripts de shell |

Com Go 1.21 ou mais novo, que baixa a versão do Go que o Station precisa:

```bash
go install github.com/atlana-ai-hq/atlana-station/cmd/station@latest
```

No Linux, `brew install --cask atlana-ai-hq/tap/station` também funciona. No macOS, ele será o jeito recomendado quando o binário de macOS for assinado e notarizado ([docs/release.md](docs/release.md#secrets)).

O comando se chamava `atlana` antes da v0.1.19. O `go install` traz só o `station`; os binários ainda têm o `atlana`, que mostra um aviso e será removido.

**Para remover o Station**, primeiro rode `station status` e `station uninstall <pack>` para cada pack, e depois apague o programa `station`. O lock e as configurações ficam em `~/.config/atlana`, e o cache em `~/.cache/atlana`.

## Uso

```bash
station doctor                         # quais agentes estão instalados e o que cada adaptador suporta
station validate packs                 # valida atlana.yaml + SKILL.md de todos os packs

# ver o plano sem mexer em nada
station install packs/hello --only skills --agent cursor,claude --dry-run

# aplicar (pergunta antes; em CI use --yes)
station install packs/hello --only skills --agent cursor,claude

station status                         # o que está instalado e se alguém editou
station uninstall hello                # remove exatamente o que o lock registrou
station repair                         # conclui um install/uninstall interrompido
```

Se um install ou uninstall for morto no meio, ou o `atlana.lock` corromper, o `status` avisa e os comandos que gravam se recusam até você rodar `station repair` (com `--scope project` num projeto). Ele mostra o plano antes, só conclui o que foi começado e nunca sobrescreve suas edições: avisa quais são e sai com código 3. Num projeto, adicione `.atlana.lock.*` ao `.gitignore`; esses arquivos são estado local ([ADR 0025](docs/adr/0025-recoverable-installations.md)).

Flags de `install` e `uninstall` (`repair` aceita `--scope`, `--dry-run`, `--yes` e `--lock-timeout`):

| Flag | O que faz |
|---|---|
| `--agent cursor,claude` | agentes alvo (padrão: os detectados pelo `doctor`) |
| `--only skills` | módulos: `rules`, `skills`, `agents`, `hooks`, `commands`, `mcp` |
| `--scope user\|project` | `~` (padrão) ou o diretório atual |
| `--dry-run` | só mostra o plano |
| `--yes` | aplica sem perguntar |
| `--lock-timeout 60s` | quanto esperar enquanto outro processo do station altera o mesmo escopo: uma duração, `0` (falha na hora) ou `none` (espera para sempre). Padrão: para sempre num terminal; `60s` sem terminal ou com `--yes` |

Exemplo de plano, com `ATLANA_LANG=pt-BR` (ou um locale `pt_*`); sem isso, as mensagens saem em inglês:

```text
Plano: instalar hello@0.1.0 (escopo user)
  criar     [cursor/skills] ~/.cursor/skills/conventional-commit-message/SKILL.md
  criar     [claude/skills] ~/.claude/skills/conventional-commit-message/SKILL.md
Resumo: 2 criar · lock: ~/.config/atlana/atlana.lock
```

### Como servidor MCP

`station mcp` é um servidor MCP via stdio, para um agente chamar o próprio Station. As tools são só leitura: `doctor`, `validate`, `status`, `plan_install`, `plan_uninstall`, `registry_list` e `scan`. As duas `plan_*` só rodam com `--dry-run`; aplicar um plano é sempre um passo do usuário no terminal.

Para registrá-lo em todos os agentes detectados que aceitam MCP, instale o pack `atlana-mcp` (o `station` precisa estar no PATH que o agente enxerga):

```bash
station install packs/atlana-mcp --only mcp
```

### Criar um moon

`station new moon` escreve a pasta de um moon para o [atlana-moons](https://atlana-website.vercel.app/moons) (padrão `./.moons/moons/<nome>/moon.yaml`), verificada antes de ser escrita:

```bash
station new moon hello --provider claude --purpose "Um primeiro moon para testar." --task "Dizer oi"
```

`--provider`, `--purpose` e pelo menos uma `--task` são obrigatórios. Opcionais: `--auth api_key`, `--endpoint` (só para `--provider local`), `--model`, `--role` (`worker`, `orchestrator` ou `watcher`; sem ela, o moon fica sem papel), `--channel`, `--budget`, `--max-tokens`, `--dir` e `--force`. O `moons new <nome>` aceita as mesmas flags e escreve o mesmo arquivo; ele também aceita `--fallback` para modelos reserva.

O `station validate` confere todo o formato moons/v1, incluindo `provider: openrouter` (só com chave de API) e `fallback:`, uma lista de até 5 modelos reserva com as mesmas regras de `provider`, `auth`, `model` e `endpoint` do modelo principal.

### Criar pelo seu agente

O pack `authoring` ensina seu agente a criar moons, skills e packs:

```bash
station install github:atlana-ai-hq/atlana-station//packs/authoring@v0.1.29
```

Depois peça ao agente: "create a moon", "create a skill" ou "create a pack". Ele também pode salvar uma cópia no seu próprio repositório de packs, numa branch nova com um commit; ele nunca faz push. Antes, diga ao atlana onde fica esse repositório:

```bash
station registry add my-packs github:you/packs --path ~/code/packs
```

### Station e Moons

O Station cria, confere e compartilha moons. O [moons](https://atlana-website.vercel.app/moons) os roda: chat, provedores, chaves e uso. São programas separados, então suas chaves e o runtime ficam fora do Station. Com o moons instalado, `station moons …` o roda para você com os mesmos argumentos, por exemplo `station moons`, `station moons usage` ou `station moons login claude`. Sem o moons, ele mostra onde baixar.

## Escrevendo um pack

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
description: Pack de exemplo com uma skill genérica.
license: MIT
modules:
  skills: [conventional-commit-message]
```

Para criar o seu, parta de [`templates/pack`](templates/pack) e siga o [guia de autoria](docs/authoring.pt-BR.md). Já tem skills e regras soltas nos agentes? Veja o [guia de migração](docs/migration.pt-BR.md).

Rode `station validate packs/hello` antes de abrir um PR. O schema completo está em [`spec/schemas/atlana.schema.json`](spec/schemas/atlana.schema.json).

## Suporte atual

| Agente | Detecção | Skills | Rules | Subagents | Hooks | MCP | Commands |
|---|---|---|---|---|---|---|---|
| Cursor | ✅ | ✅ | ✅ (project) | ✅ | ✅ | ✅ | ✅ |
| Claude Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ |
| Codex CLI | ✅ | ✅ | ✅ (manual) | ✅ (TOML) | ✅ (confiar uma vez) | ✅ | ➖ (use skills) |
| Antigravity (`agy`) | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ (user) | ✅ (vira skill) |
| Grok Bot | ✅ | ✅ (exporta) | ➖ | ➖ | ➖ | ➖ | ➖ |
| Crush | ✅ | ✅ | ➖ | ➖ | ➖ | ➖ | ➖ |
| OpenCode | ✅ | ✅ | ✅ (`instructions`) | ✅ | ✅ (plugin) | ✅ | ✅ |

➖ quer dizer que o Atlana não instala esse módulo nesse agente; o plano avisa quando pula.

No Grok Bot, `install --agent grok` exporta as pastas `SKILL.md` (formato Agent Skills) para `~/.config/atlana/exports/grok/skills/` (ou `.atlana/exports/grok/skills/` com `--scope project`), e você envia cada pasta pelo Grok. Lock, `status` e `uninstall` funcionam igual. Sem MCP remoto nem sync automático no v1 ([ADR 0002](docs/adr/0002-grok-exports-skills.md)).

Rules nunca mexem no seu `CLAUDE.md` ou `AGENTS.md`: o Atlana grava só arquivos próprios. No Claude Code, no Cursor, no Antigravity e no OpenCode eles são carregados sozinhos; no Codex você referencia o arquivo no seu `AGENTS.md` ([ADR 0003](docs/adr/0003-rules-in-own-files.md)).

Servidores MCP entram por merge na config do agente (`~/.claude.json`/`.mcp.json`, `.cursor/mcp.json`, `.codex/config.toml`, `opencode.json`, `~/.gemini/config/mcp_config.json`): o resto do arquivo fica como estava, e o lock guarda o hash de cada servidor, não do arquivo. Em `env` e `headers` o pack só pode usar `${VAR}` (ou `Bearer ${VAR}`); valores literais são erro no `validate` ([ADR 0004](docs/adr/0004-mcp-merge-with-ownership-in-lock.md)).

Packs remotos: `station install github:owner/repo//caminho@ref` busca com o seu `git` (repos privados funcionam com `gh auth login` ou SSH), guarda em cache e grava no lock o commit exato. O registry local (`station registry add|list|remove`, em `~/.config/atlana/hub.yaml`) dá nomes curtos às origens (`station install meus-packs//packs/work`) e esconde os privados que você não acessa ([ADR 0006](docs/adr/0006-remote-sources-and-registry.md)). O `--path <pasta>` registra onde você clonou uma origem (`station registry add my-packs github:you/packs --path ~/code/packs`); as skills de autoria salvam cópias lá. O `station registry list --json` mostra as entradas para scripts e skills.

Quem não quer a CLI pode receber plugins nativos: `station build my-pack --target claude-plugin,cursor-plugin,agent-plugin` gera cada um em `dist/` ([ADR 0007](docs/adr/0007-native-plugin-build.md)).

Hooks só entram com `--only hooks`. Os scripts vão para uma pasta do Atlana, e a config do agente ganha um item por evento que chama `station hook dispatch`. O dispatcher normaliza o payload, aplica `match` e repassa `exit 2` (negar). Instale a CLI com `go install`, porque o caminho do binário fica gravado na config. No Cursor os itens vão em `.cursor/hooks.json` (ou `~/.cursor/hooks.json`) com `"version": 1` e `{command}` flat. No Codex vão em `.codex/hooks.json`, e o Codex só roda o hook depois de você confiar uma vez. Agentes sem hooks seguem o `fallback` do hook (`rule`, `skip` ou `fail`) ([ADR 0005](docs/adr/0005-subagents-and-hooks-with-dispatcher.md)).

## Desenvolvimento

```bash
go test ./...
go vet ./...
go run ./cmd/station validate packs
```

As versões de Station, Moons e Basalto que funcionam juntas estão em [compatibilidade](docs/compatibility.md) (em inglês). Decisões de arquitetura ficam em [`docs/adr/`](docs/adr/). Instruções para agentes de código estão em [`AGENTS.md`](AGENTS.md).

## Licença

[MIT](LICENSE)
