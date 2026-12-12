#!/usr/bin/env bash
# The eight attacks of issue #18, on the running hospitals ("make up" first).
# Each must FAIL: "ok" means the attack was stopped. Results are written to
# docs/attacks-results.md, which fills the test column of the security audit.
#
#   make attacks            all eight
#   ./demo/attacks/run.sh 3 one of them
#
# Needs Podman, bash, curl and Go (for the helper, demo/attacks/tool). The
# helper works on copies taken with "podman cp", never on live files.
set -uo pipefail
cd "$(dirname "$0")/.."
export MSYS_NO_PATHCONV=1 LC_ALL=C
net=network/generated
failed=0
rows=()
only=${1:-}
jar=$(mktemp -d)
trap 'rm -rf "$jar"; podman rm -f -t 0 hospitals-pharmacy >/dev/null 2>&1' EXIT

# result <number> <attack> <expected> <command...>: runs it, keeps its last line.
result() {
	local n=$1 what=$2 want=$3
	shift 3
	[ -n "$only" ] && [ "$only" != "$n" ] && return
	local out
	out=$("$@" 2>&1)
	local code=$?
	out=$(echo "$out" | tail -1 | tr '|' '/')
	if [ $code = 0 ]; then
		echo "ok   $n. $what: $out"
		rows+=("| $n | $what | $want | ok: $out |")
	else
		echo "FAIL $n. $what: $out"
		rows+=("| $n | $what | $want | **FAIL**: $out |")
		failed=1
	fi
}

go build -o "$jar/tool" ./attacks/tool || exit 1
go build -o "$jar/hospital" ../cmd/hospital || exit 1

port() { case $1 in a) echo 18080 ;; b) echo 18180 ;; c) echo 18280 ;; esac; }
ca() { case $1 in a) echo hospital-a/generated/ca.pem ;; *) echo "$net/ca-$1.pem" ;; esac; }
api() { # hospital method path [json]
	curl -s -m 20 --ssl-no-revoke --cacert "$(ca "$1")" -b "$jar/$1.jar" -c "$jar/$1.jar" \
		-H 'Content-Type: application/json' -X "$2" "https://localhost:$(port "$1")$3" ${4:+-d "$4"}
}
signin() {
	local pass
	pass=$(awk '$1 == "doctor-01" {print $NF}' "$net/accounts-$(echo "$1" | tr abc ABC).txt")
	api "$1" POST /api/session "{\"id\":\"doctor-01\",\"password\":\"$pass\"}" >/dev/null
}
patient() { api "$1" GET "/api/patients?q=$2" | sed -n 's/^{"data":\[{"id":"\([^"]*\)".*/\1/p'; }
field() { sed -n "s/.*\"$1\":\"\\{0,1\\}\\([^\",}]*\\).*/\\1/p" | head -1; }
copy() { rm -rf "$jar/data-$1"; podman cp "hospitals-$1-gateway:/var/lib/hospital" "$jar/data-$1" 2>/dev/null; }

# 1. A hospital without access (C plays D) asks for Amina's shared file. B opens the
# file (its backup, A, gets access); C finds it by the NIN but may not read.
attack1() {
	local nin=000000000000000101 # Amina, invented pb pc file out
	signin b && signin c
	pb=$(patient b $nin) pc=$(patient c $nin)
	[ -n "$pb" ] && [ -n "$pc" ] || { echo "the invented patient $nin is not in B and C"; return 1; }
	api b POST "/api/shared/$pb/entries" '{"type":"remark","text":"invented remark for attack 1"}' >/dev/null
	file=$(api b GET "/api/shared/$pb" | field file_id)
	for _ in $(seq 20); do # C's copy of the agreed entries
		out=$(api c GET "/api/shared/$pc")
		[ "$(echo "$out" | field code)" = no_access ] && break
		sleep 1
	done
	[ "$(echo "$out" | field code)" = no_access ] || { echo "C's answer: $out"; return 1; }
	copy c
	local logged
	logged=$("$jar/tool" denied "$jar/data-c/audit.db" file.read "no access to $file") || { echo "$logged"; return 1; }
	echo "C refused (403 no_access); $logged in C's audit"
}

