## What and why

<!-- One change per PR. Link the issue if there is one. -->

## Checklist

- [ ] `gofmt -l .` prints nothing, and `go vet ./...` and `go test -race ./...` pass
- [ ] `station validate packs` and `station validate templates` pass
- [ ] Planning still never writes to disk, and no file outside the lock is overwritten or deleted
- [ ] Tests don't touch the real `HOME`
- [ ] Format changes update `spec/README.md`, the schema, the tests and, if relevant, a new ADR
- [ ] New agent: adapter in `All()`, `Detect` and path tests, README support table
- [ ] No secrets, internal company names or personal content
- [ ] Conventional Commits message
