#!/usr/bin/env bash
# Done-when checks of issue #181, on a running "make up" made after #180 (its
# authorities may sign guests: if not, "make reset"). A new hospital D joins:
# A invites it, D's own "PC" (a folder and two containers of its own) makes
# its keys and asks at A's join door, B approves (1 of 3: not enough), C
# approves (2 of 3: agreed by all three). D's private keys appear nowhere else.
# With SCREENS=1, each administrator does it through the screens' API (#182),
# signed in with their account, instead of the commands.
set -uo pipefail
cd "$(dirname "$0")"
failed=0
ok() { echo "ok   $1"; }
no() { echo "FAIL $1"; failed=1; }
check() { if [ "$2" = 0 ]; then ok "$1"; else no "$1"; fi }
pc=generated/newcomer-D # D's own PC: mounted into D's containers only
gw() { podman exec "hospitals-$1-gateway" /hospital directory "${@:2}" -config /etc/hospital/config.yaml 2>&1; }
jar=$(mktemp -d)
cleanup() { podman rm -f -t 0 hospitals-d-nebula >/dev/null 2>&1; rm -rf "$jar"; }
port() { case $1 in a) echo 18080 ;; b) echo 18180 ;; c) echo 18280 ;; esac; }
cacert() { case $1 in a) echo ../hospital-a/generated/ca.pem ;; *) echo "generated/ca-$1.pem" ;; esac; }
api() { # hospital, method, path, body: as that hospital's administrator
	curl -s -m 60 --cacert "$(cacert $1)" -b "$jar/$1" -c "$jar/$1" -H 'Content-Type: application/json' \
		-X "$2" "https://localhost:$(port $1)$3" ${4:+-d "$4"}
}
signin() {
	pass=$(awk '$1 == "admin-001" {print $NF}' "generated/accounts-$(echo $1 | tr abc ABC).txt")
	api "$1" POST /api/session "{\"id\":\"admin-001\",\"password\":\"$pass\"}" | grep -q '"data":{'
}
trap cleanup EXIT
cleanup
mkdir -p "$jar" # cleanup removed it
rm -rf "$pc"

podman run --rm --network none --security-opt label=disable -v "$PWD/generated/authority-A:/a:ro" localhost/nebula:1.12.0 \
	nebula-cert print -json -path /a/ca.crt | grep -q '"guest"' ||
	{ echo "A's authority cannot sign guests: it predates #180. Run make reset, then this again." >&2; exit 1; }
for h in a b c; do
	[ "$(gw $h agreed | sed -n 's/.*hospitals //p')" = "A, B, C" ] || { echo "the demo already lists more than A, B and C: make reset" >&2; exit 1; }
done

if [ -n "${SCREENS:-}" ]; then
	for h in a b c; do signin $h || { echo "cannot sign in as A's, B's or C's administrator" >&2; exit 1; }; done
	doctor=$(awk '$1 == "doctor-01" {print $NF}' generated/accounts-B.txt)
	curl -s -m 30 --cacert generated/ca-b.pem -c "$jar/doc" -H 'Content-Type: application/json' -X POST https://localhost:18180/api/session \
		-d "{\"id\":\"doctor-01\",\"password\":\"$doctor\"}" >/dev/null
	curl -s -m 30 --cacert generated/ca-b.pem -b "$jar/doc" https://localhost:18180/api/hospitals | grep -q '"code":"no_access"'
	check "screens: a doctor cannot open the new-hospital screen" $?
fi

# 1. A's administrator invites D.
if [ -n "${SCREENS:-}" ]; then
	code=$(api a POST /api/hospitals/invitations '{"name":"D"}' | sed -n 's/.*"code":"\([^"]*\)".*/\1/p')
else
	code=$(gw a invite -name D | sed -n 2p)
fi
[ -n "$code" ]
check "A invites D" $?

# 2. D's PC makes its authority and its Nebula key. A's authority machine
# signs a guest certificate from D's public key only.
../../scripts/enrol.sh authority D "$pc/authority" >/dev/null 2>&1 &&
	../../scripts/enrol.sh key "$pc/node" >/dev/null 2>&1 &&
	../../scripts/enrol.sh guest generated/authority-A "$pc/node/host.pub" D 10.42.4.1 "$pc/node/host.crt" >/dev/null 2>&1
check "D's keys made on D's PC; A signs its guest certificate" $?
cp generated/A/trusted.crt "$pc/node/trusted.crt"
{
	echo "pki: { ca: /etc/nebula/trusted.crt, cert: /etc/nebula/host.crt, key: /etc/nebula/host.key }"
	echo 'static_host_map: { "10.42.1.1": ["10.89.44.11:4242"], "10.42.2.1": ["10.89.44.12:4242"] }'
	echo 'lighthouse: { am_lighthouse: false, hosts: ["10.42.1.1", "10.42.2.1"] }'
	echo 'listen: { host: 0.0.0.0, port: 4242 }'
	echo 'tun: { dev: nebula1 }'
	echo 'firewall: { outbound: [{ port: any, proto: any, host: any }], inbound: [] }'
} >"$pc/node/config.yml"
podman run -d --name hospitals-d-nebula --network hospitals_internet --ip 10.89.44.14 \
	--cap-add NET_ADMIN --device /dev/net/tun --security-opt label=disable \
	-v "$PWD/$pc/node:/etc/nebula:ro" localhost/nebula:1.12.0 nebula -config /etc/nebula/config.yml >/dev/null || exit 1

