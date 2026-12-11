#!/usr/bin/env bash
# Done-when checks of issue #5, on a running "make up".
#   check.sh              the three hospitals are healthy and connected
#   check.sh lighthouses  also stops and restarts containers
set -uo pipefail
cd "$(dirname "$0")"
failed=0
ok() { echo "ok   $1"; }
no() { echo "FAIL $1"; failed=1; }

# From this computer. "localhost": Windows' curl matches no IP address in a
# certificate. --ssl-no-revoke: it also wants a revocation list, which our own
# authority has none of; curl elsewhere ignores the option.
CURL=(curl -s -m 2 --ssl-no-revoke)
healthy() { # port, authority file
	for _ in $(seq 30); do
		[ "$("${CURL[@]}" --cacert "$2" "https://localhost:$1/healthz")" = ok ] && return 0
		sleep 1
	done
	return 1
}
reaches() { # from, to: over Nebula, waits up to 15 s
	for _ in $(seq 15); do
		podman exec "hospitals-$1-nebula" ping -c 1 -W 1 "$2" >/dev/null 2>&1 && return 0
		sleep 1
	done
	return 1
}
closed() { # from, address, port: nothing answers on the shared network
	podman exec "hospitals-$1-nebula" true || return 1 # a dead container proves nothing
	! podman exec "hospitals-$1-nebula" nc -z -w 3 "$2" "$3" >/dev/null 2>&1
}
expect() { if "${@:2}"; then ok "$1"; else no "$1"; fi; }

expect "hospital A is healthy" healthy 18080 ../hospital-a/generated/ca.pem
expect "hospital B is healthy" healthy 18180 generated/ca-b.pem
expect "hospital C is healthy" healthy 18280 generated/ca-c.pem
for pair in a:2 a:3 b:1 b:3 c:1 c:2; do
	expect "$(echo "${pair%:*}" | tr abc ABC) reaches 10.42.${pair#*:}.1 over Nebula" reaches "${pair%:*}" "10.42.${pair#*:}.1"
done
six_departments() { # they find each other within a few seconds of starting
	for _ in $(seq 30); do
		[ "$("${CURL[@]}" --cacert ../hospital-a/generated/ca.pem https://localhost:18080/api/departments/status |
			grep -o '"reachable":true' | wc -l)" -eq 6 ] && return 0
		sleep 1
	done
	return 1
}
expect "hospital A's gateway reaches its six departments" six_departments
HELPER=docker.io/library/golang:1.27.5-alpine
own_certificates() { # #68: every node of A is trusted through one ca.pem, each with its own key, none holding the authority's
	for port in 18080 18081 18082 18083 18084 18085 18086; do healthy "$port" ../hospital-a/generated/ca.pem || return 1; done
	local keys=""
	for n in gateway admission maternity laboratory pharmacy radiology surgery; do
		[ -z "$(podman run --rm -v "hospital-a-$n:/v:ro" "$HELPER" find /v -name 'ca-key.pem')" ] || return 1
		keys="$keys$(podman run --rm -v "hospital-a-$n:/v:ro" "$HELPER" sha256sum /v/tls/server-key.pem | cut -d' ' -f1)
"
	done
	[ "$(printf '%s' "$keys" | sort -u | wc -l)" -eq 7 ]
}
expect "hospital A's seven nodes: own keys, one ca.pem, no authority key" own_certificates
for from in b:11 c:11 a:12 a:13; do
	for port in 8080 8443; do
		expect "$(echo "${from%:*}" | tr abc ABC) cannot reach 10.89.44.${from#*:}:$port without Nebula" closed "${from%:*}" "10.89.44.${from#*:}" "$port"
	done
done

# Issue #7: the hospitals say hello, over mutual TLS with keys from the list.
hello() { # from, to: waits for the peer port, which opens once Nebula is up
	for _ in $(seq 20); do
		[ "$(podman exec "hospitals-$1-gateway" /hospital peer hello -config /etc/hospital/config.yaml -to "$2" 2>/dev/null)" = "$2 version 1" ] && return 0
		sleep 1
	done
	return 1
}
for pair in a:B a:C b:A b:C c:A c:B; do
	expect "$(echo "${pair%:*}" | tr abc ABC) calls ${pair#*:} and gets its name" hello "${pair%:*}" "${pair#*:}"
done
# Issue #22: a machine with a valid Nebula certificate, but a key the signed
# list does not hold, is refused. It runs inside B's network space, with B's
# real Nebula certificate, and claims to be B. B's own program, from the same
# place, gets in above: only the key differs.
HELPER=docker.io/library/golang:1.27.5-alpine
# grep -c reads the whole log: grep -q would stop early, and the broken pipe
# would count as a failure.
refusals() {
	podman logs hospitals-a-gateway 2>&1 | grep -c 'peer refused.*belongs to no hospital in the signed list'
}
stranger() { # from, to address
	before=$(refusals)
	out=$(podman run --rm --network "container:hospitals-$1-gateway" -v "$PWD/stranger:/s:ro,z" -e GOFLAGS=-buildvcs=false \
		"$HELPER" go run /s/main.go "$2:8443" "$(echo "$1" | tr abc ABC)" 2>&1)
	case "$out" in refused:*) ;; *) echo "     $out"; return 1 ;; esac
	# A new line, not one an earlier run left.
	for _ in 1 2 3 4 5; do
		[ "$(refusals)" -gt "$before" ] && return 0
		sleep 1
	done
	return 1
}
expect "a valid Nebula certificate with an unknown key is refused (B's machine calls A)" stranger b 10.42.1.1
# The peer port is on the Nebula address and no other. Asked from inside the
# hospital's own network space, so no firewall can be what closes it.
for h in a:1 b:2 c:3; do
	name=$(echo "${h%:*}" | tr abc ABC)
	expect "$name's peer port answers on 10.42.${h#*:}.1" podman exec "hospitals-${h%:*}-nebula" nc -z -w 3 "10.42.${h#*:}.1" 8443
	expect "$name's peer port is not on the shared network" closed "${h%:*}" "10.89.44.1${h#*:}" 8443
	expect "$name's peer port is not on the loopback" closed "${h%:*}" 127.0.0.1 8443
done

if [ "${1:-}" = lighthouses ]; then
	# Restarting C's Nebula forgets its tunnels, so the next one is new.
	for pair in a:2 b:1; do
		stopped=${pair%:*}
		podman stop -t 2 "hospitals-$stopped-nebula" >/dev/null
		podman restart -t 2 hospitals-c-nebula >/dev/null
		expect "lighthouse $(echo "$stopped" | tr ab AB) stopped: C still opens a new connection" reaches c "10.42.${pair#*:}.1"
		podman start "hospitals-$stopped-nebula" >/dev/null
	done
fi
exit $failed
