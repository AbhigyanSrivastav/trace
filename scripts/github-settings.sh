#!/bin/sh
# Applies this project's GitHub settings. Run it once, after the first push, as the repository's owner.
# It needs the GitHub CLI, signed in with: gh auth login
# Running it again is safe: rulesets that exist already are updated.
set -eu
repo=${1:-AbhigyanSrivastav/trace}
api() { gh api --silent -H "X-GitHub-Api-Version: 2022-11-28" "$@"; }
step() { echo "- $*"; }

step "description, topics and merging"
api -X PATCH "repos/$repo" --input - <<'J'
{
  "description": "Git tracks what changed. Trace remembers why, so any AI coding agent can pick up where the last one stopped.",
  "has_wiki": false,
  "has_projects": false,
  "allow_squash_merge": true,
  "allow_merge_commit": false,
  "allow_rebase_merge": false,
  "squash_merge_commit_title": "PR_TITLE",
  "squash_merge_commit_message": "PR_BODY",
  "delete_branch_on_merge": true,
  "allow_auto_merge": false
}
J
api -X PUT "repos/$repo/topics" --input - <<'J'
{"names": ["ai-agents", "claude-code", "codex", "agent-skills", "git", "cli", "developer-tools", "ai-coding", "golang"]}
J

step "secret scanning, vulnerability alerts and private reports"
api -X PATCH "repos/$repo" --input - <<'J'
{"security_and_analysis": {"secret_scanning": {"status": "enabled"}, "secret_scanning_push_protection": {"status": "enabled"}}}
J
api -X PUT "repos/$repo/vulnerability-alerts"
api -X PUT "repos/$repo/automated-security-fixes"
api -X PUT "repos/$repo/private-vulnerability-reporting"

step "workflows: only GitHub's own actions, pinned, read-only, and your approval before an outsider's run"
api -X PUT "repos/$repo/actions/permissions" --input - <<'J'
{"enabled": true, "allowed_actions": "selected", "sha_pinning_required": true}
J
api -X PUT "repos/$repo/actions/permissions/selected-actions" --input - <<'J'
{"github_owned_allowed": true, "verified_allowed": false, "patterns_allowed": []}
J
api -X PUT "repos/$repo/actions/permissions/workflow" --input - <<'J'
{"default_workflow_permissions": "read", "can_approve_pull_request_reviews": false}
J
api -X PUT "repos/$repo/actions/permissions/fork-pr-contributor-approval" --input - <<'J'
{"approval_policy": "all_external_contributors"}
J

step "CodeQL"
api -X PATCH "repos/$repo/code-scanning/default-setup" --input - <<'J'
{"state": "configured", "query_suite": "default"}
J

step "published releases cannot be changed"
api -X PUT "repos/$repo/immutable-releases"

ruleset() {
	body=$(cat)
	name=$(printf '%s' "$body" | sed -n 's/^  "name": "\(.*\)",$/\1/p')
	step "rules: $name"
	id=$(gh api "repos/$repo/rulesets" --jq ".[] | select(.name == \"$name\") | .id")
	if [ -n "$id" ]; then
		printf '%s' "$body" | api -X PUT "repos/$repo/rulesets/$id" --input -
	else
		printf '%s' "$body" | api -X POST "repos/$repo/rulesets" --input -
	fi
}

# 15368 is GitHub Actions, so that no other app can report these checks as passed.
ruleset <<'J'
{
  "name": "main: pull request and passing checks, for everyone",
  "target": "branch",
  "enforcement": "active",
  "conditions": {"ref_name": {"include": ["~DEFAULT_BRANCH"], "exclude": []}},
  "bypass_actors": [],
  "rules": [
    {"type": "deletion"},
    {"type": "non_fast_forward"},
    {"type": "required_linear_history"},
    {"type": "pull_request", "parameters": {
      "required_approving_review_count": 0,
      "dismiss_stale_reviews_on_push": true,
      "require_code_owner_review": false,
      "require_last_push_approval": false,
      "required_review_thread_resolution": true
    }},
    {"type": "required_status_checks", "parameters": {
      "strict_required_status_checks_policy": true,
      "required_status_checks": [
        {"context": "test (ubuntu-latest)", "integration_id": 15368},
        {"context": "test (macos-latest)", "integration_id": 15368},
        {"context": "test (windows-latest)", "integration_id": 15368},
        {"context": "install", "integration_id": 15368}
      ]
    }}
  ]
}
J

# Nobody can approve their own pull request, so admins (role 5) may merge theirs without a review.
ruleset <<'J'
{
  "name": "main: the owner reviews other people's changes",
  "target": "branch",
  "enforcement": "active",
  "conditions": {"ref_name": {"include": ["~DEFAULT_BRANCH"], "exclude": []}},
  "bypass_actors": [{"actor_id": 5, "actor_type": "RepositoryRole", "bypass_mode": "pull_request"}],
  "rules": [
    {"type": "pull_request", "parameters": {
      "required_approving_review_count": 1,
      "dismiss_stale_reviews_on_push": true,
      "require_code_owner_review": true,
      "require_last_push_approval": true,
      "required_review_thread_resolution": true
    }}
  ]
}
J

ruleset <<'J'
{
  "name": "releases: only admins create version tags",
  "target": "tag",
  "enforcement": "active",
  "conditions": {"ref_name": {"include": ["refs/tags/v*"], "exclude": []}},
  "bypass_actors": [{"actor_id": 5, "actor_type": "RepositoryRole", "bypass_mode": "always"}],
  "rules": [{"type": "creation"}, {"type": "update"}, {"type": "deletion"}]
}
J
echo "Done. See https://github.com/$repo/settings/rules"
