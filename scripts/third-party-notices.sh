#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Print the licence and notice files of every third-party component in the ach
# and ach-cli binaries: Go modules, the Go standard library and the console's
# npm packages. Needs go on PATH and ui/node_modules (npm --prefix ui ci).
# Fails on a component without a licence.
set -euo pipefail
cd "$(dirname "$0")/.."

emit() { # <name> <dir>
  local files
  files=$(find -L "$2" -maxdepth 1 -type f \( -iname 'licen[cs]e*' -o -iname 'copying*' -o -iname 'notice*' \) | LC_ALL=C sort)
  grep -qiE '/(licen[cs]e|copying)[^/]*$' <<<"$files" || { echo "no licence file: $1 ($2)" >&2; return 1; }
  printf '\n%s\n%s\n' "================================================================================" "$1"
  while IFS= read -r f; do printf '\n--- %s\n\n' "$(basename "$f")"; cat "$f"; echo; done <<<"$files"
}

cat <<'H'
Third-party components of ACH

The ach and ach-cli binaries include the components below, each under its own
licence.

The container image ghcr.io/ackstorm/ach is built on Alpine Linux and includes
its packages, some of them under the GPL-2.0 (git, busybox, apk-tools). Their
source code is at https://gitlab.alpinelinux.org/alpine/aports and
https://distfiles.alpinelinux.org.
H

emit "Go standard library $(go env GOVERSION)" "$(go env GOROOT)"

go mod download
modules=$(for os in linux darwin windows; do
  GOOS=$os CGO_ENABLED=0 go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}|{{.Dir}}{{end}}{{end}}' ./cmd/ach ./cmd/ach-cli
done | LC_ALL=C sort -u)
while IFS='|' read -r name dir; do emit "$name" "$dir"; done <<<"$modules"

packages=$(npm --prefix ui ls --omit=dev --all --parseable --long)
while IFS=: read -r dir name _; do
  [[ "$dir" == */node_modules/* ]] || continue
  if compgen -G "$dir/[Ll][Ii][Cc][Ee][Nn][CcSs][Ee]*" >/dev/null; then
    emit "$name (npm)" "$dir"
  else # some packages, such as most of @radix-ui, only declare it in package.json
    printf '\n%s\n%s (npm)\n\n' "================================================================================" "$name"
    node -e 'const p = require(process.argv[1] + "/package.json");
      if (!p.license) { console.error("no licence: " + p.name); process.exit(1); }
      console.log("Licence: " + p.license + "\nSource: " + (p.repository?.url ?? p.repository ?? p.homepage ?? "npm"));' "$dir"
  fi
done < <(LC_ALL=C sort -u <<<"$packages")
