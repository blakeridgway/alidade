#!/usr/bin/env bash
set -euo pipefail

repo="${1:-blakeridgway/alidade}"

command -v gh >/dev/null || {
  echo "gh is required: https://cli.github.com/" >&2
  exit 1
}
gh auth status >/dev/null 2>&1 || {
  echo "run 'gh auth login' first" >&2
  exit 1
}

labels=(
  "area/operator|0e8a16|Go operator, CRDs, and reconcilers"
  "area/ingest|1d76db|Rust Azure ingest and cost pipeline"
  "area/cli|5319e7|alidade CLI"
  "area/docs|0075ca|Documentation"
  "area/ci|fbca04|CI, release, and repository tooling"
  "area/chart|1d76db|Helm chart and packaging"
  "kind/bug|d73a4a|Something is broken"
  "kind/feature|a2eeef|New capability"
  "kind/docs|0075ca|Documentation-only change"
  "kind/test|c2e0c6|Tests and test infrastructure"
  "kind/security|b60205|Security-sensitive change"
  "priority/high|b60205|Do next"
  "priority/normal|fbca04|Default priority"
  "priority/low|0e8a16|Nice to have"
  "size/S|c2e0c6|Small: under a day"
  "size/M|fbca04|Medium: a few days"
  "size/L|e99695|Large: a week or more"
  "size/XL|b60205|Extra large: needs a design first"
  "good first issue|7057ff|Good entry point for a new contributor"
  "help wanted|008672|Maintainers would like help"
  "needs-triage|ededed|Awaiting maintainer triage"
  "breaking-change|e99695|Compatibility impact"
  "dependencies|0366d6|Dependency updates"
)

for entry in "${labels[@]}"; do
  IFS='|' read -r name color description <<<"$entry"
  gh label create "$name" \
    --color "$color" \
    --description "$description" \
    --repo "$repo" \
    --force >/dev/null
  echo "ok $name"
done
