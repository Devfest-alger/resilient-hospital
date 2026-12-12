#!/usr/bin/env bash
# Core 1 demo (#10): three hospitals exchange messages, B stops, messages
# wait, B returns and receives each one once; then a lighthouse stops and the
# others still connect. Every step goes through the test page's own routes
# (#24): follow it at http://127.0.0.1:8081/side.html.
#
#   make demo-core              start the hospitals first (make up), then run
#   NO_UP=1 ./demo/core1.sh     on hospitals already running
#
# Writes a report with measured times to demo/network/generated/core1-report.md.
set -uo pipefail
cd "$(dirname "$0")/.."
export MSYS_NO_PATHCONV=1
export LC_ALL=C # times with a dot, everywhere

failed=0
report=demo/network/generated/core1-report.md
lines=()
ok() { echo "ok   $1"; lines+=("| ok | $1 |"); }
no() { echo "FAIL $1"; lines+=("| **FAIL** | $1 |"); failed=1; }
step() { echo; echo "== $1"; lines+=("| | **$1** |"); }
now() { if [ -n "${EPOCHREALTIME:-}" ]; then echo "$EPOCHREALTIME"; else perl -MTime::HiRes=time -e 'printf "%.3f\n", time'; fi; }
since() { awk -v a="$1" -v b="$(now)" 'BEGIN { printf "%.1f", b - a }'; }

port() { case $1 in A) echo 8081 ;; B) echo 8082 ;; C) echo 8083 ;; esac; }
state() { curl -s -m 5 "http://127.0.0.1:$(port "$1")/api/state"; }
send() { curl -s -m 10 -o /dev/null -H 'Content-Type: application/json' -X POST "http://127.0.0.1:$(port "$1")/api/send" -d "{\"to\":\"$2\",\"text\":\"$3\"}"; }
reachable() { state "$1" | grep -q "\"name\":\"$2\",\"reachable\":true"; }
unreachable() { state "$1" | grep -q "\"name\":\"$2\",\"reachable\":false"; }
got() { state "$1" | grep -o "\"from\":\"$2\",\"text\":\"$3\"" | wc -l | tr -d ' '; }
is() { state "$1" | grep -q "\"to\":\"$2\",\"text\":\"$3\",\"at\":\"[^\"]*\",\"state\":\"$4\""; }
# until <seconds> <condition>: waits, and says how long it took in $took.
until_() {
	local start; start=$(now)
	for _ in $(seq $(($1 * 4))); do
		if eval "$2"; then took=$(since "$start"); return 0; fi
		sleep .25
	done
	took=$(since "$start")
	return 1
}
measure=()
timed() { # label, seconds, condition
	if until_ "$2" "$3"; then ok "$1: ${took} s"; measure+=("| $1 | ${took} s |"); else no "$1 (not within $2 s)"; fi
}

if [ -z "${NO_UP:-}" ]; then
	step "Start the three hospitals (make up)"
	make down >/dev/null 2>&1
	start=$(now)
	if make up >/dev/null 2>&1; then ok "make up: $(since "$start") s"; else no "make up failed: run it alone to see why"; fi
fi
echo "Follow it on the test page: http://127.0.0.1:8081/side.html"
run=$(date +%H%M%S)

step "Everyone reaches everyone"
timed "three hospitals see each other" 60 'reachable A B && reachable A C && reachable B A && reachable B C && reachable C A && reachable C B'

step "Exchange a message"
send A B "hello $run"
timed "A to B, delivered" 10 '[ "$(got B A "hello $run")" = 1 ] && is A B "hello $run" delivered'

