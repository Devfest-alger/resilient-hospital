#!/usr/bin/env bash
# Usage: GH_REPO=owner/name check-blocked.sh <pull request number>
# Fails while an issue closed by this pull request has an open "blocked by" issue.
set -euo pipefail

issues=$(gh pr view "$1" --json closingIssuesReferences -q '.closingIssuesReferences[].number')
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