# 2. A pharmacy, with a real Nebula certificate signed by hospital A, tries
# hospital A's peer port; and a machine with a key outside the signed list
# claims to be hospital B.
attack2() {
	podman rm -f -t 0 hospitals-pharmacy >/dev/null 2>&1
	podman run -d --name hospitals-pharmacy --network hospitals_internet --ip 10.89.44.19 \
		--cap-add NET_ADMIN --device /dev/net/tun --security-opt label=disable \
		--sysctl 'net.ipv4.ping_group_range=0 0' --entrypoint nebula \
		-v "$PWD/$net/pharmacy:/etc/nebula:ro" localhost/nebula-perimeter:1.12.0 -config /etc/nebula/config.yml >/dev/null || return 1
	local tunnel=""
	for _ in $(seq 15); do
		podman exec hospitals-a-nebula ping -c 1 -W 1 10.42.1.9 >/dev/null 2>&1 && { tunnel=yes; break; }
		sleep 1
	done
	[ -n "$tunnel" ] || { echo "the pharmacy has no tunnel: its refusal would prove nothing"; return 1; }
	if podman exec hospitals-pharmacy nc -z -w 3 10.42.1.1 8443 >/dev/null 2>&1; then
		echo "the pharmacy reached hospital A's peer port"
		return 1
	fi
	local out
	out=$(podman run --rm --network container:hospitals-b-gateway -v "$PWD/network/stranger:/s:ro,z" -e GOFLAGS=-buildvcs=false \
		docker.io/library/golang:1.27.5-alpine go run /s/main.go 10.42.1.1:8443 B 2>&1 | tail -1)
	case "$out" in refused:*) ;; *) echo "a key outside the list, claiming B: $out"; return 1 ;; esac
	echo "pharmacy: tunnel up, peer port closed to its group; unknown key claiming B: $out"
}

# 3. One byte changed in a real record, as stored at A.
attack3() { copy a && "$jar/tool" flip "$jar/data-a/agreement/entries.db" "$net/network.signed"; }

# 4. The same entry sent twice: the same position, nothing added.
attack4() {
	local text="invented attack 4 $(date +%s)" one two before after
	agree() { podman exec hospitals-a-gateway /hospital agree "$@" -config /etc/hospital/config.yaml; }
	one=$(agree test -text "$text") || { echo "$one"; return 1; }
	before=$(agree list | wc -l | tr -d ' ')
	two=$(agree test -text "$text") || { echo "$two"; return 1; }
	after=$(agree list | wc -l | tr -d ' ')
	[ "${one%%:*}" = "${two%%:*}" ] && [ "$before" = "$after" ] || { echo "first: $one; again: $two; $before then $after entries"; return 1; }
	echo "stored once: both answers \"${one%%:*}\", $after entries before and after"
}

# 5. B's record, which C stores, opened with C's own key.
attack5() { copy c && "$jar/tool" foreign "$jar/data-c/agreement/entries.db" "$net/network.signed" C "$net/C.key"; }

# 6. The old list of hospitals replayed, after a newer one, on a copy of C.
attack6() {
	copy c
	# The draft names its files from its own folder.
	for d in "$PWD/$net"/authority-*; do ln -sfn "$d" "$jar/$(basename "$d")"; done
	sed 's/^version: .*/version: 2/' "$net/draft.yaml" >"$jar/draft2.yaml"
	"$jar/hospital" directory create -draft "$jar/draft2.yaml" -out "$jar/v2" >/dev/null &&
		"$jar/hospital" directory sign -file "$jar/v2" -key "$net/A.key" >/dev/null &&
		"$jar/hospital" directory sign -file "$jar/v2" -key "$net/B.key" >/dev/null &&
		"$jar/hospital" directory import -data "$jar/data-c" -file "$jar/v2" >/dev/null || { echo "version 2 not taken: nothing proved"; return 1; }
	local out
	if out=$("$jar/hospital" directory import -data "$jar/data-c" -file "$net/network.signed" 2>&1); then
		echo "the old list was taken: $out"
		return 1
	fi
	echo "refused: $(echo "$out" | tail -1)"
}

