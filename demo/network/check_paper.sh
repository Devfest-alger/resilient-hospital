#!/usr/bin/env bash
# The record on paper (#46), on the three demo hospitals. B is cut off from
# everyone: its doctor asks to transfer an invented patient to C, records the
# life-threatening emergency, and its director on duty confirms. Form n°03
# carries the signed entries as QR codes. B is then destroyed (stopped): C
# scans the codes, sees "signed by B", reads the transfer, and submits them.
# They are agreed, still signed by B. B comes back and sends its own copies:
# each entry exists once. Run after "make reset" and check_shared.sh.
# Give another NIN on a second run (default 000000000000000103).
set -uo pipefail
cd "$(dirname "$0")"
failed=0
ok() { echo "ok   $1"; }
no() { echo "FAIL $1"; failed=1; }
expect() { if eval "$2"; then ok "$1"; else no "$1"; fi; }
compose() { (cd ../.. && podman compose -f demo/hospital-a/compose.yaml -f demo/network/compose.yaml "$@") >/dev/null 2>&1; }

jar=$(mktemp -d)
trap 'rm -rf "$jar"; podman start hospitals-b-gateway >/dev/null 2>&1; compose start b-nebula' EXIT
port() { case $1 in b) echo 18180 ;; c) echo 18280 ;; esac; }
api() { # hospital account method path [json]
	curl -s -m 30 --ssl-no-revoke --cacert "generated/ca-$1.pem" -b "$jar/$1-$2" -c "$jar/$1-$2" \
		-H 'Content-Type: application/json' -X "$3" "https://localhost:$(port "$1")$4" ${5:+-d "$5"}
}
status() { # hospital account method path [json]
	curl -s -m 30 --ssl-no-revoke --cacert "generated/ca-$1.pem" -b "$jar/$1-$2" -c "$jar/$1-$2" -o "$jar/out" -w '%{http_code}' \
		-H 'Content-Type: application/json' -X "$3" "https://localhost:$(port "$1")$4" ${5:+-d "$5"}
}
signin() { # hospital account
	pass=$(awk -v id="$2" '$1 == id {print $NF}' "generated/accounts-$(echo "$1" | tr bc BC).txt")
	for _ in $(seq 30); do
		api "$1" "$2" POST /api/session "{\"id\":\"$2\",\"password\":\"$pass\"}" | grep -q '"data":{' && return
		sleep 2
	done
}
field() { sed -n "s/.*\"$1\":\"\\{0,1\\}\\([^\",}]*\\).*/\\1/p" | head -1; }
count() { podman exec hospitals-a-gateway /hospital agree list -config /etc/hospital/config.yaml | wc -l | tr -d ' '; }
nin=${1:-000000000000000103}
patient() { api "$1" doctor-01 GET "/api/patients?q=$nin" | sed -n 's/^{"data":\[{"id":"\([^"]*\)".*/\1/p'; }

signin b doctor-01
signin b director-01
signin c doctor-01
signin c nurse-02
pb=$(patient b)
pc=$(patient c)
expect "the same invented patient in B and C" '[ -n "$pb" ] && [ -n "$pc" ]'
[ -n "$pb" ] && [ -n "$pc" ] || exit 1
api b doctor-01 POST "/api/shared/$pb/entries" '{"type":"remark","text":"invented: before the cut"}' >/dev/null
expect "C cannot read B's file yet" '[ "$(api c doctor-01 GET "/api/shared/$pc" | field code)" = no_access ]'

