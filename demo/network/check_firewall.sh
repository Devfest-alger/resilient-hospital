#!/usr/bin/env bash
# Done-when checks of issue #6, on a running "make up": hospitals reach port
# 8443 of each other, a pharmacy does not, and nothing else answers.
#
# Temporary listeners on every tried port mean that "closed" can only be the
# firewall. The pharmacy is a throwaway member signed by hospital A.
set -uo pipefail
cd "$(dirname "$0")"
failed=0
ok() { echo "ok   $1"; }
no() { echo "FAIL $1"; failed=1; }
OTHER="22 80 443 4242 8080 8442 8444 9443"
PHARMACY=hospitals-pharmacy
image=localhost/nebula-perimeter:1.12.0

cleanup() {
	podman rm -f -t 0 "$PHARMACY" >/dev/null 2>&1
	for h in a b c; do podman exec "hospitals-$h-nebula" pkill -f 'nc -lk' >/dev/null 2>&1; done
}
trap cleanup EXIT
cleanup

for h in a b c; do
	for p in $OTHER; do # 8443 is the hospital's own peer port (#7)
		podman exec -d "hospitals-$h-nebula" nc -lk -p "$p" -e cat >/dev/null || exit 1
	done
done
podman run -d --name "$PHARMACY" --network hospitals_internet --ip 10.89.44.19 \
	--cap-add NET_ADMIN --device /dev/net/tun --security-opt label=disable \
	--sysctl 'net.ipv4.ping_group_range=0 0' --entrypoint nebula \
	-v "$PWD/generated/pharmacy:/etc/nebula:ro" "$image" -config /etc/nebula/config.yml >/dev/null || exit 1

try() { for _ in $(seq 10); do "$@" >/dev/null 2>&1 && return 0; sleep 1; done; return 1; }
opens() { podman exec "$1" nc -z -w 2 "$2" "$3"; } # container, address, port

# The listeners are really there: each hospital sees its own.
for pair in a:1 b:2 c:3; do
	h=${pair%:*}
	try podman exec "hospitals-$h-nebula" nc -z -w 2 "10.42.${pair#*:}.1" 8443 || no "no peer port on $h: results below prove nothing"
	for p in $OTHER; do
		try podman exec "hospitals-$h-nebula" nc -z -w 2 127.0.0.1 "$p" || no "no listener on $h port $p: results below prove nothing"
	done
done

for pair in a:2 a:3 b:1 b:3 c:1 c:2; do
	from=${pair%:*} to=10.42.${pair#*:}.1
	name=$(echo "$from" | tr abc ABC)
	if try opens "hospitals-$from-nebula" "$to" 8443; then ok "hospital $name reaches $to:8443"; else no "hospital $name reaches $to:8443"; fi
done

for pair in a:2 b:1 c:1; do
	from=${pair%:*} to=10.42.${pair#*:}.1
	name=$(echo "$from" | tr abc ABC)
	answered=""
	for p in $OTHER; do
		opens "hospitals-$from-nebula" "$to" "$p" >/dev/null 2>&1 && answered="$answered $p"
	done
	if [ -z "$answered" ]; then ok "hospital $name: no other port answers on $to"; else no "hospital $name reaches $to on$answered"; fi
done

for n in 1 2 3; do
	to=10.42.$n.1
	# The tunnel works, seen from the hospital side: a refusal is the firewall's.
	h=$(echo "$n" | tr 123 abc)
	if ! try podman exec "$PHARMACY" sh -c "nc -z -w 1 $to 8443; ip route get $to" ||
		! try podman exec "hospitals-$h-nebula" ping -c 1 -W 1 10.42.1.9; then
		no "pharmacy has no tunnel to $to: its refusal would prove nothing"
		continue
	fi
	answered=""
	for p in 8443 $OTHER; do
		opens "$PHARMACY" "$to" "$p" >/dev/null 2>&1 && answered="$answered $p"
	done
	if [ -z "$answered" ]; then ok "pharmacy: nothing answers on $to"; else no "pharmacy reaches $to on$answered"; fi
done
exit $failed
