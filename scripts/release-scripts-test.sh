#!/usr/bin/env bash
# Self-check for scripts/ci-changes.sh, scripts/changelog.sh and scripts/govulncheck-gate.sh.
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
cd "$tmp"
git init -q -b main
git config user.email t@t
git config user.name t

fail() { echo "FAIL: $1" >&2; exit 1; }

mkdir -p deploy/helm/ach internal docs
printf 'version: 1.0.0\nappVersion: v1.0.0\n' >deploy/helm/ach/Chart.yaml
printf 'image:\n  tag: v1.0.0\nreplicas: 1\n' >deploy/helm/ach/values.yaml
echo x >internal/a.go
echo x >docs/a.md
git add -A
git commit -qm base
base=$(git rev-parse HEAD)

expect_code() { # name expected
  git add -A
  git commit -qm "$1"
  got=$("$root/scripts/ci-changes.sh" "$base" HEAD)
  [[ "$got" == "code=$2" ]] || fail "$1: got $got, want code=$2"
  git reset -q --hard "$base"
}

echo y >docs/a.md
expect_code "docs only" false
sed -i 's/1\.0\.0/1.0.1/' deploy/helm/ach/Chart.yaml deploy/helm/ach/values.yaml
expect_code "version lines only" false
sed -i 's/replicas: 1/replicas: 2/' deploy/helm/ach/values.yaml
expect_code "other values change" true
sed -i 's/1\.0\.0/1.0.1/' deploy/helm/ach/Chart.yaml
echo y >internal/a.go
expect_code "version plus code" true
mkdir -p internal/platformapi/opencode/skill
echo x >internal/platformapi/opencode/skill/SKILL.md
expect_code "embedded skill" true
"$root/scripts/ci-changes.sh" deadbeef HEAD >/dev/null 2>&1 && fail "ci-changes: accepted an unknown base"

export CHANGELOG="$tmp/CHANGELOG.md"
cat >"$CHANGELOG" <<'MD'
# Changelog

## [Unreleased]

### Fixed
- One thing.

## [1.0.0] - 2026-01-01

### Added
- First.
MD

"$root/scripts/changelog.sh" rotate 1.0.1 2026-02-02
grep -qx '## \[1.0.1\] - 2026-02-02' "$CHANGELOG" || fail "rotate: no section"
[[ "$(grep -n '## \[Unreleased\]' "$CHANGELOG" | cut -d: -f1)" -lt \
   "$(grep -n '## \[1.0.1\]' "$CHANGELOG" | cut -d: -f1)" ]] || fail "rotate: order"

notes=$("$root/scripts/changelog.sh" extract 1.0.1)
[[ "$notes" == *"One thing."* ]] || fail "extract: missing body"
[[ "$notes" != *"First."* ]] || fail "extract: ran into next section"

"$root/scripts/changelog.sh" rotate 1.0.2 2026-03-03 2>/dev/null && fail "rotate: accepted empty Unreleased"
"$root/scripts/changelog.sh" extract 9.9.9 2>/dev/null && fail "extract: accepted unknown version"

mkdir -p references/security bin
: >references/security/govulncheck-acknowledged.md
gate() { # exit status of the fake govulncheck
  printf '#!/bin/sh\nexit %s\n' "$1" >bin/govulncheck
  chmod +x bin/govulncheck
  PATH="$tmp/bin:$PATH" "$root/scripts/govulncheck-gate.sh" >/dev/null 2>&1
}
gate 0 || fail "govulncheck gate: refused a clean run"
gate 137 && fail "govulncheck gate: passed a killed scanner"

echo "OK release scripts"