step "Stop B (make stop-b): Nebula and the program"
make stop-b >/dev/null 2>&1
timed "A sees B unreachable" 60 'unreachable A B'
for i in 1 2 3 4 5; do send A B "while B is down $i $run"; done
timed "A keeps 5 messages for B, Waiting" 10 'n=0; for i in 1 2 3 4 5; do is A B "while B is down $i $run" waiting && n=$((n+1)); done; [ $n = 5 ]'
send A C "A and C still talk $run"
timed "meanwhile A to C, delivered" 10 '[ "$(got C A "A and C still talk $run")" = 1 ] && is A C "A and C still talk $run" delivered'
health=$(curl -s -m 5 --ssl-no-revoke --cacert demo/hospital-a/generated/ca.pem https://localhost:18080/healthz)
[ "$health" = ok ] && ok "A's own screens still answer" || no "A's own screens do not answer"

step "Restart B (make start-b)"
back=$(now)
make start-b >/dev/null 2>&1
timed "B reachable again" 90 'reachable A B'
timed "then the 5 waiting messages delivered" 90 'n=0; for i in 1 2 3 4 5; do is A B "while B is down $i $run" delivered && n=$((n+1)); done; [ $n = 5 ]'
measure+=("| **B's recovery: from make start-b to all 5 delivered** | **$(since "$back") s** |")
sleep 5 # time for a duplicate to show, if there were one
lost=0 dup=0
for i in 1 2 3 4 5; do
	c=$(got B A "while B is down $i $run")
	[ "$c" = 0 ] && lost=$((lost + 1))
	[ "$c" -gt 1 ] && dup=$((dup + c - 1))
done
[ $lost = 0 ] && [ $dup = 0 ] && ok "B received each once: 0 lost, 0 duplicates" || no "$lost lost, $dup duplicates"

step "Stop a lighthouse: A's Nebula"
podman stop -t 2 hospitals-a-nebula >/dev/null
# C forgets its tunnels, so its next connection to B is a new one, found
# without lighthouse A.
podman restart -t 2 hospitals-c-nebula >/dev/null
# The proof is a new message: the status may still show the old tunnel.
send C B "lighthouse A down $run"
timed "C to B over a new tunnel, with lighthouse A down, delivered" 60 '[ "$(got B C "lighthouse A down $run")" = 1 ] && is C B "lighthouse A down $run" delivered'
send C A "for A, cut off $run"
timed "C keeps a message for A, Waiting" 20 'unreachable C A && is C A "for A, cut off $run" waiting'
podman start hospitals-a-nebula >/dev/null
timed "A's Nebula back: the message delivered" 90 'is C A "for A, cut off $run" delivered'
sleep 3
[ "$(got A C "for A, cut off $run")" = 1 ] && ok "A received it once" || no "A received it $(got A C "for A, cut off $run") times"

{
	echo "# Core 1 demo report"
	echo
	echo "Run $(date '+%Y-%m-%d %H:%M'), on $(uname -s). Made by \`make demo-core\` (#10)."
	echo
	echo "## What was cut"
	echo
	echo "- Hospital B whole: its Nebula and its program (\`make stop-b\`), then back (\`make start-b\`)."
	echo "- Lighthouse A's Nebula, which also cut A off. C reached B through lighthouse B alone."
	echo
	echo "## Measured times"
	echo
	echo "| What | Time |"
	echo "|---|---|"
	printf '%s\n' "${measure[@]}"
	echo
	echo "## Every step"
	echo
	echo "| Result | Step |"
	echo "|---|---|"
	printf '%s\n' "${lines[@]}"
	echo
	echo "## What still worked, what waited"
	echo
	echo "- B down: A and C kept talking; A's own screens answered; A's messages for B waited, then arrived once each."
	echo "- Lighthouse A down: C still opened a new connection to B; C's message for A waited, then arrived once."
	echo '- Each time starts when the command that cut or restored returned (`make stop-b` itself takes a few seconds),'
	echo "  and includes how often hospitals check each other (every few seconds) and Nebula's own reconnection."
} >"$report"
echo
echo "Report: $report"
[ $failed = 0 ] && echo "Core 1 demo: everything passed." || echo "Core 1 demo: something FAILED, see above."
exit $failed
