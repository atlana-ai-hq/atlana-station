#!/usr/bin/env bash
# The project's checks, in one place. GitHub Actions runs lint, test, scan,
# compat, release and vuln on each pull request; run everything on your machine
# before you open one: macOS is your Mac, Linux runs in Docker. Windows runs
# only on GitHub, on pull requests into main and weekly.
#
#   scripts/ci.sh            everything: lint test scan compat release vuln linux
#   scripts/ci.sh lint test  only those steps
#
# The scan checks private names from ~/.config/atlana/private-names.txt or
# ATLANA_PRIVATE_NAMES, and warns when there are none. gitleaks and
# goreleaser must be installed for the scan and release steps.
set -euo pipefail

repo=$(cd "$(dirname "$0")/.." && pwd)
cd "$repo"

# Pinned tool versions. Bump them on purpose: a new staticcheck can add checks.
STATICCHECK_VERSION=2026.2.2
GOVULNCHECK_VERSION=v1.10.0
GITLEAKS_VERSION=8.30.1
GO_IMAGE=golang:1.27

step() { printf '\n== %s\n' "$*"; }
need() { command -v "$1" >/dev/null || { echo "$1 isn't installed: $2" >&2; return 1; }; }

run_lint() {
	step gofmt
	local unformatted
	unformatted=$(gofmt -l .)
	if [ -n "$unformatted" ]; then
		echo "Files not formatted with gofmt:"; echo "$unformatted"; return 1
	fi
	step go vet
	go vet ./...
	step "go vet for Windows (the moons hand-off has a Windows path)"
	GOOS=windows go vet ./...
	step "staticcheck $STATICCHECK_VERSION"
	go run "honnef.co/go/tools/cmd/staticcheck@$STATICCHECK_VERSION" ./...
}

run_test() {
	step "go test -race ($(go env GOOS))"
	# -count=1: caching the result means hashing every file the recovery
	# tests opened, which takes longer than running them.
	go test -count=1 -race -cover ./...
	step "station validate packs and templates"
	go run ./cmd/station validate packs
	go run ./cmd/station validate templates
}

run_scan() {
	step "station scan"
	go run ./cmd/station scan .
	step "gitleaks"
	if [ -n "${GITHUB_ACTIONS:-}" ] && ! command -v gitleaks >/dev/null; then
		local bin
		bin=$(mktemp -d)
		curl -sSL "https://github.com/gitleaks/gitleaks/releases/download/v${GITLEAKS_VERSION}/gitleaks_${GITLEAKS_VERSION}_linux_x64.tar.gz" | tar xz -C "$bin" gitleaks
		PATH="$bin:$PATH"
	fi
	need gitleaks "brew install gitleaks (CI uses $GITLEAKS_VERSION)"
	gitleaks git --redact --no-banner .
}

run_compat() {
	local bin
	bin=$(mktemp -d)
	go build -o "$bin/station" ./cmd/station
	step "this station with the current releases (docs/compatibility.md)"
	go run ./compat --set current --station "$bin/station"
	step "released versions together"
	go run ./compat
	rm -rf "$bin"
}

# The weekly run: not in the default steps, because a release elsewhere can
# fail it without a change here.
run_newest() {
	step "the newest releases together"
	go run ./compat --set newest
}

# The latest release, installed as the README says. Not in the default steps:
# it tests what is published, not this checkout.
run_install() {
	step "install the latest release ($(go env GOOS))"
	go run ./installcheck
}

run_release() {
	step "goreleaser check"
	need goreleaser "brew install goreleaser"
	goreleaser check
}

run_vuln() {
	step "govulncheck $GOVULNCHECK_VERSION"
	# Fails when a known vulnerability is reachable from our code.
	go run "golang.org/x/vuln/cmd/govulncheck@$GOVULNCHECK_VERSION" ./...
}

run_linux() {
	step "test on Linux ($GO_IMAGE in Docker)"
	if ! docker info >/dev/null 2>&1; then
		echo "Docker isn't running: start it, or leave out the linux step." >&2
		return 1
	fi
	# The source is mounted read-only and copied, so the container never
	# writes to your checkout. The volumes keep Go's caches between runs. In a
	# git worktree .git is a file naming a path on this machine, which the
	# container doesn't have, so the copy gets an empty repository instead.
	docker run --rm --cpus=2 \
		-v "$repo":/src:ro -v atlana-gomod:/go/pkg/mod -v atlana-gocache:/root/.cache/go-build \
		"$GO_IMAGE" bash -c '
			set -e
			cp -a /src /w && cd /w
			if [ -f .git ]; then rm .git && git init -q; fi
			scripts/ci.sh test compat'
}

steps=("$@")
[ ${#steps[@]} -gt 0 ] || steps=(lint test scan compat release vuln linux)
for s in "${steps[@]}"; do
	case $s in
	lint | test | scan | compat | newest | install | release | vuln | linux) "run_$s" ;;
	*) echo "unknown step $s: use lint, test, scan, compat, newest, install, release, vuln or linux" >&2; exit 2 ;;
	esac
done
printf '\nci: passed: %s\n' "${steps[*]}"
