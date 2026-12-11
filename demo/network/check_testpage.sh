#!/usr/bin/env bash
# The test page (#24) on the three demo hospitals: http://127.0.0.1:8081,
# 8082, 8083, side by side at http://127.0.0.1:8081/side.html. Run after
# "make up". It uses the pages' own routes, as the browser does.
set -uo pipefail
cd "$(dirname "$0")"
failed=0
ok() { echo "ok   $1"; }
no() { echo "FAIL $1"; failed=1; }
expect() { if eval "$2"; then ok "$1"; else no "$1"; fi; }
port() { case $1 in A) echo 8081 ;; B) echo 8082 ;; C) echo 8083 ;; esac; }
state() { curl -s -m 5 "http://127.0.0.1:$(port "$1")/api/state"; }
post() { curl -s -m 10 -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' -X POST "http://127.0.0.1:$(port "$1")$2" -d "$3"; }
# wait <seconds> <condition>
wait_for() { for _ in $(seq $(($1 * 2))); do eval "$2" && return 0; sleep .5; done; return 1; }
reachable() { state "$1" | grep -q "\"name\":\"$2\",\"reachable\":true"; }
unreachable() { state "$1" | grep -q "\"name\":\"$2\",\"reachable\":false"; }
got() { state "$1" | grep -o "\"from\":\"$2\",\"text\":\"$3\"" | wc -l | tr -d ' '; }
sent_as() { state "$1" | grep -q "\"to\":\"$2\",\"text\":\"$3\",\"at\":\"[^\"]*\",\"state\":\"$4\""; }
tag=$(date +%s)

expect "the three pages show hospitals that all reach each other" \
	'wait_for 20 "reachable A B && reachable A C && reachable B A && reachable B C && reachable C A && reachable C B"'

post A /api/send "{\"to\":\"B\",\"text\":\"hello $tag\"}" >/dev/null
expect "A sends to B: on B's page within 5 s" 'wait_for 5 "[ \$(got B A \"hello $tag\") = 1 ]"'
expect "and A shows Delivered" 'wait_for 5 "sent_as A B \"hello $tag\" delivered"'

expect "the switch cuts B" '[ "$(post B /api/cut "{\"cut\":true}")" = 200 ]'
post A /api/send "{\"to\":\"B\",\"text\":\"while cut $tag\"}" >/dev/null
expect "A shows Waiting and B unreachable" 'wait_for 20 "sent_as A B \"while cut $tag\" waiting && unreachable A B"'
post A /api/send "{\"to\":\"C\",\"text\":\"to C $tag\"}" >/dev/null
expect "while A and C still talk" 'wait_for 5 "[ \$(got C A \"to C $tag\") = 1 ] && sent_as A C \"to C $tag\" delivered"'
post B /api/cut '{"cut":false}' >/dev/null
expect "B reconnected: the message arrives once, A shows Delivered" 'wait_for 40 "[ \$(got B A \"while cut $tag\") = 1 ] && sent_as A B \"while cut $tag\" delivered"'
sleep 3
expect "and only once" '[ "$(got B A "while cut $tag")" = 1 ]'

make -C ../.. stop-b >/dev/null 2>&1
post A /api/send "{\"to\":\"B\",\"text\":\"while stopped $tag\"}" >/dev/null
expect "make stop-b: A shows Waiting and B unreachable" 'wait_for 20 "sent_as A B \"while stopped $tag\" waiting && unreachable A B"'
make -C ../.. start-b >/dev/null 2>&1
expect "make start-b: it arrives once" 'wait_for 60 "[ \$(got B A \"while stopped $tag\") = 1 ] && sent_as A B \"while stopped $tag\" delivered"'

post A /api/send '{"to":"C","text":"<script>alert(1)</script>"}' >/dev/null
sleep 3
expect "<script>alert(1)</script> arrives as that text (JSON-escaped, shown with textContent)" 'state C | grep -qF "\\u003cscript\\u003ealert(1)\\u003c/script\\u003e"'
expect "another site cannot cut a hospital" '[ "$(curl -s -m 5 -o /dev/null -w "%{http_code}" -H "Content-Type: application/json" -H "Sec-Fetch-Site: cross-site" -H "Origin: https://example.invalid" -X POST http://127.0.0.1:8082/api/cut -d "{\"cut\":true}")" = 403 ]'
probe=$(podman run --rm --network hospitals_internet --ip 10.89.44.29 docker.io/library/golang:1.27.5-alpine \
	sh -c 'nc -z -w 3 10.89.44.12 8090 && echo open || echo closed' 2>/dev/null)
expect "the page is not open to the other hospitals' network" '[ "$probe" = closed ]'
dept=$(podman run --rm --network hospitals_hospital-a docker.io/library/golang:1.27.5-alpine \
	sh -c 'wget -q -O /dev/null -T 3 http://10.89.45.250:8090/api/state 2>&1 | grep -o "421 Misdirected" || echo served' 2>/dev/null)
expect "from A's departments, a browser's request is refused (421; see docs/test-page.md)" '[ "$dept" = "421 Misdirected" ]'
exit $failed
