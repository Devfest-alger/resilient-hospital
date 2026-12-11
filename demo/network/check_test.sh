#!/usr/bin/env bash
# Tests the "unknown key is refused" check of check.sh (#97), with a fake
# podman: no containers needed.
set -uo pipefail
cd "$(dirname "$0")"
failed=0
log=$(mktemp)
trap 'rm -f "$log"' EXIT

line='level=WARN msg="peer refused" reason="the key belongs to no hospital in the signed list"'
reply=''   # what the stranger prints
adds=''    # what A logs because of the attack
HELPER=unused
after=0    # lines logged after the match

podman() {
	case $1 in
	run)
		[ -z "$adds" ] || echo "$adds" >>"$log"
		echo "$reply"
		;;
	logs)
		cat "$log"
		seq "$after" # what A logged later
		;;
	esac
}
eval "$(sed -n '/^refusals() /,/^}/p;/^stranger() /,/^}/p' check.sh)"

try() { # name, expected exit, earlier log, reply, what the attack adds
	: >"$log"
	[ -z "$3" ] || echo "$3" >>"$log"
	reply=$4 adds=$5
	stranger b 10.42.1.1 >/dev/null 2>&1
	got=$?
	[ "$got" -ne 0 ] && got=1
	if [ "$got" = "$2" ]; then echo "ok   $1"; else
		echo "FAIL $1 (exit $got, want $2)"
		failed=1
	fi
}

for after in 0 200000; do
	echo "-- $after lines after the match"
	try "refused and logged" 0 "" "refused: x" "$line"
	try "refused and logged again, after an earlier run" 0 "$line" "refused: x" "$line"
	try "only an earlier run's line in the log" 1 "$line" "refused: x" ""
	try "refused but nothing logged" 1 "" "refused: x" ""
	try "accepted" 1 "" "accepted" "$line"
	try "the stranger did not run" 1 "" "go: some error" "$line"
done
exit $failed
