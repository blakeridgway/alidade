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

echo "Configuring repository settings for $repo"
gh api -X PATCH "repos/$repo" \
  -F allow_squash_merge=true \
  -F allow_merge_commit=false \
  -F allow_rebase_merge=false \
  -F delete_branch_on_merge=true \
  -F web_commit_signoff_required=true \
  -F has_discussions=true >/dev/null

echo "Applying branch protection to $repo main"
gh api -X PUT "repos/$repo/branches/main/protection" \
  -H "Accept: application/vnd.github+json" \
  --input - <<'JSON' >/dev/null
{
  "required_status_checks": {
    "strict": true,
    "contexts": [
      "build",
      "test",
      "rust",
      "govulncheck",
      "cargo-audit",
      "helm",
      "dco",
      "pr-title",
      "Trivy (vulns, misconfig, secrets)",
      "Gitleaks (secret scan)"
    ]
  },
  "enforce_admins": false,
  "required_pull_request_reviews": {
    "dismiss_stale_reviews": true,
    "require_code_owner_reviews": true,
    "required_approving_review_count": 1
  },
  "restrictions": null,
  "required_linear_history": true,
  "allow_force_pushes": false,
  "allow_deletions": false,
  "required_conversation_resolution": true,
  "required_signatures": false
}
JSON

echo "Done. Squash-only, web sign-off, and Discussions enabled; admin bypass remains while solo."
