#!/usr/bin/env bash
# Done-when checks of issue #180, on a throwaway Nebula network (needs Podman
# and /dev/net/tun). Hospital A runs the demo's own inbound rules
# (scripts/firewall.sh), with a listener on every port tried, so "closed" can
# only be the firewall. A guest reaches the join door and nothing else;
# hospital B still reaches the peer port. Keys are throwaway and removed.
set -uo pipefail

here=$(cd "$(dirname "$0")" && pwd)
root=$here/..
work=$root/secrets/guest-test
net=guest-test
image=localhost/nebula:1.12.0
failed=0
. "$here/firewall.sh"
PORTS="22 80 443 4242 8080 8081 8442 8443 8444 9443 $JOIN_PORT"

[ ! -e "$work" ] || { echo "$work already exists: remove it first" >&2; exit 1; }
before=$(git -C "$root" status --porcelain)
cleanup() {
  podman rm -f -t 0 guest-A guest-B guest-D >/dev/null 2>&1
  podman network rm -f "$net" >/dev/null 2>&1
  rm -rf "$work"
}
trap cleanup EXIT

ok() { echo "ok   $1"; }
no() { echo "FAIL $1"; failed=1; }
check() { if [ "$2" = 0 ]; then ok "$1"; else no "$1"; fi }
refused() { if "${@:2}" >/dev/null 2>&1; then no "$1"; else ok "$1"; fi }
enrol() { "$here/enrol.sh" "$@" >/dev/null 2>&1 || { echo "enrol $* failed" >&2; exit 1; }; }

enrol authority A "$work/A/authority"
enrol authority B "$work/B/authority"
enrol key "$work/A/node"
enrol key "$work/B/node"
enrol key "$work/D/node"
enrol sign "$work/A/authority" "$work/A/node/host.pub" A 10.42.1.1 hospital "$work/A/node/host.crt"
enrol sign "$work/B/authority" "$work/B/node/host.pub" B 10.42.2.1 hospital "$work/B/node/host.crt"
# D is invited by A: A's authority signs its guest certificate.
enrol guest "$work/A/authority" "$work/D/node/host.pub" D 10.42.4.1 "$work/D/node/host.crt"

# The certificate: group guest only, 48 hours at most.
info=$(podman run --rm --network none --security-opt label=disable -v "$work/D/node:/w:ro" "$image" nebula-cert print -json -path /w/host.crt)
echo "$info" | grep -q '"groups":\["guest"\]'
check "the guest certificate has the group guest only" $?
secs=$(echo "$info" | python3 -c 'import json,sys,datetime as d
c=json.load(sys.stdin)[0]["details"]; t=lambda k: d.datetime.fromisoformat(c[k].replace("Z","+00:00"))
print(int((t("notAfter")-t("notBefore")).total_seconds()))')
[ "$secs" -gt 0 ] && [ "$secs" -le 172800 ]
check "the guest certificate lasts 48 h at most ($secs s)" $?
refused "GUEST_LIFE over 48h is refused" env GUEST_LIFE=49h "$here/enrol.sh" guest "$work/A/authority" "$work/D/node/host.pub" D 10.42.4.1 "$work/x.crt"
refused "sign cannot give the group guest" "$here/enrol.sh" sign "$work/A/authority" "$work/D/node/host.pub" D 10.42.4.1 guest "$work/y.crt"
refused "nor with HOST_LIFE=48h and is_guest set" env HOST_LIFE=48h is_guest=1 "$here/enrol.sh" sign "$work/A/authority" "$work/D/node/host.pub" D 10.42.4.1 guest "$work/z.crt"

cat "$work"/{A,B}/authority/ca.crt >"$work/trusted.crt"
address() { case $1 in A) echo 1.1 ;; B) echo 2.1 ;; D) echo 4.1 ;; esac; }
underlay() { case $1 in A) echo 11 ;; B) echo 12 ;; D) echo 14 ;; esac; }
podman network create --subnet 10.89.42.0/24 "$net" >/dev/null || exit 1
for n in A B D; do
  cp "$work/trusted.crt" "$work/$n/node/trusted.crt"
  {
    printf 'pki: { ca: /w/trusted.crt, cert: /w/host.crt, key: /w/host.key }\n'
    printf 'listen: { host: 0.0.0.0, port: 4242 }\ntun: { dev: nebula1 }\nstatic_host_map:\n'
    for p in A B D; do
      [ "$p" = "$n" ] || printf '  "10.42.%s": ["10.89.42.%s:4242"]\n' "$(address $p)" "$(underlay $p)"
    done
    printf 'firewall:\n  outbound: [{ port: any, proto: any, host: any }]\n'
    if [ "$n" = A ]; then inbound_rules; else printf '  inbound: [{ port: any, proto: icmp, host: any }]\n'; fi
  } >"$work/$n/node/config.yml"
  podman run -d --name "guest-$n" --network "$net" --ip "10.89.42.$(underlay $n)" \
    --device /dev/net/tun --cap-add NET_ADMIN --security-opt label=disable \
    --sysctl 'net.ipv4.ping_group_range=0 0' \
    -v "$work/$n/node:/w:ro" "$image" nebula -config /w/config.yml >/dev/null || exit 1
done

for p in $PORTS; do
  podman exec -d guest-A nc -lk -p "$p" -e cat >/dev/null || exit 1
done
try() { for _ in $(seq 15); do "$@" >/dev/null 2>&1 && return 0; sleep 1; done; return 1; }
opens() { podman exec "guest-$1" nc -z -w 2 10.42.1.1 "$2"; }
for p in $PORTS; do
  try podman exec guest-A nc -z -w 1 10.42.1.1 "$p" || no "no listener on A port $p: results below prove nothing"
done
# The tunnel D to A works (A pings D): a closed port is the firewall's.
try podman exec guest-A ping -c 1 -W 1 10.42.4.1
check "the guest has a tunnel to A" $?

try opens D "$JOIN_PORT"
check "the guest reaches A's join door ($JOIN_PORT)" $?
answered=""
for p in $PORTS; do
  [ "$p" = "$JOIN_PORT" ] && continue
  opens D "$p" >/dev/null 2>&1 && answered="$answered $p"
done
[ -z "$answered" ]
check "the guest reaches nothing else on A${answered:+ (open:$answered)}" $?
refused "the guest cannot ping A" podman exec guest-D ping -c 2 -W 1 10.42.1.1

try opens B 8443
check "hospital B still reaches A's peer port" $?
opens B "$JOIN_PORT" >/dev/null 2>&1
[ $? -ne 0 ]
check "hospital B does not reach the join door: it is for guests" $?

[ "$(git -C "$root" status --porcelain)" = "$before" ]
check "git status is unchanged: no key can be committed" $?
exit $failed