compose stop b-nebula
out=$(api b doctor-01 POST /api/transfers "{\"patient\":\"$pb\",\"to\":\"C\",\"reason\":\"invented: haemorrhage, needs surgery\",\"condition\":\"invented: unstable\",\"needs\":\"\",\"urgency\":\"life_threatening\"}")
id=$(echo "$out" | field id)
expect "B cut off: the doctor asks for the transfer" '[ -n "$id" ]'
s=$(status b doctor-01 POST "/api/transfers/out/$id/phone" '{"emergency":"invented: no line to C, bleeding"}')
expect "the emergency is recorded without an agreement" '[ "$s" = 200 ]'
s=$(status b doctor-01 GET "/api/transfers/out/$id/paper")
expect "no codes before the director confirms" '[ "$s" = 409 ]'
s=$(status b director-01 POST "/api/transfers/out/$id/confirm")
expect "the director on duty confirms, while cut off" '[ "$s" = 200 ]'
api b doctor-01 GET "/api/transfers/out/$id/paper" >"$jar/paper"
python3 -I -c 'import json,sys; d=json.load(open(sys.argv[1]))["data"]; json.dump({"entries":[e["codes"] for e in d]}, open(sys.argv[2],"w")); print(len(d), sum(len(e["codes"]) for e in d))' "$jar/paper" "$jar/codes" >"$jar/n" 2>/dev/null
read -r entries codes <"$jar/n"
expect "form n°03 carries 2 entries as $codes codes" '[ "$entries" = 2 ] && [ "$codes" -ge 4 ]'
expect "the codes hold no name and no reason in clear" '! grep -qi "invented\|haemorrhage\|exemple" "$jar/paper"'
before=$(count)

podman stop -t 2 hospitals-b-gateway >/dev/null
body=$(cat "$jar/codes")
out=$(api c nurse-02 POST /api/paper/read "$body")
expect "B destroyed: C's nurse scans, sees \"signed by B\", reads the transfer" 'echo "$out" | grep -q "\"signed_by\":\"B\"" && echo "$out" | grep -q "haemorrhage" && echo "$out" | grep -q "\"here\":\"new\""'
s=$(status c nurse-02 POST /api/paper/submit "$body")
expect "a nurse may read but not submit" '[ "$s" = 403 ]'
python3 -I -c 'import json,sys; d=json.load(open(sys.argv[1])); c=d["entries"][1][0]; i=len(c)//2; d["entries"][1][0]=c[:i]+("0" if c[i]!="0" else "1")+c[i+1:]; print(json.dumps(d))' "$jar/codes" >"$jar/bad"
s=$(status c doctor-01 POST /api/paper/submit "$(cat "$jar/bad")")
expect "a changed code is refused" '[ "$s" = 400 ]'
out=$(api c doctor-01 POST /api/paper/submit "$body")
expect "C's doctor submits: both accepted by A and C" '[ "$(echo "$out" | grep -o "\"answer\":\"accepted\"" | wc -l | tr -d " ")" = 2 ]'
expect "exactly two new entries agreed" '[ $(( $(count) - before )) -eq 2 ]'
api c doctor-01 GET "/api/shared/$pc" >"$jar/view"
expect "C reads the whole file now, the transfer still signed by B" 'grep -q "before the cut" "$jar/view" && grep -q "Transfer to hospital C" "$jar/view" && grep -q "\"hospital\":\"B\"" "$jar/view"'
out=$(api c doctor-01 POST /api/paper/submit "$body")
expect "submitted again at C: already there, nothing sent" '[ "$(echo "$out" | grep -o "already_here" | wc -l | tr -d " ")" = 2 ] && [ $(( $(count) - before )) -eq 2 ]'

podman start hospitals-b-gateway >/dev/null
compose start b-nebula
signin b doctor-01
for _ in $(seq 60); do [ "$(api b doctor-01 GET /api/network/queue | sed -n 's/.*"waiting":\([0-9]*\).*/\1/p')" = 0 ] && break; sleep 2; done
expect "B back: its own copies sent, nothing waits" '[ "$(api b doctor-01 GET /api/network/queue | sed -n "s/.*\"waiting\":\([0-9]*\).*/\1/p")" = 0 ]'
expect "A and C both had it: each entry exists once" '[ $(( $(count) - before )) -eq 2 ]'
exit $failed
