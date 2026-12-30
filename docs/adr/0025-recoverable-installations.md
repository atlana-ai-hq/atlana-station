# ADR 0025: Recoverable installations

- Status: accepted
- Date: 2026-12-17

## Context

US-1 / Issue 1.1.1. `installer.Apply` (`internal/installer/installer.go:680-790`) writes merged configs, then files, then `atlana.lock`. Each file goes through a temp file and a rename, but there is no fsync, no journal, no signal handling and no lock between processes. Before writing, Apply re-checks only the `Base` of merged configs. Files, removals and the lock itself aren't re-checked.

Failure matrix. "Closed by" refers to the steps in [Build order](#build-order).

| Severity | Failure | Closed by |
|---|---|---|
| High | A corrupt lock blocks every command; the error is hard-coded in Portuguese at `lockfile.go:84` | 4 |
| High | Hooks fail open after a crash: the config is written before the hook files, and `Dispatch` returns 0 when the folder is missing | 4 |
| High | An edit between the plan and Apply is overwritten (breaks spec §6.2) | 3 |
| High | Two installs lose an update | 2, 3 |
| Medium | A partial update strands files | 4 |
| Medium | A half-finished clone | 4 |
| Medium | A zero-length lock after power loss | 4 |
| Medium | Owner drift on uninstall | 3 |
| Medium | A shared cache checkout | 2, 3 |
| Medium | Leftover temp files | 4 |

## Decision

The AGENTS.md invariant holds: computing a plan (`PlanInstall`, `PlanUninstall`, the new `PlanRepair`) never writes, and only `installer.Apply` writes. `status` and `doctor` take no locks and create no files. `--dry-run` never takes the scope lock and leaves the scope untouched; for a remote source it takes the cache lock, from before the fetch until the plan has been computed. `station mcp` follows the same rules: its plans are dry-runs, so it takes only the cache lock, until the plan has been computed, and never the scope lock.

### 1. Per-scope exclusive lock

- A new `internal/flock` package uses `syscall.Flock` on Unix and `LockFileEx` on Windows. No new dependency.
- The lock file is `.atlana.lock.lck`, next to `atlana.lock`. It holds the PID of the holder and is never deleted.
- The CLI takes the lock before `PlanInstall`/`PlanUninstall`/`PlanRepair`, holds it through the `[y/N]` prompt and releases it after `Lock.Save`.
- `--lock-timeout`:
  - With a TTY, the default is to wait forever, showing a "waiting…" line until Ctrl-C.
  - Without a TTY, or with `--yes`, the default is 60s, then `ErrBusy`.
  - `0` fails at once; `none` waits forever.
- Backstop: `Plan.LockBase` is the SHA256 of the raw lock bytes at plan time (`""` if there's no lock). If the lock changed, Apply returns `ErrStaleLock`.

### 2. Cache lock

- The lock file is `<cache>/sources/github/<owner>/<repo>.lck`.
- It's taken before fetch/checkout and held until the scope lock is released, so the checkout the plan read can't change under Apply.
- The order is always cache, then scope. A catalogue repo's lock is released as soon as the catalogue has been read.

### 3. Apply re-checks everything before the first write

- File actions also get `Action.Base`: the destination's hash at plan time, `""` if it was absent.
- Before anything is written, Apply checks every destination against `Base` (for a file's `OpRemove`, that's its `SHA256`) and every pack file against `Action.SHA256`.
- The freshly loaded lock must match `LockBase`. The same bytes mean the same owners, so the owners need no separate check.
- The destinations and the lock are checked once more after the prepare phase, right before the commit. Only an edit in the instant between that check and the rename of that file can still be lost: no file system call compares and replaces at once.
- On any mismatch it returns `ErrStale`, `ErrSourceChanged` or `ErrStaleLock`, and nothing is written.
- Pack files are hashed again during the copy, which is part of the prepare phase: a pack file that changes in that short window stops Apply with `ErrSourceChanged`, and nothing is written.

### 4. Prepare, then commit

- **Prepare.** All content goes to temp files first. The prefix is `.atlana-tmp-`, which can't match `.atlana-build.json`. Pack files are hashed during the copy and checked against `Action.SHA256`; a mismatch is `ErrSourceChanged`.
- **Commit order:**
  - installs: pack files → configs → removals of dropped files → lock;
  - uninstalls: configs → files → lock.
- `Dispatch` keeps failing open. The write order closes the gap, because an agent config never points at a hook script that isn't there yet (install) or that is already gone (uninstall).

### 5. fsync

- The sequence per file is: `Chmod`, `Sync` the temp file, rename, then `Sync` the parent directory. Directory syncs are done once per phase.
- The directory sync is skipped on Windows and on filesystems that refuse it.

### 6. Backup and repair

- Before `Save` replaces a valid lock, it copies it to `.atlana.lock.bak` and fsyncs the copy. A corrupt lock never overwrites a good backup.
- Invalid JSON or a zero-length file is `lockfile.ErrCorrupt`, with an i18n message. This replaces the hard-coded Portuguese at `lockfile.go:84`.
- Commands that write refuse a corrupt lock and point to `station repair --scope <s>`. `status` reads the `.bak` and says so.
- `station repair [--scope user|project] [--dry-run] [--yes]`: `PlanRepair` builds a `KindRepair` plan without writing, and `installer.Apply` runs it.
- Without a `.bak`, repair starts an empty lock and keeps the corrupt file as `atlana.lock.corrupt-<UTC ts>`.

### 7. Roll forward; no rollback

- **Pending file.** `.atlana.lock.pending` has mode 0600 and holds hashes only: no file contents, secrets, env values or URLs with credentials.
  - It's written and fsynced at the start of prepare, right after the new lockfile is staged and before any other temp file or folder. A kill during prepare can then be repaired too, and its temp files found. An error or Ctrl+C during prepare removes it.
  - In the project scope, its paths must be inside the project, also after resolving links: a cloned repo could carry a pending file. If a folder is a link that leaves the project, `repair` refuses, and the user has to delete the pending file and install again.
  - It's deleted only after `Save`, the directory fsync and the temp cleanup. The unlink is fsynced too.
- **If a pending file exists:** `install` and `uninstall` refuse with `ErrPendingChange` and point to `station repair`. `status` only warns.
- **Roll-forward table**, per path in the pending file:

  | Current state on disk | Result |
  |---|---|
  | hash == `after` | done |
  | hash == `before`, or missing on a create | re-apply, if the pack at `lockBase` resolves and its SHA256 matches; otherwise mark it as not applied |
  | missing on a remove | done |
  | differs from both | conflict: never overwritten; ownership of that path or key is dropped |

  The lock is then rebuilt from the current lock plus the confirmed `after` states.
- **Exit codes:** 0 if clean, 3 if there were conflicts, 1 if something couldn't be applied because its pack isn't available or changed (the lock then keeps the old version).
- **`created[]`:** repair keeps `MarkCreated`, and calls `ForgetCreated` if the file was removed. A restore from `.bak` merges `created` from the pending file.
- **Half clone:**
  - Clones go to `<repo>.tmp-<pid>` and are renamed into place while the cache lock is held.
  - A `.tmp-*` dir, or a `.git` where `git rev-parse HEAD^{commit}` or `git cat-file -e` fails, is treated as a half clone: it's removed (`RemoveAll`) and cloned again.
- **Signals** (`signal.NotifyContext`):
  - Before the commit: abort, clean the temp files, exit 130.
  - During the commit: the signal is deferred and the CLI prints "finishing… press Ctrl+C again to force".
  - A second signal exits at once and leaves the pending file for `repair`.
- **Temp sweep:** only inside `pending.tempDirs`, and only if the pending file's PID is dead or the scope lock is held.

## Alternatives

- Rollback journal: it would have to store old contents (secrets included) and doubles the I/O.
- An `O_EXCL` sentinel file: a crash leaves it behind, and stale detection is guesswork.
- `gofrs/flock`: a dependency for about 60 lines of syscalls.
- One global lock: it serializes unrelated scopes and projects.
- A lock taken only inside Apply: it leaves a TOCTOU window between the plan and the apply.
- SQLite/bbolt: a new storage engine and dependency for one small JSON file.
- A staging dir + symlink swap: agents read real paths spread over many roots; it doesn't fit.
- Auto-repair on the next install: it changes state the user didn't ask to change, without a plan.
- `atlana.lock` v2: everything new fits in side files, so the format doesn't need to change.

## Consequences

- **Positive:**
  - no lost updates;
  - any crash can be recovered;
  - a corrupt lock is contained and can be recovered;
  - writes are durable.
- **Negative:**
  - 2–3 extra files per scope (`.atlana.lock.lck`, `.atlana.lock.bak`, sometimes `.atlana.lock.pending`), which need `.gitignore` guidance in the project scope;
  - a few ms of fsync per file;
  - a new `repair` command.
- **Risks:**
  - NFS/SMB: on `ENOLCK`/`EOPNOTSUPP`, the CLI warns and goes on; `LockBase` still catches races.
  - Windows rename: retried 3× with backoff, then `ErrBusy`.
  - Users commit `.lck`: the CLI prints the lines to add to `.gitignore`.
  - Someone edits the pending file: strict decoding turns it into `ErrCorruptPending`.
  - A deferred signal looks like a hang: the "finishing" message is shown.

## Schema

- **`atlana.lock`:** no change. `SchemaVersion` stays 1, and `.bak` is a byte copy.
- **`.atlana.lock.pending` v1:** schema in [`spec/schemas/pending-v1.json`](../../spec/schemas/pending-v1.json). It's decoded strictly (`DisallowUnknownFields`), and `version != 1` is `ErrCorruptPending`. `pack` may be empty, because a repair covers a whole scope.

  ```text
  {version: 1, pid: int, startedAt: RFC3339,
   kind: "install|uninstall|repair", pack: "name@version|''", scope: "user|project",
   lockBase: "sha256|''", created: [path], tempDirs: [dir],
   actions: [{path, key, op, before, after}]}
  ```

- **New installer API:**
  - `Plan.LockBase`;
  - `Action.Base` for file actions too;
  - `KindRepair` (`cli.go:420` and `cli.go:452` treat it like an uninstall: no lock-only apply, no export notes);
  - `PlanRepair`, which is pure.
- **New errors:** `ErrStaleLock`, `ErrSourceChanged`, `ErrPendingChange`, `ErrBusy`, `lockfile.ErrCorrupt` and `ErrCorruptPending`.

## i18n

The rows below document the plan. Each code step adds its own rows in the same PR, because `TestCatalogCoversCode` fails on rows that the code doesn't use. The tone matches the catalog ("não dá para…", "rode de novo").

**`pt_br_flock.go` (new)**

| en (msgid) | pt-BR |
|---|---|
| `another station process (pid %d) is changing %s; waiting...` | `outro processo do station (pid %d) está alterando %s; aguardando...` |
| `timed out waiting for the lock on %s (held by pid %d)` | `tempo esgotado aguardando o lock de %s (mantido pelo pid %d)` |
| `another station process (pid %d) is changing %s; try again later` | `outro processo do station (pid %d) está alterando %s; tente de novo mais tarde` |
| `another station process is changing this scope; try again later` (`ErrBusy`) | `outro processo do station está alterando este escopo; tente de novo mais tarde` |
| `file locking isn't supported on %s; concurrent runs aren't protected` | `%s não suporta lock de arquivos; execuções simultâneas não ficam protegidas` |
| `%s isn't a regular file; remove it and run again` | `%s não é um arquivo comum; remova-o e rode de novo` |

**`pt_br_lockfile.go`**

| en (msgid) | pt-BR |
|---|---|
| `%s is corrupted: %v` (replaces `lockfile.go:84`) | `%s corrompido: %v` |
| `the lockfile is corrupted` (`ErrCorrupt`) | `o lockfile está corrompido` |
| `%s is empty` | `%s está vazio` |

**`pt_br_installer.go`**

| en (msgid) | pt-BR |
|---|---|
| `%s: %s changed since the plan; nothing was written, run again` | `%s: %s mudou desde o plano; nada foi gravado, rode de novo` |
| `the lockfile changed since the plan; nothing was written, run again` (`ErrStaleLock`) | `o lockfile mudou desde o plano; nada foi gravado, rode de novo` |
| `the pack changed after planning` (`ErrSourceChanged`) | `o pack mudou depois do plano` |
| `an interrupted change is pending` (`ErrPendingChange`) | `há uma alteração interrompida pendente` |
| `an interrupted change was found in %s; run %s` | `uma alteração interrompida foi encontrada em %s; execute %s` |
| `the pending change file is corrupted; nothing was done` (`ErrCorruptPending`) | `o arquivo da alteração pendente está corrompido; nada foi feito` |
| `%s is corrupted; run %s` | `%s corrompido; execute %s` |
| `Plan: repair (scope %s)` | `Plano: reparar (escopo %s)` |
| `%s: already applied` | `%s: já aplicado` |
| `%s: not applied; the pack at %s isn't available or changed` | `%s: não aplicado; o pack em %s não está disponível ou mudou` |
| `%s: changed by someone else; kept as it is, and atlana no longer owns it` | `%s: alterado por outra pessoa; mantido como está, e o atlana deixa de ser dono dele` |
| `restoring the lockfile from %s` | `restaurando o lockfile a partir de %s` |
| `no backup found; starting with an empty lockfile (kept %s)` | `nenhum backup encontrado; começando com um lockfile vazio (o original ficou em %s)` |
| `nothing to repair in %s` | `nada para reparar em %s` |

**`pt_br_source.go`**

| en (msgid) | pt-BR |
|---|---|
| `%s: found a half-finished clone; cloning again` | `%s: clone pela metade encontrado; clonando de novo` |
| `couldn't move the clone of %s into the cache: %v` | `não deu para mover o clone de %s para o cache: %v` |

**`pt_br_cli.go`**

| en (msgid) | pt-BR |
|---|---|
| `invalid --lock-timeout %q: use a duration like 30s, 0 or "none"` | `--lock-timeout inválido %q: use uma duração como 30s, 0 ou "none"` |
| ``%d conflict(s) were kept as they are; resolve them by hand and run `station repair` again`` | ``%d conflito(s) foram mantidos como estão; resolva à mão e rode `station repair` de novo`` |
| `finishing the current change; press Ctrl+C again to force` | `terminando a mudança atual; aperte Ctrl+C de novo para forçar` |
| `interrupted; nothing was changed` | `interrompido; nada foi alterado` |
| `tip: add these to .gitignore; they are local state: %s` | `dica: adicione ao .gitignore; são estado local: %s` |
| `warning: %s is corrupted; showing the backup %s` | `aviso: %s corrompido; mostrando o backup %s` |
| `Repaired. Lock: %s` | `Reparado. Lock: %s` |

**`pt_br_us4.go` (help)**

The help text is one catalog key, so the English and pt-BR versions change together. It gains:

- the command line `repair [--scope user|project] [--dry-run] [--yes]`;
- the flag line `--lock-timeout 60s` ("how long to wait for another station process; 0 fails at once, none waits forever" / "quanto esperar por outro processo do station; 0 falha na hora, none espera para sempre").

The `repair` help line reads "finish an interrupted install/uninstall" / "conclui um install/uninstall interrompido", because repair only rolls forward and never undoes anything.

## Build order

Steps 1–4 and most of step 5 shipped in PR #36; the Windows run came in PR #37. CI runs the tests on Linux and Windows.

What the tests don't show:

- a real power loss: truncated temp files are injected, and the fsync calls and their order are checked, but not what a disk keeps;
- hooks on Windows: they're shell scripts, and `validate` refuses a pack with hooks there because Windows has no executable bit.

1. **Docs** (this ADR, spec, pending schema, AGENTS.md).
   - [x] ADR, `spec/README.md` + `spec/README.pt-BR.md` §6/§11/§14, `spec/schemas/pending-v1.json`, AGENTS.md rules.
   - [x] No Go code, catalog or test changes.
2. **Locking.**
   - [x] `internal/flock` (Unix `Flock`, Windows `LockFileEx`), no new dependency.
   - [x] The scope lock wraps plan → prompt → `Save`; the cache lock comes first; a catalogue lock is released after reading.
   - [x] `--lock-timeout` follows the TTY / `--yes` / `0` / `none` rules; `ErrBusy`.
   - [x] `Plan.LockBase` is recorded (step 3 checks it).
   - [x] `status` and `doctor` create no files and take no locks; `--dry-run` and MCP take only the cache lock of a remote source, until the plan has been computed, and leave the scope untouched (tested).
3. **Apply re-checks.**
   - [x] `Action.Base` for files, checked against every destination.
   - [x] The hash of every `OpRemove` and the owners against the fresh lock are checked.
   - [x] `LockBase` is checked → `ErrStaleLock`; `ErrSourceChanged` is returned when a pack file's hash differs during the copy.
   - [x] A mismatch writes nothing (tested by editing between the plan and Apply).
4. **Durability + recovery, as ONE release.**
   - [x] fsync sequence (file, rename, dir per phase; skipped where unsupported).
   - [x] `.bak`, `lockfile.ErrCorrupt` with i18n, writers refuse, `status` reads `.bak`.
   - [x] `.atlana.lock.pending` (0600, hashes only) is written before the first rename and removed last.
   - [x] `station repair`: `PlanRepair` is pure, Apply runs it; exit 0/3; `.corrupt-<ts>` without a backup; `created[]` handled.
   - [x] The commit order means hooks never point at missing scripts.
   - [x] Half-clone detection and atomic clone; temp sweep; signal handling (130, deferred, forced).
5. **QA.**
   - [x] N parallel processes produce the same result as running them one after another.
   - [x] Parallel fetches of the same repo.
   - [x] A kill at every commit step, followed by `repair`, ends consistent.
   - [x] Injected truncation and fsync drops.
   - [x] A writer racing Apply.
   - [x] `TestCatalogCoversCode` passes.
