#!/bin/sh
# Prepares hospital A for Podman Compose: builds the image, makes each node's
# key inside its own volume, and writes every node's configuration with the
# others' fingerprints. Safe to run again: existing keys are kept.
#
#   ./setup.sh && podman compose up -d
set -eu
cd "$(dirname "$0")"
# Git Bash on Windows would turn /var/lib/hospital into a Windows path.
export MSYS_NO_PATHCONV=1

IMAGE=localhost/resilient-hospital:dev
NODES="gateway admission maternity laboratory pharmacy radiology surgery"

podman build -t "$IMAGE" -f ../../Containerfile ../..
mkdir -p generated

for n in $NODES; do
	podman volume exists "hospital-a-$n" || podman volume create "hospital-a-$n" >/dev/null
	# keygen prints only the fingerprint on stdout. The key stays in the volume.
	podman run --rm -v "hospital-a-$n:/var/lib/hospital" "$IMAGE" \
		keygen -dir /var/lib/hospital -name "A $n" | tr -d '\r' >"generated/$n.fp"
done

# The screens listen beyond loopback inside the containers, so they need HTTPS.
# One certificate serves every demo node. The authority's key is deleted at
# once: no node needs it. To make new certificates, remove the volume.
TLS=hospital-a-tls
HELPER=docker.io/library/golang:1.27.5-alpine # already pulled by the build
if ! podman volume exists "$TLS"; then
	names=localhost,127.0.0.1
	for n in $NODES; do names="$names,a-$n"; done
	podman volume create "$TLS" >/dev/null
	podman run --rm -v "$TLS:/var/lib/hospital" "$IMAGE" \
		https init -hospital A -names "$names" -dir /var/lib/hospital >/dev/null
	podman run --rm -v "$TLS:/pki" "$HELPER" rm /pki/ca-key.pem
fi
podman run --rm -v "$TLS:/pki:ro" "$HELPER" cat /pki/ca.pem >generated/ca.pem

for n in $NODES; do
	out="generated/$n.yaml"
	{
		echo "# Written by setup.sh. Invented data only."
		echo "hospital: A"
		if [ "$n" = gateway ]; then
			echo "departments: []"
			echo "gateway: true"
			echo "network: /etc/hospital/network.yaml    # not here: this demo has no peers"
		else
			echo "departments: [$n]"
			echo "gateway: false"
		fi
		echo 'listen: ":8080"'
		echo "tls: { cert: /etc/hospital/tls/server.pem, key: /etc/hospital/tls/server-key.pem }"
		echo "data: /var/lib/hospital"
		echo "siblings:"
		for s in $NODES; do
			[ "$s" = "$n" ] && continue
			echo "  $s: { url: \"https://a-$s:8443\", fingerprint: \"$(cat "generated/$s.fp")\" }"
		done
	} >"$out"
done

echo "Hospital A is ready. Start it with: podman compose up -d"
