# AGENTS.md

Instructions for coding agents (and people) who edit this repository.

## What it is

A Go CLI (`cmd/station`) that validates packs in the Atlana format and installs them into AI agents. The spec lives in `spec/`; the schema `spec/schemas/atlana.schema.json` is embedded in the CLI through `spec/spec.go`.

## Map

- `cmd/station/`: `main`; it only builds the `cli.App` with the real environment and picks the language.
- `internal/cli/`: the commands (standard library `flag`, no framework).
- `internal/i18n/`: message translation. English is the source text and the catalog key; `pt_br_*.go` holds the Brazilian Portuguese catalog.
- `internal/manifest/`: loads `atlana.yaml`, validates it against the schema and validates `SKILL.md`.
- `internal/adapter/`: one adapter per agent (`Detect`, `Supports`, `SkillsRoot`). Everything that comes from the system goes through `adapter.Env`.
- `internal/installer/`: the planner (`PlanInstall`, `PlanUninstall`, `PlanRepair`), `Apply` and `Status`.
- `internal/lockfile/`: the `atlana.lock` format, reading and writing.
- `internal/flock/`: the exclusive lock between station processes (scope and source cache, ADR 0025).
- `internal/durable/`: crash-safe file writes (temp file, fsync, rename) and the hook tests use to stop a run at any step.
- `spec/schemas/`: the JSON Schemas, including the one of a local state file that isn't part of the pack format (`pending-v1.json`, ADR 0025).
- `internal/configmerge/`: non-destructive merge of agent configs (JSON, TOML and array items).
- `internal/mcpserver/`: `station mcp`, a read-only MCP server over stdio that runs CLI commands (plans only, never applies).
- `internal/hookrun/`: the dispatcher agents call from hooks (`station hook dispatch`).
- `internal/source/`: `github:owner/repo//path@ref` sources, fetched into a cache with the user's own git.
- `internal/registry/`: the Hub's local registry (`hub.yaml`).
- `internal/build/`: `station build`, native plugins (Claude, Cursor, Agent Plugins) in `dist/`.
- `internal/scan/`: `station scan`, private names (a local list, never in the repo) and `private` packs.
- `compat/`: checks that released versions of Station, Moons, Basalto and Constellations work together, in a fake home (`docs/compatibility.md`). `versions.json` holds the versions.
- `installcheck/`: installs the latest release as the README says and uses it once, on Linux, macOS and Windows (`.github/workflows/install.yml`).
- `templates/pack/`: a pack skeleton with every module; it must pass `station validate`.
- `docs/`: authoring, migration and release guides (`docs/authoring.md`, `docs/migration.md`, `docs/release.md`). The authoring and migration guides, the spec and the README also have `*.pt-BR.md` copies.
- `packs/`: example packs; all of them must pass `station validate`.
- `docs/adr/`: architecture decisions.

## Commands

```bash
scripts/ci.sh                    # every check before a PR: lint, tests here and on Linux in Docker, scan, gitleaks, compat, goreleaser check, govulncheck
scripts/ci.sh lint test          # only some steps; GitHub runs all but linux on each PR, and Windows on PRs into main
gofmt -l .                       # must print nothing
go vet ./...
go test -count=1 -race ./...      # without -count=1, caching the recovery tests takes longer than running them
go run ./cmd/station validate packs
go run ./cmd/station validate templates
go run ./cmd/station scan .         # private names from ~/.config/atlana/private-names.txt
```

## Rules

- Computing a plan **never** writes to disk. Only `installer.Apply` writes. (Two exceptions, both before the plan: fetching a remote source writes only to the `~/.cache/atlana` cache, and the CLI creates the lock files, `.atlana.lock.lck` next to `atlana.lock` and `<repo>.lck` in the cache. Lock files hold only a PID, no install state.) This covers every `Plan*` function, including `PlanRepair`.
- `station repair` runs only through `installer.Apply`: `PlanRepair` builds a `KindRepair` plan, and the CLI shows it and applies it like any other plan (ADR 0025).
- `status` and `doctor` take no locks (`.atlana.lock.lck`, cache `.lck`) and create no files: no lock, backup, pending or temp files. `--dry-run` creates none in the scope and never takes the scope lock; for a remote source it takes the cache lock, from before the fetch until the plan has been computed. `station mcp` follows the same rules: its plans are dry-runs, so it takes only the cache lock, until the plan has been computed, and never the scope lock.
- Locks are always taken cache first, then scope. Never take a cache lock while holding a scope lock.
- Never overwrite or delete a file that isn't in the lock with the same hash.
- Tests must not touch the real HOME: use `adapter.Env` with `t.TempDir()` and a fake `LookPath`.
- Changed the format? Update `spec/README.md`, the schema and the tests together, plus a new ADR if it's a relevant decision. Keep `spec/README.pt-BR.md` in sync.
- New agent: create the adapter in `internal/adapter/`, register it in `All()`, cover `Detect` and paths in tests, and update the README's support table.
- Code, comments, tests and docs are in English. User-facing messages go through `internal/i18n` with a pt-BR catalog entry (`TestCatalogCoversCode` checks it). Files written into agents are always in English, so hashes don't depend on the locale.
- New dependencies only with a reason in the PR. Today there are three: `yaml.v3`, `jsonschema/v6` and `x/text`.
- Packs in this repo are public and MIT: only original content or content under a compatible license with its source recorded. No secrets, internal company names or personal content.
- Commit messages follow Conventional Commits.