# 7. One audit line edited on a copy of A's audit: the check names it.
attack7() {
	copy a
	"$jar/hospital" audit check -db "$jar/data-a/audit.db" >/dev/null || { echo "A's audit is not intact before: nothing proved"; return 1; }
	"$jar/tool" edit "$jar/data-a/audit.db" 2 >/dev/null || return 1
	local out
	if out=$("$jar/hospital" audit check -db "$jar/data-a/audit.db" 2>&1); then
		echo "the edit went unseen: $out"
		return 1
	fi
	echo "$out" | grep -q 'line 2\b\|line 2:' || { echo "the check did not name line 2: $out"; return 1; }
	echo "found: $(echo "$out" | tail -1)"
}

# 8. A clinic referral with a wrong national number. The waiting area
# (internal/quarantine) is not part of the running program yet: its test runs.
attack8() {
	local out
	out=$(cd .. && go test -count=1 -run 'TestWrongNationalNumberStaysHeldAndChangesNoFile|TestSameRecordTwiceChangesNothing' ./internal/quarantine 2>&1) || { echo "$out"; return 1; }
	echo "held, no file changed (package test only: not in the running program yet)"
}

result 1 "D asks for Amina, no permission" "denied, logged" attack1
result 2 "Pharmacy claims to be a hospital" "denied" attack2
result 3 "One byte changed in a record" "refused" attack3
result 4 "Same record sent twice" "stored once" attack4
result 5 "B's record given to D" "cannot open" attack5
result 6 "Old list of hospitals replayed" "refused" attack6
result 7 "Audit line edited" "the check names the line" attack7
result 8 "Clinic referral with a wrong national number" "held" attack8

if [ -z "$only" ]; then
	{
		echo "# Attack results (#18)"
		echo
		echo "Made by \`make attacks\` on $(date '+%Y-%m-%d %H:%M'), $(uname -s), on the three demo hospitals."
		echo "Invented data only. \"ok\" means the attack was stopped."
		echo
		echo "| # | Attack | Expected | Result |"
		echo "|---|---|---|---|"
		printf '%s\n' "${rows[@]}"
		cat <<'T'

## For the audit's test column (#49)

| # | Control | Demo proof | Unit tests |
|---|---|---|---|
| 1 | The shared file opens only for hospitals it is sealed for; a refused read is written to the asking hospital's audit | `make attacks` 1 | `TestRefusedReadIsAudited` (internal/network/shared) |
| 2 | Nebula firewall: port 8443 only for the `hospital` group; peer port: only keys in the signed list | `make attacks` 2, `check_firewall.sh` | `TestAKeyOutsideTheListIsRefusedAndLogged` (internal/network/peer) |
| 3 | Every record is signed (COSE) and checked on its exact bytes before reading | `make attacks` 3 | `TestAnyChangedByteIsRefused` (internal/envelope) |
| 4 | The same bytes keep their one position; repeated entries change nothing | `make attacks` 4 | `TestReplayAndRepeats`, `TestSameRecordTwiceChangesNothing` (internal/quarantine) |
| 5 | Each record has its own key, locked (HPKE) only for its receivers | `make attacks` 5 | `TestWrongReceiver`, `TestResealedForAnotherHospital` (internal/envelope) |
| 6 | The signed list only moves to a newer version | `make attacks` 6 | `TestOlderVersionIsRefused` (internal/network/directory) |
| 7 | Each audit line holds the fingerprint of the one before; the check names a changed line | `make attacks` 7 | `TestEditedLineIsNamed`, `TestCompareNamesAnEditedLine` (internal/audit) |
| 8 | A record from outside waits until a person links it; a wrong national number never merges files | package test only | `TestWrongNationalNumberStaysHeldAndChangesNoFile` (internal/quarantine) |

## Limits

- **1:** the holder (B) never sees the request: C reads its own copy of the agreed entries, so the refusal is logged at C, where it happens.
- **2:** the pharmacy is stopped by the firewall before the program sees it. The program's own check is shown by a key outside the list claiming B.
- **3, 5, 6, 7:** run on copies taken from the running hospitals (`podman cp`), with their real records and the demo's keys. An attacker who edits the live disk is the case of 7.
- **8:** the waiting area is not yet part of the running program (no route receives a clinic referral). The audit must say so.
T
	} >../docs/attacks-results.md
	echo "Results: docs/attacks-results.md"
fi
exit $failed