# 3. On D's PC: "hospital join", over Nebula, to A's join door.
joined=""
for _ in $(seq 20); do
	joined=$(podman run --rm --network container:hospitals-d-nebula --user 0 --security-opt label=disable \
		-v "$PWD/$pc:/d" localhost/resilient-hospital:dev join -name D -via 10.42.1.1:7443 -code "$code" \
		-keys /d/node -ca /d/authority/ca.crt -address 10.42.4.1 -range 10.42.4.0/24 2>&1) && break
	case $joined in *"refused"*) break ;; esac
	sleep 1
done
echo "$joined" | sed 's/^/     /'
id=$(echo "$joined" | sed -n 's/^request \([0-9a-f]*\) at A:.*/\1/p')
fp=$(echo "$joined" | sed -n 's/.*by phone: \([0-9a-f]*\)$/\1/p')
[ -n "$id" ] && [ -n "$fp" ]
check "D asks at A's join door, which keeps the request" $?
podman run --rm --network container:hospitals-d-nebula --entrypoint sh localhost/nebula:1.12.0 -c 'nc -z -w 2 10.42.1.1 8443' >/dev/null 2>&1
[ $? -ne 0 ]
check "D, a guest, does not reach A's peer port" $?

# 4. Each hospital sees it as text, then approves.
wrong=$(echo "$fp" | tr 0-9a-f 1-9a-f0)
if [ -n "${SCREENS:-}" ]; then
	api b GET /api/hospitals | grep -q "\"id\":\"$id\",\"at\":\"A\",\"name\":\"D\""
	check "B sees D's request, held at A" $?
	api b POST "/api/hospitals/requests/A/$id/approve" "{\"fingerprint\":\"$wrong\"}" | grep -q '"code":"refused"'
	check "an approval of another fingerprint is refused" $?
	out=$(api b POST "/api/hospitals/requests/A/$id/approve" "{\"fingerprint\":\"$fp\"}")
	echo "$out" | grep -q '"signed_by":\["B"\],"need":2' && echo "$out" | grep -q '"state":"pending"'
else
	gw b requests | grep -q "request $id at A: D wants to join"
	check "B sees D's request, held at A" $?
	! gw b approve -at A -request "$id" -fingerprint "$wrong" >/dev/null
	check "an approval of another fingerprint is refused" $?
	out=$(gw b approve -at A -request "$id" -fingerprint "$fp")
	echo "$out" | grep -q 'signed by 1 of the 2 needed: B ' && echo "$out" | grep -q 'state: pending'
fi
check "B approves: 1 of 3 is not enough" $?
for h in a b c; do
	[ "$(gw $h agreed | sed -n 's/.*hospitals //p')" = "A, B, C" ] || no "$h already lists D after 1 of 3"
done
if [ -n "${SCREENS:-}" ]; then
	out=$(api c POST "/api/hospitals/requests/A/$id/approve" "{\"fingerprint\":\"$fp\"}")
	echo "     $out"
	echo "$out" | grep -q '"state":"proposed","answer":"accepted"'
else
	out=$(gw c approve -at A -request "$id" -fingerprint "$fp")
	echo "$out" | sed 's/^/     /'
	echo "$out" | grep -q 'state: proposed, agreed at position [0-9]*: accepted'
fi
check "C approves: 2 of 3, the list is agreed" $?
for h in a b c; do
	got=""
	for _ in $(seq 20); do got=$(gw $h agreed); case $got in *"A, B, C, D") break ;; esac; sleep 1; done
	case $got in *"A, B, C, D") ok "$(echo $h | tr abc ABC) trusts $got" ;; *) no "$h: $got" ;; esac
done

# 5. D's private keys: on D's PC, and nowhere else.
leaked=""
for f in "$pc/node/host.key" "$pc/authority/ca.key" "$pc/node/D.key"; do
	[ -f "$f" ] || { no "no $f on D's PC"; continue; }
	secret=$(grep -v -e '^-----' -e '^name:' "$f" | head -1 | sed 's/.*: *//; s/"//g')
	[ ${#secret} -ge 20 ] || { no "could not read a secret from $f"; continue; }
	for h in a b c; do
		podman exec "hospitals-$h-gateway" sh -c "grep -rqsF -- '$secret' /var/lib/hospital /etc/hospital" 2>/dev/null && leaked="$leaked $h:$(basename $f)"
		podman exec "hospitals-$h-nebula" sh -c "grep -rqsF -- '$secret' /etc/nebula" 2>/dev/null && leaked="$leaked $h-nebula:$(basename $f)"
	done
	grep -rqsF --exclude-dir=newcomer-D -- "$secret" generated && leaked="$leaked generated:$(basename $f)"
done
[ -z "$leaked" ]
check "D's private keys appear on no other machine${leaked:+ (found:$leaked)}" $?

if [ -n "${SCREENS:-}" ]; then
	api b GET /api/hospitals | grep -q '"version":2,"hospitals":\["A","B","C","D"\]'
	check "screens: B's screen shows the list with D" $?
fi
gw a requests >/dev/null # still answers
exit $failed
