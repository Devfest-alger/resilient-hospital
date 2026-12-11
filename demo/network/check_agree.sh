#!/usr/bin/env bash
# Done-when checks of issue #39, on a running "make up": the hospitals agree,
# with one stopped, the leader stopped, two stopped, and a disk lost.
# Adds invented entries. Takes about two minutes.
set -uo pipefail
cd "$(dirname "$0")"
failed=0
ok() { echo "ok   $1"; }
no() { echo "FAIL $1"; failed=1; }
expect() { if "${@:2}"; then ok "$1"; else no "$1"; fi; }
agree() { podman exec "hospitals-$1-gateway" /hospital agree "${@:2}" -config /etc/hospital/config.yaml 2>/dev/null; }
run=$(date +%s)
propose() { # hospital, text: until it is agreed, at most 40 s
	for _ in $(seq 40); do agree "$1" test -text "invented $run $2" >/dev/null && return 0; sleep 1; done
	return 1
}
refused() { for _ in 1 2; do agree "$1" test -text "invented $run $2" >/dev/null && return 1; done; return 0; }
same() { # these hospitals show the same entries at the same positions
	for _ in $(seq 60); do
		first=$(agree "$1" list) all=yes
		[ -n "$first" ] || all=no
		for h in "${@:2}"; do [ "$(agree "$h" list)" = "$first" ] || all=no; done
		[ "$all" = yes ] && return 0
		sleep 1
	done
	return 1
}
count() { agree "$1" list | wc -l | tr -d ' '; }
leader() { agree "$1" status | sed -n 's/.*leader \([ABC]\),.*/\1/p' | tr ABC abc; }
# A gateway and its Nebula container stop and start together.
stop() { podman stop -t 5 "hospitals-$1-nebula" "hospitals-$1-gateway" >/dev/null; }
start() { podman start "hospitals-$1-gateway" >/dev/null && podman start "hospitals-$1-nebula" >/dev/null; }
trap 'for h in a b c; do start $h; done' EXIT

expect "A proposes an entry: agreed" propose a one
expect "all three show it at the same position" same a b c

stop c
expect "C stopped: A and B still agree" propose a two
start c
expect "C is back: it has the same entries" same a b c

old=$(leader a)
other=$(echo "$old" | tr abc bca)
began=$(date +%s)
stop "$old"
expect "the leader, $(echo "$old" | tr abc ABC), stopped: another takes over" propose "$other" three
echo "     agreed again after $(($(date +%s) - began)) s, stopping included"
start "$old"
expect "it is back: the same entries" same a b c

before=$(count a)
stop b
stop c
expect "two stopped: nothing is agreed" refused a four
expect "two stopped: A shows no new entry" [ "$(count a)" = "$before" ]
expect "two stopped: A's own screens still work" [ "$(curl -s -m 3 --cacert ../hospital-a/generated/ca.pem https://127.0.0.1:18080/healthz)" = ok ]
start b
start c
expect "they are back: it is agreed" propose a four
expect "the same entries" same a b c

stop b
podman run --rm -v hospital-b-gateway:/d docker.io/library/golang:1.27.5-alpine rm -rf /d/agreement
start b
expect "B lost what it had, and received everything again" same a b c
for _ in $(seq 20); do agree b status | grep -q catching || break; sleep 1; done
expect "B votes again" [ -z "$(agree b status | grep catching)" ]
stop a
expect "A stopped: B and C agree" propose b five
start a
expect "the same entries" same a b c
exit $failed
