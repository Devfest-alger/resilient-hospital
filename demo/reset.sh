#!/usr/bin/env bash
# Resets the demo to its start: stops everything, deletes the demo's data,
# keys and generated files, then runs the one command again. Invented data
# only, so nothing of value is lost; real hospitals never run this.
set -euo pipefail
cd "$(dirname "$0")/.."

compose() { podman compose -f demo/hospital-a/compose.yaml -f demo/network/compose.yaml "$@"; }

compose down
for volume in hospital-a-gateway hospital-a-admission hospital-a-maternity hospital-a-laboratory hospital-a-pharmacy hospital-a-radiology hospital-a-surgery hospital-a-ca hospital-b-gateway hospital-c-gateway hospital-b-tls hospital-c-tls; do
    if podman volume exists "$volume"; then
        podman volume rm "$volume"
    fi
done
rm -rf demo/hospital-a/generated demo/network/generated

exec ./demo/up.sh
