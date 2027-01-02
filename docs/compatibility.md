# Compatibility between Station, Moons, Basalto and Constellations

Each product is released on its own. This page says which versions work together, who owns each shared format, and what to do when one changes.

**Use the latest release of each.** Only the latest releases get security fixes. The minimum versions below work, but older releases can have known problems: Basalto before v0.2.0, for example, stores some secrets that newer versions redact.

## Tested versions

Last verified on 2027-01-02. The versions come from [`compat/versions.json`](../compat/versions.json), and a test keeps this table equal to it.

| Set | Station | Moons | Basalto | Constellations | Checks |
| --- | --- | --- | --- | --- | --- |
| `current`: the latest releases, together | v0.1.29 | v0.13.1 | v0.6.0 | d63279f | pack, catalogue, moons, memory, refusals, rollback |
| `moons-minimum`: the oldest Station and Basalto for the current Moons | v0.1.28 | v0.13.1 | v0.1.0 | – | moons, memory |
| `basalto-minimum`: the oldest Station for the current Basalto pack | v0.1.21 | – | v0.6.0 | – | pack |
| `constellations-minimum`: the oldest Station for the current catalogue | v0.1.27 | – | – | d63279f | catalogue |
| `constellations-too-old`: a Station too old for the catalogue says so | v0.1.21 | – | – | d63279f | catalogue-refused |

- **`current`** is the latest release of each product, verified together.
- **A minimum** is the oldest version these checks run with, not a recommendation. Older ones may work, but nobody checks them.
- Constellations has no releases, so it is pinned by commit.

What each check does:

| Check | What it proves |
| --- | --- |
| `pack` | Station installs Basalto's pack for Claude Code. Its hooks record a session, which comes back redacted and only in its own namespace. Uninstall leaves the user's own files and settings as they were |
| `catalogue` | Station, and Moons when the set has it, accept the catalogue and its entries |
| `catalogue-refused` | A Station too old for the catalogue fails and names the field it doesn't know |
| `moons` | Station accepts the moons that Moons writes, Moons accepts the one Station writes, and `station moons` runs Moons |
| `memory` | A moon's task gets Basalto's brief, searches Basalto over MCP and is merged. Basalto then imports the moon's chat |
| `refusals` | Files from a future format version are refused by name, and Basalto says which log lines it skipped |
| `rollback` | An older Station and Basalto can read, use and uninstall what the current ones wrote |

## Operating systems

| | macOS | Linux | Windows |
| --- | --- | --- | --- |
| Station | tested | tested | tested on pull requests into `main` and weekly |
| Moons | tested | tested | released, not tested |
| Basalto | tested | tested | not tested |
| All together (`compat`) | tested | tested | not tested |

"Tested" means by each project's own checks: Linux on every pull request, macOS on a maintainer's machine before one.

## Who owns each format

The owner decides what the format is and how it changes. The order of the releases is [below](#changing-a-shared-format).

| Format | Owner | Used by | How it is versioned |
| --- | --- | --- | --- |
| Pack, `atlana.yaml` ([spec](../spec/README.md)) | Station | Basalto's pack, Constellations, every pack | `apiVersion: atlana/v1` |
| Normalized hook event ([ADR 0022](adr/0022-session-context-in-normalized-hook-input.md)) | Station | Basalto (`record --input atlana`) | No version field: fields are only added |
| Catalogue, `constellations.json` ([schema](../spec/schemas/constellations.schema.json)) | Station | Constellations, Moons, which keeps an equal copy | `"v": 1` |
| Moon, `moon.yaml` ([schema](../spec/schemas/moon.schema.json)) | Moons | Station, which keeps an equal copy; Basalto reads `name` and `memory` | `apiVersion: moons/v1` |
| Chat and channel logs under `.moons/state/` | Moons | Basalto (`import moons`) | `"v": 1` on each line |
| `basalto` commands `mcp`, `recall`, `brief` and `import moons`, and the MCP tools' names and inputs | Basalto | Moons, Basalto's pack | No version field: see below |
| `station validate`, `constellations check` and `moons`, and their exit codes | Station | Moons, the catalogues' CI | No version field: see below |

**Unknown keys are refused.** A new optional key in a moon or in the catalogue makes older versions fail. So a key is only safe to use once the products that read it have a release that knows it.

**Asking for a version:** `station --version`, `moons --version` and `basalto version`. Basalto before v0.3.0 has no such command, and its MCP server reports `dev`. Moons before v0.12.1 says `dev` after `go install`.

## Changing a shared format

**Adding** something optional, such as a key, a command or a flag, keeps the version. Release in this order:

1. The products that **read** it: they learn to accept it. For a moon key, that is Station, then Moons.
2. The product that **writes** it.
3. Files that **use** it, such as catalogue entries.
4. The versions in `compat/versions.json`, with new minimums where they are needed.

**Breaking** something, by removing or renaming it or changing what it means:

1. Raise the version in the file (`atlana/v2`, `"v": 2`). For a command, add the new form next to the old one.
2. Write an ADR in the owner's repository.
3. Readers accept both forms for at least one release, and refuse unknown versions by name.
4. Say in the release notes which versions of the other products are needed.

## Before a release

1. In the repository you release, run the checks with your build:

   ```sh
   go run github.com/atlana-ai-hq/atlana-station/compat@<version> --set current --moons ./moons
   ```

   Use `--station`, `--moons` or `--basalto` with the path of a binary, and `--pack` with a folder that has Basalto's pack. `<version>` is a Station tag or commit.
2. Release it.
3. Open a pull request in Station that moves the `current` set to the new version. Raise a minimum only when the old one fails, and say so in the release notes.

Pull requests use the fixed versions, so a release elsewhere never breaks them. A weekly run, `--set newest`, tries whatever is released that day. **A release that breaks another product can go unnoticed for up to a week.**

The checks use no AI provider, so they don't notice when Claude Code, Codex or another agent changes its own formats.

## Going back to an older version

Install the version you want, then restart the agents that are open:

```sh
go install github.com/atlana-ai-hq/atlana-station/cmd/station@v0.1.28
go install github.com/atlana-ai-hq/atlana-basalto/cmd/basalto@v0.5.0
```

- **Station and Basalto:** nothing else to do. The `rollback` check covers these two versions.
- **Going back brings the old problems back.** Basalto before v0.2.0 stores some secrets that newer versions redact, and can lose events after a crash.
- **Basalto before v0.4.0 ignores projects:** every decision applies to all of them again. After going back, also install that version's pack, because the newer rule names a flag the older program doesn't have.
- **Moons:** follow [its own steps](https://github.com/atlana-ai-hq/atlana-moons/blob/main/docs/mission-control.md#go-back), which also say what you lose. The checks here don't cover this.
