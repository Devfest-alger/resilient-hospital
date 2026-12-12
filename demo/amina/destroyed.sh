#!/usr/bin/env bash
# Scenario 3 with Amina (#48): hospital destroyed. B prints the record, then B
# is deleted, storage included. C submits the record and reads the file through
# the access the transfer gave. Invented data only. It DELETES hospital B's
# demo volumes: run "make reset" afterwards to have B again.
#   ./demo/amina/destroyed.sh         (resets the demo first; NO_RESET=1 keeps it)
source "$(dirname "$0")/lib.sh"
prepare
sign b doctor-01 director-01
sign c doctor-01

pb=$(patient b doctor-01 "$NIN")
pc=$(patient c doctor-01 "$NIN")
[ -n "$pb" ] && [ -n "$pc" ] || { echo "Amina is not in B and C" >&2; exit 1; }
do_ "while connected: B shares her summary" b doctor-01 POST "/api/shared/$pb/entries" '{"type":"summary","text":"invented: before the fire"}'
sleep 3

step "B is cut off and prints the record"
links_cut b-nebula
id=$(ask_transfer life_threatening "invented: haemorrhage, needs surgery")
expect "B writes the transfer to C" '[ -n "$id" ]'
do_ "the emergency is recorded" b doctor-01 POST "/api/transfers/out/$id/phone" '{"emergency":"invented: no line, bleeding"}'
do_ "B's director confirms" b director-01 POST "/api/transfers/out/$id/confirm" '{}'
expect "form n°03 is printed with its codes" 'paper_codes "$id" && [ -s "$jar/codes" ]'

step "Hospital B is destroyed"
destroyed=$(now)
compose rm -sf b-nebula b-gateway
volumes="hospital-b-gateway hospital-b-tls"
for v in $volumes; do podman volume rm -f "$v" >/dev/null 2>&1; done
left=""
for v in $volumes; do podman volume exists "$v" && left="$left $v"; done
expect "B's storage is really deleted (its data and certificate volumes)" '[ -z "$left" ]'
cut+=("All of hospital B: its containers and its storage volumes, deleted")

step "C submits the paper and opens the file"
do_ "C scans the paper" c doctor-01 POST /api/paper/read "$(cat "$jar/codes")"
expect "C sees: signed by B, which no longer exists" 'grep -q "\"signed_by\":\"B\"" "$jar/out"'
do_ "C submits it" c doctor-01 POST /api/paper/submit "$(cat "$jar/codes")"
expect "A and C, a majority, agree it" 'until_ 90 "api c doctor-01 GET /api/shared/$pc | grep -q \"Transfer to hospital C\""'
recovery+=("From B destroyed to C reading the transfer: $(since "$destroyed") s")
expect "C reads what B shared before it was destroyed" 'grep -q "before the fire" "$jar/out"'
expect "the entries still say hospital B wrote them" 'grep -q "\"hospital\":\"B\"" "$jar/out"'
worked+=("C, with A, agreed B's record from paper; C opened the whole file")
waited+=("B's own work, which exists only where it was shared or printed")

step "Zero duplicates"
try c doctor-01 POST /api/paper/submit "$(cat "$jar/codes")"
expect "submitted again: already there" '[ "$(answers already_here)" -ge 1 ] && [ "$(answers accepted)" = 0 ]'
expect "A and C hold the same agreed list, no entry twice" 'until_ 60 "no_duplicates a c"'
dups+=("A and C: the same agreed list, none twice")

report demo/network/generated/amina-destroyed.md "Scenario 3: hospital B destroyed, with Amina (#48)" "One lost hospital loses nothing agreed or printed."
echo "Hospital B is deleted. To start again: make reset"
exit $failed
