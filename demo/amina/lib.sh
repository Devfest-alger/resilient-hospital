# Shared by the three scenarios with Amina (#48). Sourced, not run.
# Every call goes through the screens' own routes, as the person named, on
# the node of their department. Invented data only.
set -uo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."
export LC_ALL=C MSYS_NO_PATHCONV=1

failed=0
lines=() cut=() worked=() waited=() recovery=() dups=()
jar=$(mktemp -d)
trap 'rm -rf "$jar"; cleanup 2>/dev/null' EXIT
cleanup() { :; }

ok() { echo "ok   $1"; lines+=("| ok | $1 |"); }
no() { echo "FAIL $1"; lines+=("| **FAIL** | $1 |"); failed=1; }
step() { echo; echo "== $1"; lines+=("| | **$1** |"); }
expect() { if eval "$2"; then ok "$1"; else no "$1"; fi; }
now() { if [ -n "${EPOCHREALTIME:-}" ]; then echo "$EPOCHREALTIME"; else perl -MTime::HiRes=time -e 'printf "%.3f\n", time'; fi; }
since() { awk -v a="$1" -v b="$(now)" 'BEGIN { printf "%.1f", b - a }'; }
# until_ <seconds> <condition>: waits; $took says how long.
until_() {
	local start; start=$(now)
	for _ in $(seq $(($1 * 2))); do
		if eval "$2"; then took=$(since "$start"); return 0; fi
		sleep .5
	done
	took=$(since "$start")
	return 1
}

compose() { podman compose -f demo/hospital-a/compose.yaml -f demo/network/compose.yaml "$@" >/dev/null 2>&1; }

# Where each node's screens answer, and which certificate authority signs them.
port() {
	case $1 in
	a) echo 18080 ;; admission) echo 18081 ;; maternity) echo 18082 ;; laboratory) echo 18083 ;;
	pharmacy) echo 18084 ;; radiology) echo 18085 ;; surgery) echo 18086 ;; b) echo 18180 ;; c) echo 18280 ;;
	esac
}
ca() { case $1 in b) echo demo/network/generated/ca-b.pem ;; c) echo demo/network/generated/ca-c.pem ;; *) echo demo/hospital-a/generated/ca.pem ;; esac; }
hospital() { case $1 in b) echo B ;; c) echo C ;; *) echo A ;; esac; }

# call <node> <account> <method> <path> [json]: the body in $jar/out, the status printed.
call() {
	curl -s -m 30 --ssl-no-revoke --cacert "$(ca "$1")" -b "$jar/$1-$2" -c "$jar/$1-$2" -o "$jar/out" -w '%{http_code}' \
		-H 'Content-Type: application/json' -X "$3" "https://localhost:$(port "$1")$4" ${5:+-d "$5"}
}
# api: the same, printing the body.
api() { call "$@" >/dev/null; cat "$jar/out"; }
signin() { # node account
	local pass
	pass=$(awk -v id="$2" '$1 == id {print $NF}' "demo/network/generated/accounts-$(hospital "$1").txt")
	local body status
	body=$(printf '{"id":"%s","password":"%s"}' "$2" "$pass")
	for _ in $(seq 30); do
		status=$(call "$1" "$2" POST /api/session "$body")
		[ "$status" = 200 ] && return 0
		sleep 2
	done
	echo "cannot sign in as $2 on $1" >&2
	return 1
}
field() { sed -n "s/.*\"$1\":\"\\{0,1\\}\\([^\",}]*\\).*/\\1/p" | head -1; }
patient() { api "$1" "$2" GET "/api/patients?q=$3" | sed -n 's/^{"data":\[{"id":"\([^"]*\)".*/\1/p'; }

agreed() { podman exec "hospitals-$1-gateway" /hospital agree list -config /etc/hospital/config.yaml 2>/dev/null; }
count() { agreed a | wc -l | tr -d ' '; }
# no_duplicates [hospitals...]: no entry twice, and the same agreed list everywhere.
no_duplicates() {
	local first="" h d same=1
	for h in "${@:-a b c}"; do
		agreed "$h" | awk '{print $1, $2, $4}' >"$jar/list-$h"
		d=$(awk '{print $2}' "$jar/list-$h" | sort | uniq -d | wc -l | tr -d ' ')
		[ "$d" = 0 ] || same=0
		if [ -z "$first" ]; then first=$h; else cmp -s "$jar/list-$first" "$jar/list-$h" || same=0; fi
	done
	[ $same = 1 ]
}
waiting_at() { api "$1" "$2" GET /api/network/queue | sed -n 's/.*"waiting":\([0-9]*\).*/\1/p'; }

# report <file> <title> <what it proves>: writes what was cut, what worked,
# what waited, the recovery time and every step.
report() {
	mkdir -p "$(dirname "$1")"
	{
		echo "# $2"
		echo
		echo "Run $(date '+%Y-%m-%d %H:%M'), on $(uname -s). Invented data only. $3"
		echo
		echo "Result: $([ $failed = 0 ] && echo "**passed**" || echo "**FAILED**")"
		echo
		echo "## What was cut"
		echo
		if [ ${#cut[@]} = 0 ]; then echo "Nothing: a normal day."; else printf -- '- %s\n' "${cut[@]}"; fi
		echo
		echo "## What kept working"
		echo
		printf -- '- %s\n' "${worked[@]}"
		echo
		echo "## What waited"
		echo
		if [ ${#waited[@]} = 0 ]; then echo "Nothing."; else printf -- '- %s\n' "${waited[@]}"; fi
		echo
		echo "## Recovery time"
		echo
		if [ ${#recovery[@]} = 0 ]; then echo "Nothing to recover."; else printf -- '- %s\n' "${recovery[@]}"; fi
		echo
		echo "## Duplicates"
		echo
		printf -- '- %s\n' "${dups[@]}"
		echo
		echo "## Every step"
		echo
		echo "| | |"
		echo "|---|---|"
		printf '%s\n' "${lines[@]}"
	} >"$1"
	echo
	echo "Report: $1"
}
