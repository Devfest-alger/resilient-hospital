#!/usr/bin/env bash
# Spike for issue #3: two Podman containers ping each other over Nebula.
# Each node has its own certificate authority and trusts both.
# Keys are throwaway and live in a temporary directory, never in the repository.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
image=localhost/nebula-spike
net=nebula-spike
work=$(mktemp -d)

cleanup() {
  podman rm -f -t 0 spike-a spike-b >/dev/null 2>&1 || true
  podman network rm -f "$net" >/dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT

podman build -q -t "$image" "$here" >/dev/null
podman run --rm "$image" nebula -version

# One authority per node. Both hosts use a /16 so they share one Nebula network.
podman run --rm -v "$work:/w:Z" -w /w "$image" sh -euc '
  for n in a b; do
    nebula-cert ca -name "hospital-$n" -duration 24h -out-crt "ca-$n.crt" -out-key "ca-$n.key"
  done
  nebula-cert sign -ca-crt ca-a.crt -ca-key ca-a.key -name a -networks 10.42.1.1/16 -out-crt a.crt -out-key a.key
  nebula-cert sign -ca-crt ca-b.crt -ca-key ca-b.key -name b -networks 10.42.2.1/16 -out-crt b.crt -out-key b.key
  cat ca-a.crt ca-b.crt > trusted.crt
'

config() { # node, peer Nebula address, peer container address
  cat > "$work/$1.yml" <<YML
pki:
  ca: /w/trusted.crt
  cert: /w/$1.crt
  key: /w/$1.key
static_host_map:
  "$2": ["$3:4242"]
listen:
  host: 0.0.0.0
  port: 4242
tun:
  dev: nebula1
firewall:
  outbound:
    - { port: any, proto: any, host: any }
  inbound:
    - { port: any, proto: icmp, host: any }
YML
}
config a 10.42.2.1 10.89.42.12
config b 10.42.1.1 10.89.42.11

podman network create --subnet 10.89.42.0/24 "$net" >/dev/null
# label=disable: SELinux otherwise denies the container access to /dev/net/tun
# ping_group_range: on macOS, Podman otherwise does not let the container use ping
for pair in a:11 b:12; do
  n=${pair%:*}
  podman run -d --name "spike-$n" --network "$net" --ip "10.89.42.${pair#*:}" \
    --device /dev/net/tun --cap-add NET_ADMIN --security-opt label=disable \
    --sysctl 'net.ipv4.ping_group_range=0 0' \
    -v "$work:/w:z" "$image" nebula -config "/w/$n.yml" >/dev/null
done

ok=0
for _ in $(seq 20); do
  if podman exec spike-a ping -c 1 -W 1 10.42.2.1 >/dev/null 2>&1; then ok=1; break; fi
  sleep 1
done

if [ "$ok" -ne 1 ]; then
  echo "FAIL: no ping over Nebula" >&2
  podman logs spike-a >&2 || true
  podman logs spike-b >&2 || true
  exit 1
fi

echo "--- a to b"
podman exec spike-a ping -c 3 10.42.2.1
echo "--- b to a"
podman exec spike-b ping -c 3 10.42.1.1
echo "PASS: rootless=$(podman info --format '{{.Host.Security.Rootless}}')"
