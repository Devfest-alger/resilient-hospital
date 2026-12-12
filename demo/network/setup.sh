#!/usr/bin/env bash
# Prepares the three hospitals: hospital A's nodes, B and C, each hospital's
# Nebula authority and certificate, and the signed list that says which
# authorities to trust. Safe to run again: existing keys are kept.
#
# The keys are throwaway demo keys, in the git-ignored generated/ folder.
set -euo pipefail
cd "$(dirname "$0")"
here=$(pwd)
IMAGE=localhost/resilient-hospital:dev
NEBULA=localhost/nebula:1.12.0
HELPER=docker.io/library/golang:1.27.5-alpine # already pulled by the build

../hospital-a/setup.sh >/dev/null # also builds the program's image
podman image exists "$NEBULA" || podman build -q -t "$NEBULA" ../../spike/nebula >/dev/null
podman build -q -t localhost/nebula-perimeter:1.12.0 . >/dev/null
mkdir -p generated

# B and C: one node each, with every department.
for h in b c; do
	H=$(echo "$h" | tr bc BC)
	if ! podman volume exists "hospital-$h-tls"; then
		podman volume create "hospital-$h-tls" >/dev/null
		podman run --rm -v "hospital-$h-tls:/var/lib/hospital" "$IMAGE" \
			https init -hospital "$H" -names localhost,127.0.0.1 -dir /var/lib/hospital >/dev/null
		podman run --rm -v "hospital-$h-tls:/pki" "$HELPER" rm /pki/ca-key.pem
	fi
	podman run --rm -v "hospital-$h-tls:/pki:ro" "$HELPER" cat /pki/ca.pem >"generated/ca-$h.pem"
	cat >"generated/$h.yaml" <<YML
# Written by setup.sh. Invented data only.
hospital: $H
departments: [admission, maternity, laboratory, pharmacy, radiology, surgery]
gateway: true
listen: ":8080"
tls: { cert: /etc/hospital/tls/server.pem, key: /etc/hospital/tls/server-key.pem }
data: /var/lib/hospital
network: /etc/hospital/network.yaml
YML
done

# Run the program on files in generated/. Rootless: root is you.
hospital() {
	podman run --rm --network none --user 0 --security-opt label=disable -v "$here/generated:/w" "$IMAGE" "$@"
}
enrol() {
	# The demo keys are throwaway: drop the warning about drives without permissions.
	../../scripts/enrol.sh "$@" 2>&1 >/dev/null | { grep -v 'WARNING: others can read' >&2 || true; }
}

if [ ! -f generated/network.signed ]; then
	n=0
	draft=$'version: 1\nfounders: [A, B, C]\nrule: majority\nmembers:'
	for H in A B C; do
		n=$((n + 1))
		rm -rf "generated/$H" "generated/authority-$H" "generated/$H.key"
		enrol authority "$H" "generated/authority-$H"
		enrol key "generated/$H"
		enrol sign "generated/authority-$H" "generated/$H/host.pub" "$H" "10.42.$n.1" hospital "generated/$H/host.crt"
		keys=$(hospital directory keygen -name "$H" -out /w)
		draft+=$'\n'"  - name: $H
    type: hospital
    address: 10.42.$n.1
    range: 10.42.$n.0/24
    nebula_ca_file: authority-$H/ca.crt"
		draft+=$'\n'"$(echo "$keys" | sed 's/^/    /')"
	done
	echo "$draft" >generated/draft.yaml
	hospital directory create -draft /w/draft.yaml -out /w/unsigned >/dev/null
	hospital directory sign -file /w/unsigned -key /w/A.key >/dev/null
	hospital directory sign -file /w/unsigned -key /w/B.key >/dev/null
	mv generated/unsigned generated/network.signed
fi

# Each node's trusted authorities come from the list, checked as a node would.
fp=$(hospital directory show -file /w/network.signed | sed -n 's/^fingerprint: //p' | tr -d '\r')
for H in A B C; do
	hospital directory import -data "/w/data-$H" -file /w/network.signed -fingerprint "$fp" >/dev/null
	hospital directory nebula-ca -data "/w/data-$H" >"generated/$H/trusted.crt"
done

# The key of the NIN code (#41): one for all three, secret to them. Invented,
# for the demo only, and kept in the git-ignored generated/ folder.
[ -s generated/nin.key ] || head -c 32 /dev/urandom | base64 >generated/nin.key

