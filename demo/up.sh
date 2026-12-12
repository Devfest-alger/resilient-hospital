#!/usr/bin/env bash
# One command: builds the program, starts hospitals A, B and C in Podman,
# checks they are connected, and loads the invented story into each.
# Needs Podman with "podman compose", bash and curl. Safe to run again: keys
# and data are kept, and a hospital that has its story is not loaded twice.
set -euo pipefail
umask 077
cd "$(dirname "$0")/.."
export MSYS_NO_PATHCONV=1 # Git Bash on Windows: keep /etc/... as it is

compose() { podman compose -f demo/hospital-a/compose.yaml -f demo/network/compose.yaml "$@"; }

./demo/network/setup.sh
# Down first, so changed Nebula rules are loaded. Volumes, keys and data stay.
# (--force-recreate fails: a gateway cannot be replaced under its Nebula.)
compose down
compose up -d
./demo/network/check.sh

# Accounts and their random passwords: in the git-ignored generated/ folder.
for h in a b c; do
	H=$(echo "$h" | tr abc ABC)
	out=demo/network/generated/accounts-$H.txt
	if [ -s "$out" ]; then
		echo "Hospital $H already has its story: accounts in $out"
		continue
	fi
	# The seed checks the screens' certificates with the hospital's authority.
	ca=demo/network/generated/ca-$h.pem
	[ "$h" = a ] && ca=demo/hospital-a/generated/ca.pem
	podman cp "$ca" "hospitals-$h-gateway:/tmp/ca.pem"
	podman exec -i "hospitals-$h-gateway" /hospital demo seed \
		-config /etc/hospital/config.yaml -ca /tmp/ca.pem <demo/data/story.yaml >"$out.part"
	chmod 600 "$out.part"
	mv "$out.part" "$out"
	echo "Hospital $H: story loaded, accounts in $out"
done

cat demo/network/generated/accounts-{A,B,C}.txt >demo/network/generated/credentials.md

cat <<'EOF'

Ready. Screens, from this computer only (trust the authority of each hospital):
  A  https://127.0.0.1:18080   demo/hospital-a/generated/ca.pem
  B  https://127.0.0.1:18180   demo/network/generated/ca-b.pem
  C  https://127.0.0.1:18280   demo/network/generated/ca-c.pem
Sign in with an account from demo/network/generated/accounts-A.txt (B, C).
Start again from nothing with: ./demo/reset.sh
EOF
