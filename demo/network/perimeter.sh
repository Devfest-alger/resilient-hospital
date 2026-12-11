#!/bin/sh
# A hospital's firewall: from the pretend internet, only Nebula's UDP port gets
# in. Then runs Nebula. If the rule cannot be set, Nebula does not start.
set -eu
internet=$(ip -o -4 addr show | awk '$4 ~ /^10\.89\.44\./ { print $2; exit }')
[ -n "$internet" ] || { echo "perimeter: no interface on 10.89.44.0/24" >&2; exit 1; }
nft -f - <<NFT
table inet perimeter
delete table inet perimeter
table inet perimeter {
	chain input {
		type filter hook input priority 0; policy accept;
		iifname "$internet" udp dport 4242 accept
		iifname "$internet" ct state established,related accept
		iifname "$internet" drop
	}
}
NFT
exec nebula -config /etc/nebula/config.yml
