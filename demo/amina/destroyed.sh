#!/usr/bin/env bash
# Scenario 3 with Amina (#48): hospital destroyed. A prints the record, then A
# is deleted, storage included. B submits the record, C opens the file as A's
# backup. Invented data only. It DELETES hospital A's demo volumes: run
# "make reset" afterwards to have A again.
#   ./demo/amina/destroyed.sh         (resets the demo first; NO_RESET=1 keeps it)
source "$(dirname "$0")/lib.sh"
prepare
sign a doctor-01 director-01
sign b doctor-01
sign c doctor-01

pa=$(patient a doctor-01 "$NIN")
pb=$(patient b doctor-01 "$NIN")
pc=$(patient c doctor-01 "$NIN")
[ -n "$pa" ] && [ -n "$pb" ] && [ -n "$pc" ] || { echo "Amina is not in A, B and C" >&2; exit 1; }
do_ "while connected: A shares her summary (C is A's backup)" a doctor-01 POST "/api/shared/$pa/entries" '{"type":"summary","text":"invented: before the fire"}'
sleep 3

step "A is cut off and prints the record"
links_cut a-nebula
id=$(ask_transfer life_threatening "invented: haemorrhage, needs surgery")
expect "A writes the transfer to B" '[ -n "$id" ]'
do_ "the emergency is recorded" a doctor-01 POST "/api/transfers/out/$id/phone" '{"emergency":"invented: no line, bleeding"}'
do_ "A's director confirms" a director-01 POST "/api/transfers/out/$id/confirm" '{}'
expect "form n°03 is printed with its codes" 'paper_codes "$id" && [ -s "$jar/codes" ]'

step "Hospital A is destroyed"
destroyed=$(now)
services="a-gateway a-admission a-maternity a-laboratory a-pharmacy a-radiology a-surgery a-nebula"
compose rm -sf $services
volumes="hospital-a-gateway hospital-a-admission hospital-a-maternity hospital-a-laboratory hospital-a-pharmacy hospital-a-radiology hospital-a-surgery hospital-a-ca"
for v in $volumes; do podman volume rm -f "$v" >/dev/null 2>&1; done
left=""
for v in $volumes; do podman volume exists "$v" && left="$left $v"; done
expect "A's storage is really deleted (8 volumes)" '[ -z "$left" ]'
cut+=("All of hospital A: its eight containers and its eight storage volumes, deleted")

step "B submits the paper, C opens the file"
do_ "B scans the paper" b doctor-01 POST /api/paper/read "$(cat "$jar/codes")"
expect "B sees: signed by A, which no longer exists" 'grep -q "\"signed_by\":\"A\"" "$jar/out"'
do_ "B submits it" b doctor-01 POST /api/paper/submit "$(cat "$jar/codes")"
expect "B and C agree it, or it waits for the new leader" 'until_ 90 "api c doctor-01 GET /api/shared/$pc | grep -q \"Transfer to hospital B\""'
recovery+=("From A destroyed to C reading the transfer: $(since "$destroyed") s")
expect "C, A's backup, reads what A shared before" 'grep -q "before the fire" "$jar/out"'
expect "the entries still say hospital A wrote them" 'grep -q "\"hospital\":\"A\"" "$jar/out"'
worked+=("B and C agreed A's record from paper; C opened the whole file as backup")
waited+=("A's own work, which exists only where it was shared or printed")

step "Zero duplicates"
try b doctor-01 POST /api/paper/submit "$(cat "$jar/codes")"
expect "submitted again: already there" '[ "$(answers already_here)" -ge 1 ] && [ "$(answers accepted)" = 0 ]'
expect "B and C hold the same agreed list, no entry twice" 'until_ 60 "no_duplicates b c"'
dups+=("B and C: the same agreed list, none twice")

report demo/network/generated/amina-destroyed.md "Scenario 3: hospital A destroyed, with Amina (#48)" "One lost hospital loses nothing agreed or printed."
echo "Hospital A is deleted. To start again: make reset"
exit $failed
