#!/usr/bin/env bash
# Prints code=false when BASE...HEAD only touches docs or version lines, so
# ci.yml can report ci-ok without running tests and e2e.yml can skip its run.
# Version lines are what `make release-bump` writes.
# ponytail: any `tag: v…` counts, so a v-tagged dependency bump in values.yaml
# skips tests too. Compare against Chart.yaml's version if that ever matters.
set -euo pipefail

base="$1"
head="$2"
code=false
files=$(git diff --name-only "$base...$head")

while IFS= read -r f; do
  case "$f" in
    # go:embed sources
    plugins/ach-cli/skills/ach-cli/SKILL.md | internal/platformapi/opencode/skill/SKILL.md) code=true ;;
    '' | *.md | docs/* | references/* | .planning/* | FIX*.txt | LICENSE | NOTICE | CODEOWNERS | .gitignore) ;;
    deploy/helm/ach/Chart.yaml | deploy/helm/ach/values.yaml | config/manager/kustomization.yaml)
      if git diff "$base...$head" -- "$f" |
        grep -E '^[-+]' | grep -vE '^(\+\+\+|---)' |
        grep -qvE '^[-+][[:space:]]*(version|appVersion|tag|newTag): v?[0-9]'; then
        code=true
      fi
      ;;
    *) code=true ;;
  esac
done <<<"$files"

echo "code=$code"