# Each gateway gets its own hospital's key and the signed list, in its volume.
for H in A B C; do
	h=$(echo "$H" | tr ABC abc)
	volume=hospital-$h-gateway
	podman volume exists "$volume" || podman volume create "$volume" >/dev/null
	podman run --rm --user 0 --security-opt label=disable -v "$volume:/data" -v "$here/generated:/src:ro" "$HELPER" sh -euc "
		cp /src/$H.key /data/hospital.key
		cp /src/network.signed /data/incoming.signed
		chmod 600 /data/hospital.key
		chown 65532:65532 /data /data/hospital.key /data/incoming.signed"
	podman run --rm -v "$volume:/var/lib/hospital" "$IMAGE" directory import \
		-data /var/lib/hospital -file /var/lib/hospital/incoming.signed -fingerprint "$fp" >/dev/null
	printf 'key: /var/lib/hospital/hospital.key\nnin_key: %s\n' "$(cat generated/nin.key)" >"generated/$h-network.yaml"
	# The test page (#24), with its switch: this is the demo only.
	printf 'test_page: 0.0.0.0:8090\ntest_page_side: [http://127.0.0.1:8081, http://127.0.0.1:8082, http://127.0.0.1:8083]\ndemo: true\n' >>"generated/$h-network.yaml"
done
# A's departments are on other machines: they reach the gateway inside A only.
echo "departments_listen: 10.89.45.250:8443" >>generated/a-network.yaml

# A test member that is not a hospital, for check_firewall.sh. A sponsors it.
if [ ! -f generated/pharmacy/host.crt ]; then
	rm -rf generated/pharmacy
	enrol key generated/pharmacy
	enrol sign generated/authority-A generated/pharmacy/host.pub test-pharmacy 10.42.1.9 pharmacy generated/pharmacy/host.crt
fi
cp generated/A/trusted.crt generated/pharmacy/trusted.crt

# With LIGHTHOUSE=<public address> (the VPS), a public lighthouse and relay
# lets laptops elsewhere join (scripts/join-laptop.sh). It has no group, so no
# rule lets it in anywhere, and it forwards packets it cannot read.
if [ -n "${LIGHTHOUSE:-}" ] && [ ! -f generated/lighthouse/host.crt ]; then
	rm -rf generated/lighthouse
	enrol key generated/lighthouse
	enrol sign generated/authority-A generated/lighthouse/host.pub lighthouse 10.42.0.1 - generated/lighthouse/host.crt
fi
[ -z "${LIGHTHOUSE:-}" ] || cp generated/A/trusted.crt generated/lighthouse/trusted.crt

# A and B are the lighthouses. Everyone knows where they are. With LIGHTHOUSE,
# the public one is the only lighthouse (a lighthouse cannot ask another).
config() { # hospital, true if lighthouse, other lighthouses
	{
		echo "pki: { ca: /etc/nebula/trusted.crt, cert: /etc/nebula/host.crt, key: /etc/nebula/host.key }"
		echo 'static_host_map:'
		echo '  "10.42.1.1": ["10.89.44.11:4242"]'
		echo '  "10.42.2.1": ["10.89.44.12:4242"]'
		echo '  "10.42.3.1": ["10.89.44.13:4242"]'
		if [ -n "${LIGHTHOUSE:-}" ]; then
			echo '  "10.42.0.1": ["10.89.44.10:4242"]'
			echo "relay: { am_relay: $2, use_relays: true, relays: [\"10.42.0.1\"] }"
		fi
		echo "lighthouse: { am_lighthouse: $2, hosts: [$3] }"
		echo 'listen: { host: 0.0.0.0, port: 4242 }'
		echo 'tun: { dev: nebula1 }'
		echo 'firewall:'
		echo '  outbound: [{ port: any, proto: any, host: any }]'
		# Deny by default. Hospitals reach 8443, and may ping. Pharmacies,
		# laboratories and clinics get their own ports when something listens
		# on them: until then, nothing. One group per rule: several would mean
		# "all of them".
		echo '  inbound:'
		echo '    - { port: 8443, proto: tcp, group: hospital }'
		echo '    - { port: any, proto: icmp, group: hospital }'
	} >"generated/$1/config.yml"
}
if [ -n "${LIGHTHOUSE:-}" ]; then
	for h in A B C pharmacy; do config "$h" false '"10.42.0.1"'; done
	config lighthouse true ''
else
	config A true ''
	config B true ''
	config C false '"10.42.1.1", "10.42.2.1"'
	config pharmacy false '"10.42.1.1", "10.42.2.1"'
fi

echo "Three hospitals are ready."
