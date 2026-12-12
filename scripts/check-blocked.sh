#!/usr/bin/env bash
# Usage: GH_REPO=owner/name check-blocked.sh <pull request number>
# Fails while an issue closed by this pull request has an open "blocked by" issue.
# The closed issues come from GitHub, or from "Closes #n" in the description when
# the pull request does not target the default branch.
set -euo pipefail

issues=$(gh pr view "$1" --json closingIssuesReferences -q '.closingIssuesReferences[].number')
if [ -z "$issues" ]; then
  # GitHub lists closing issues only for a pull request into the default
  # branch. For one into dev, read the same keywords from the description.
  # Only the digits are used, and each is checked as an issue number below.
  body=$(gh pr view "$1" --json body -q '.body // ""')
  issues=$(printf '%s\n' "$body" | grep -oiE '\b(close[sd]?|fix(e[sd])?|resolve[sd]?):? +#[0-9]+' | grep -oE '[0-9]+$' | sort -un || true)
fi
if [ -z "$issues" ]; then
  echo 'This pull request closes no issue. Add "Closes #<issue>" to its description.'
  exit 1
fi

blocked=0
for n in $issues; do
  open=$(gh api "repos/$GH_REPO/issues/$n/dependencies/blocked_by" --paginate \
    -q '.[] | select(.state == "open") | "#\(.number) \(.title)"')
  if [ -n "$open" ]; then
    printf '#%s is blocked by:\n%s\n' "$n" "$open"
    blocked=1
  fi
done

[ "$blocked" -eq 0 ] && echo "Not blocked."
exit "$blocked"
