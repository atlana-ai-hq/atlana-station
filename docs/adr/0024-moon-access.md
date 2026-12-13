# ADR 0024: Moon access

- Status: accepted
- Date: 2026-12-12

## Context

Until now a moon (atlana-moons) could only chat and call MCP tools: the provider CLIs' own file and shell tools were off. A worker that should build code needed an MCP server for it. atlana-moons US-37 adds `access`, so a moon file can say what the moon may change. Catalogues of shared moons are checked by `atlana validate`, so Station must accept the field and refuse the combinations moons refuses.

## Decision

`moon.yaml` gains the optional `access`: `read`, `ask` or `write`. Omitted keeps today's behaviour (no built-in tools).

- Role: `write` only for a worker (the default role); a watcher or an orchestrator at most `read`.
- Provider: only a subscription CLI can do it. `claude` does all three (`ask` goes through its permission prompt tool); `openai` (the Codex CLI) does `read` and `write` (its sandbox), not `ask`, because `codex exec` has no prompt. API keys and the other providers are chat only and refuse any access.
- Each `fallback` model is checked the same way, so a backup never runs with less control than the moon asked for.
- The refusal names the providers that can do the level.

The provider table is a copy of what moons' drivers report (`Capabilities()`); the two change together, like the schema.

## Alternatives

- A free list of built-in tools in `moon.yaml`: more power, but every shared moon would need reviewing tool by tool; three levels are easy to read in `moons add`.
- Allowing `access` on any provider and ignoring it where unsupported: a moon would silently do less (or, through a fallback, ask less) than its file says.

## Consequences

- atlana 0.1.26 or older refuses a moon that sets `access` (unknown field).
- moons bumps `ATLANA_VERSION` in its schema check after this release.
