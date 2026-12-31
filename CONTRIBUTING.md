# Contributing to Atlana

Thanks for helping. Issues and pull requests are welcome in English or Portuguese.

## Before you start

- **Bugs:** open an issue with the bug template. Include `station version`, your OS, the agent, and the plan output (`--dry-run`).
- **New agent or module:** open an issue first with the "New agent" template, so we can agree on the format before you write the adapter.
- **Security problems:** don't open a public issue; see [SECURITY.md](SECURITY.md).

## Development

You need Go 1.27.5+. Before you open a pull request, run every check with `scripts/ci.sh` (it needs gitleaks, goreleaser and Docker), or only some of them with, for example, `scripts/ci.sh lint test`. One by one:

```bash
gofmt -l .                       # must print nothing
go vet ./...
go test -race ./...
go run ./cmd/station validate packs
go run ./cmd/station validate templates
```

[`AGENTS.md`](AGENTS.md) has the map of the code and the rules every change follows. The most important ones:

- Computing a plan **never** writes to disk. Only `installer.Apply` writes.
- Never overwrite or delete a file that isn't in the lock with the same hash.
- Tests never touch the real `HOME`: use `adapter.Env` with `t.TempDir()` and a fake `LookPath`.
- Changing the format means updating `spec/README.md`, the schema and the tests together, plus a new ADR in `docs/adr/` for relevant decisions.
- A new agent needs an adapter in `internal/adapter/`, registered in `All()`, tests for `Detect` and paths, and a row in the README's support table.
- CLI messages are written in English. Wrap a new one in `i18n.T`, `i18n.Sprintf`, `i18n.Errorf` or `i18n.New` and add its Brazilian Portuguese translation to `internal/i18n/pt_br_<package>.go`; a test fails if you forget.
- New dependencies need a reason in the PR. Today there are three: `yaml.v3`, `jsonschema/v6` and `x/text`.

## Packs

Packs in this repo are public and MIT licensed. Only add content you wrote, or content under a compatible license with its source recorded. No secrets, internal company names or personal content.

## Commits and pull requests

- Commit messages follow [Conventional Commits](https://www.conventionalcommits.org/) (`feat(adapter): …`, `fix(installer): …`, `docs: …`). The release changelog is built from them.
- Keep a PR to one change, and fill in the PR checklist.
- CI runs the checks above, `goreleaser check` and gitleaks on each pull request, through `scripts/ci.sh`. It doesn't run them again after a merge. The Windows tests run only on pull requests into `main` and weekly.

By taking part, you agree to follow the [Code of Conduct](CODE_OF_CONDUCT.md).
