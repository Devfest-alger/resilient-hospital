#!/usr/bin/env bash
# Puts this laptop on the demo's Nebula network through the VPS's public
# lighthouse and relay, from any network. Invented data only.
#
#   scripts/join-laptop.sh <name> <last number of the address, 50-99>
#   sudo nebula -config ~/.resilient-hospital-nebula/config.yml
#
# Needs nebula and nebula-cert 1.10.3 or later, and SSH to the VPS as deploy.
# The private key is made here and never leaves this laptop. Hospital A's
# authority signs the public key on the VPS, for 48 hours, as a member of the
# "hospital" group: it can ping, and the hospitals' own identity check (#22)
# still refuses it, because it is in no signed list. That refusal is the point.
set -euo pipefail
[ $# -eq 2 ] || { sed -n '5,6s/^# *//p' "$0" >&2; exit 2; }
name=$1 n=$2
case "$name" in *[!a-z0-9-]*|"") echo "name: lowercase letters, digits and -" >&2; exit 2 ;; esac
case "$n" in [5-9][0-9]) ;; *) echo "number: 50 to 99" >&2; exit 2 ;; esac

VPS=${VPS:-deploy@158.220.96.3}
PUBLIC=${PUBLIC:-158.220.96.3}
APP=/opt/apps/resilient-hospital
dir=$HOME/.resilient-hospital-nebula
mkdir -p -m 700 "$dir"
cd "$dir"

[ -f host.key ] || nebula-cert keygen -out-key host.key -out-pub host.pub
chmod 600 host.key

remote=/tmp/join-$name
ssh "$VPS" "rm -rf $remote && mkdir -m 700 $remote && cat > $remote/host.pub" <host.pub
ssh "$VPS" "cd $APP/src && sudo env PATH=$APP/bin:\$PATH HOST_LIFE=48h \
	scripts/enrol.sh sign demo/network/generated/authority-A $remote/host.pub laptop-$name 10.42.1.$n hospital $remote/host.crt >/dev/null &&
	sudo cat $remote/host.crt && sudo rm -rf $remote" >host.crt
ssh "$VPS" "sudo cat $APP/src/demo/network/generated/A/trusted.crt" >trusted.crt

cat >config.yml <<EOF
# Laptop $name on the demo network, through the VPS. Made by join-laptop.sh.
pki: { ca: $dir/trusted.crt, cert: $dir/host.crt, key: $dir/host.key }
static_host_map:
  "10.42.0.1": ["$PUBLIC:4242"]
lighthouse: { am_lighthouse: false, interval: 30, hosts: ["10.42.0.1"] }
relay: { use_relays: true, relays: ["10.42.0.1"] }
punchy: { punch: true }
listen: { host: 0.0.0.0, port: 0 }
firewall:
  outbound: [{ port: any, proto: any, host: any }]
  inbound:
    - { port: any, proto: icmp, group: hospital }
EOF
nebula-cert print -path host.crt | grep -E '"(name|notAfter)"'
echo "Ready. Start it:  sudo nebula -config $dir/config.yml"
echo "Then:             ping 10.42.0.1 ; ping 10.42.1.1 ; ping 10.42.2.1"
