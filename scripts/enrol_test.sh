#!/usr/bin/env bash
# Done-when checks of issue #4. Needs Podman and /dev/net/tun. Keys are
# throwaway, made in a git-ignored folder inside the repository and removed.
set -uo pipefail

here=$(cd "$(dirname "$0")" && pwd)
root=$here/..
work=$root/secrets/enrol-test
net=enrol-test
image=localhost/nebula:1.12.0
failed=0

[ ! -e "$work" ] || { echo "$work already exists: remove it first" >&2; exit 1; }
before=$(git -C "$root" status --porcelain)
cleanup() {
  podman rm -f -t 0 enrol-A enrol-B enrol-C enrol-D enrol-labX enrol-E >/dev/null 2>&1
  podman network rm -f "$net" >/dev/null 2>&1
  rm -rf "$work"
}
trap cleanup EXIT

ok() { echo "ok   $1"; }
no() { echo "FAIL $1"; failed=1; }
check() { if [ "$2" = 0 ]; then ok "$1"; else no "$1"; fi }
refused() { if "${@:2}" >/dev/null 2>&1; then no "$1"; else ok "$1"; fi }
enrol() { "$here/enrol.sh" "$@" >/dev/null || { echo "enrol $* failed" >&2; exit 1; }; }

# Hospitals A, B, C, and a fourth one D: each makes its own authority and key.
i=0
for n in A B C D E; do
  i=$((i + 1))
  enrol authority "$n" "$work/$n/authority"
  enrol key "$work/$n/node"
  enrol sign "$work/$n/authority" "$work/$n/node/host.pub" "$n" "10.42.$i.1" hospital "$work/$n/node/host.crt"
done
# A partner laboratory has no authority: its sponsor, A, signs it.
enrol key "$work/labX/node"
enrol sign "$work/A/authority" "$work/labX/node/host.pub" labX 10.42.1.9 lab "$work/labX/node/host.crt"

refused "an existing authority key is not overwritten" "$here/enrol.sh" authority A "$work/A/authority"
refused "an existing host key is not overwritten" "$here/enrol.sh" key "$work/A/node"
refused "a group outside the four is refused" "$here/enrol.sh" sign "$work/A/authority" "$work/B/node/host.pub" x 10.42.1.20 admin "$work/x.crt"
refused "an address outside 10.42.0.0/16 is refused" "$here/enrol.sh" sign "$work/A/authority" "$work/B/node/host.pub" x 10.43.0.1 hospital "$work/y.crt"
# Checked on a drive that keeps permissions: the repository may not be on one.
tmp=$(mktemp -d)
warnings=$("$here/enrol.sh" authority P "$tmp/authority" 2>&1 >/dev/null)
warnings=$warnings$("$here/enrol.sh" key "$tmp/node" 2>&1 >/dev/null)
modes=$(ls -ln "$tmp/authority/ca.key" "$tmp/node/host.key" | cut -c1-10 | sort -u)
[ "$modes" = "-rw-------" ] && [ -z "$warnings" ]
check "private keys are readable by their owner only" $?
rm -rf "$tmp"

# E is not a member: its authority is in nobody's list. D is trusted.
cat "$work"/{A,B,C,D}/authority/ca.crt >"$work/trusted.crt"

address() { case $1 in A) echo 1.1 ;; B) echo 2.1 ;; C) echo 3.1 ;; D) echo 4.1 ;; E) echo 5.1 ;; labX) echo 1.9 ;; esac; }
underlay() { case $1 in A) echo 11 ;; B) echo 12 ;; C) echo 13 ;; D) echo 14 ;; E) echo 15 ;; labX) echo 19 ;; esac; }

podman network create --subnet 10.89.43.0/24 "$net" >/dev/null || exit 1
for n in A B C D labX E; do
  cp "$work/trusted.crt" "$work/$n/node/trusted.crt"
  # E trusts everyone, so only the others' refusal keeps it out.
  [ "$n" != E ] || cat "$work/E/authority/ca.crt" >>"$work/$n/node/trusted.crt"
  {
    printf 'pki: { ca: /w/trusted.crt, cert: /w/host.crt, key: /w/host.key }\n'
    printf 'listen: { host: 0.0.0.0, port: 4242 }\ntun: { dev: nebula1 }\nstatic_host_map:\n'
    for p in A B C D labX E; do
      [ "$p" = "$n" ] || printf '  "10.42.%s": ["10.89.43.%s:4242"]\n' "$(address $p)" "$(underlay $p)"
    done
    printf 'firewall:\n  outbound: [{ port: any, proto: any, host: any }]\n  inbound: [{ port: any, proto: icmp, host: any }]\n'
  } >"$work/$n/node/config.yml"
  podman run -d --name "enrol-$n" --network "$net" --ip "10.89.43.$(underlay $n)" \
    --device /dev/net/tun --cap-add NET_ADMIN --security-opt label=disable \
    --sysctl 'net.ipv4.ping_group_range=0 0' \
    -v "$work/$n/node:/w:ro" "$image" nebula -config /w/config.yml >/dev/null || exit 1
done

ping_from() { # name, name: waits up to 15 s
  for _ in $(seq 15); do
    podman exec "enrol-$1" ping -c 1 -W 1 "10.42.$(address "$2")" >/dev/null 2>&1 && return 0
  done
  return 1
}
for pair in A:B B:C C:A A:D D:B labX:A labX:C; do
  ping_from "${pair%:*}" "${pair#*:}"
  check "${pair%:*} reaches ${pair#*:}" $?
done
for target in A B C; do
  refused "an authority outside the trusted ones cannot connect (E to $target)" ping_from E "$target"
done
podman logs enrol-A 2>&1 | grep 'could not find ca for the certificate' >/dev/null
check "A says why it refused E" $?

[ "$(git -C "$root" status --porcelain)" = "$before" ]
check "git status is unchanged: no key can be committed" $?

exit $failed
