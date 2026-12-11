#!/usr/bin/env bash
# The shared file (#41) on the three demo hospitals: B shares a summary of an
# invented patient, C cannot read it until B gives access, then can, even with
# B stopped. Run after "make up". Accounts come from generated/.
# Each run uses one patient of the story, by NIN (default 000000000000000101):
# on a second run, give another, as C already has access to the first.
#   ./demo/network/check_shared.sh 000000000000000102
set -uo pipefail
cd "$(dirname "$0")"
failed=0
ok() { echo "ok   $1"; }
no() { echo "FAIL $1"; failed=1; }
expect() { if eval "$2"; then ok "$1"; else no "$1"; fi; }

jar=$(mktemp -d)
trap 'rm -rf "$jar"' EXIT
port() { case $1 in b) echo 18180 ;; c) echo 18280 ;; esac; }
api() { # hospital method path [json]
	curl -s -m 20 --ssl-no-revoke --cacert "generated/ca-$1.pem" -b "$jar/$1" -c "$jar/$1" \
		-H 'Content-Type: application/json' -X "$2" "https://localhost:$(port "$1")$3" ${4:+-d "$4"}
}
signin() {
	pass=$(awk '$1 == "doctor-01" {print $NF}' "generated/accounts-$(echo "$1" | tr bc BC).txt")
	api "$1" POST /api/session "{\"id\":\"doctor-01\",\"password\":\"$pass\"}" >/dev/null
}
nin=${1:-000000000000000101}
amina() { api "$1" GET "/api/patients?q=$nin" | sed -n 's/^{"data":\[{"id":"\([^"]*\)".*/\1/p'; }
field() { sed -n "s/.*\"$1\":\"\\{0,1\\}\\([^\",}]*\\).*/\\1/p" | head -1; }

signin b
signin c
pb=$(amina b)
pc=$(amina c)
expect "the same invented patient in B and C" '[ -n "$pb" ] && [ -n "$pc" ]'

out=$(api b POST "/api/shared/$pb/entries" '{"type":"summary","text":"invented summary from B"}')
expect "B's doctor shares a summary: agreed and accepted" '[ "$(echo "$out" | field answer)" = accepted ]'
out=$(api b GET "/api/shared/$pb")
expect "B reads it: hospital, author, time, version" 'echo "$out" | grep -q "\"hospital\":\"B\",\"author\":\"doctor-01\",\"created_at\":[0-9]*,\"version\":1" && echo "$out" | grep -q "invented summary from B"'
expect "C finds the file by the NIN, but has no access" '[ "$(api c GET "/api/shared/$pc" | field code)" = no_access ]'

out=$(api b POST "/api/shared/$pb/access" '{"hospital":"C"}')
expect "B gives C access" '[ "$(echo "$out" | field answer)" = accepted ]'
make -C ../.. stop-b >/dev/null 2>&1
out=$(api c GET "/api/shared/$pc")
expect "B stopped: C reads B's summary" 'echo "$out" | grep -q "invented summary from B"'
make -C ../.. start-b >/dev/null 2>&1

line=$(podman exec hospitals-a-gateway /hospital agree list -config /etc/hospital/config.yaml | tail -1)
podman cp hospitals-a-gateway:/var/lib/hospital "$jar/a" 2>/dev/null
expect "A agreed on the entries; its disk holds them, never in clear" '[ -n "$line" ] && [ -s "$jar/a/agreement/entries.db" ] && ! grep -rqa "invented summary from B" "$jar/a"'
exit $failed
