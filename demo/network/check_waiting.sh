#!/usr/bin/env bash
# Cut off, then back (#42), on the three demo hospitals. B loses its Nebula
# link: its doctor shares three entries, which wait. B's program restarts while
# cut off: they still wait. The link returns: exactly three new entries are
# agreed, in order. Run after "make up" and check_shared.sh (B needs a file).
set -uo pipefail
cd "$(dirname "$0")"
failed=0
ok() { echo "ok   $1"; }
no() { echo "FAIL $1"; failed=1; }
expect() { if eval "$2"; then ok "$1"; else no "$1"; fi; }
compose() { (cd ../.. && podman compose -f demo/hospital-a/compose.yaml -f demo/network/compose.yaml "$@") >/dev/null 2>&1; }

jar=$(mktemp -d)
trap 'rm -rf "$jar"; compose start b-nebula' EXIT
api() {
	curl -s -m 30 --ssl-no-revoke --cacert generated/ca-b.pem -b "$jar/b" -c "$jar/b" \
		-H 'Content-Type: application/json' -X "$1" "https://localhost:18180$2" ${3:+-d "$3"}
}
signin() {
	pass=$(awk '$1 == "doctor-01" {print $NF}' generated/accounts-B.txt)
	for _ in $(seq 30); do
		api POST /api/session "{\"id\":\"doctor-01\",\"password\":\"$pass\"}" | grep -q '"data":{' && return
		sleep 2
	done
}
count() { podman exec hospitals-a-gateway /hospital agree list -config /etc/hospital/config.yaml | wc -l | tr -d ' '; }
waiting() { api GET /api/network/queue | sed -n 's/.*"waiting":\([0-9]*\).*/\1/p'; }

signin
p=$(api GET "/api/patients?q=${1:-000000000000000101}" | sed -n 's/^{"data":\[{"id":"\([^"]*\)".*/\1/p')
before=$(count)
compose stop b-nebula
codes=""
for i in 1 2 3; do
	code=$(curl -s -m 30 --ssl-no-revoke --cacert generated/ca-b.pem -b "$jar/b" -c "$jar/b" -H 'Content-Type: application/json' \
		-o /dev/null -w '%{http_code}' -X POST "https://localhost:18180/api/shared/$p/entries" -d "{\"type\":\"remark\",\"text\":\"invented, cut off $i\"}")
	codes+="$code "
done
expect "B cut off: three shares are kept, waiting (202)" '[ "$codes" = "202 202 202 " ]'
expect "the queue shows three waiting" '[ "$(waiting)" = 3 ]'
api GET "/api/shared/$p" >"$jar/view"
expect "B reads them, labelled waiting, with when the others were last heard" 'grep -q "\"label\":\"waiting\"" "$jar/view" && grep -q "last_confirmed_at" "$jar/view"'

podman restart -t 2 hospitals-b-gateway >/dev/null
signin
expect "B restarted while cut off: still three waiting" '[ "$(waiting)" = 3 ]'

compose start b-nebula
for _ in $(seq 60); do [ "$(waiting)" = 0 ] && break; sleep 2; done
expect "back: nothing waits" '[ "$(waiting)" = 0 ]'
expect "exactly three new entries agreed" '[ $(( $(count) - before )) -eq 3 ]'
api GET "/api/shared/$p" >"$jar/view"
expect "in order, now labelled agreed" 'grep -o "invented, cut off [0-9]" "$jar/view" | tail -3 | tr -d "\n" | grep -q "cut off 1.*cut off 2.*cut off 3" && ! grep -q "\"label\":\"waiting\"" "$jar/view"'
exit $failed
