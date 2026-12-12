#!/usr/bin/env bash
# Runs check-blocked.sh against a stand-in for the GitHub CLI.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

cat > "$tmp/gh" <<'FAKE'
#!/usr/bin/env bash
filter=""
args=("$@")
for i in "${!args[@]}"; do
  [ "${args[$i]}" = "-q" ] && filter=${args[$((i + 1))]}
done
case "$1" in
  pr) echo "$FAKE_PR" | jq -r "$filter" ;;
  api) [ -n "${FAKE_API_ERROR:-}" ] && exit 1; echo "$FAKE_BLOCKERS" | jq -r "$filter" ;;
esac
FAKE
chmod +x "$tmp/gh"

failed=0
check() { # name, expected exit, expected text, closing issues, blockers, api error
  local out code=0
  out=$(PATH="$tmp:$PATH" GH_REPO=o/r FAKE_PR="$4" FAKE_BLOCKERS="$5" FAKE_API_ERROR="${6:-}" \
    "$here/check-blocked.sh" 7 2>&1) || code=$?
  if [ "$code" -eq "$2" ] && [[ "$out" == *"$3"* ]]; then
    echo "ok   $1"
  else
    echo "FAIL $1: exit $code, output: $out"
    failed=1
  fi
}

one='{"closingIssuesReferences":[{"number":4}]}'
none='{"closingIssuesReferences":[]}'
open='[{"number":3,"title":"Spike","state":"open"}]'
done_='[{"number":3,"title":"Spike","state":"closed"}]'

check "open blocker fails and is named" 1 "#3 Spike" "$one" "$open"
check "closed blockers pass" 0 "Not blocked" "$one" "$done_"
check "no blockers pass" 0 "Not blocked" "$one" "[]"
check "no closing issue fails" 1 "Closes #" "$none" "[]"
check "lookup error fails" 1 "" "$one" "[]" yes

# A pull request into a branch other than the default one (dev) has no
# closingIssuesReferences: the issue comes from "Closes #n" in its body.
body() { printf '{"closingIssuesReferences":[],"body":%s}' "$(jq -Rn --arg b "$1" '$b')"; }
check "body closes: open blocker fails and is named" 1 "#4 is blocked by" "$(body 'Closes #4')" "$open"
check "body closes: no blockers pass" 0 "Not blocked" "$(body 'Closes #4')" "[]"
check "body keyword in lower case counts" 1 "#4 is blocked by" "$(body $'text\nfixes #4')" "$open"
check "body only mentions an issue: fails" 1 "Closes #" "$(body 'See #4 and #5')" "[]"
check "body is empty: fails" 1 "Closes #" "$(body '')" "[]"
check "body with a keyword but no number: fails" 1 "Closes #" "$(body 'Closes the gap')" "[]"
exit $failed
