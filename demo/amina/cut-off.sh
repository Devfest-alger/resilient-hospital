#!/usr/bin/env bash
# Scenario 2 with Amina (#48): cut off. The pharmacy stops and the maternity
# uses its cupboard; A and B lose all links; B scans the paper record; the
# links return. Invented data only.
#   ./demo/amina/cut-off.sh           (resets the demo first; NO_RESET=1 keeps it)
source "$(dirname "$0")/lib.sh"
cleanup() { links_back a-pharmacy a-nebula b-nebula; }
prepare
sign maternity doctor-01 midwife-01
sign a doctor-01 director-01
sign b doctor-01

pa=$(patient maternity doctor-01 "$NIN")
pb=$(patient b doctor-01 "$NIN")
[ -n "$pa" ] && [ -n "$pb" ] || { echo "Amina is not in A and B" >&2; exit 1; }
do_ "while connected: the maternity cupboard is stocked" maternity midwife-01 POST /api/stock/corrections '{"location":"maternity","medicine":"oxytocin-5iu","batch":"INV-AMINA","expiry":"2028-12-31","delta":10,"reason":"invented delivery"}'
do_ "while connected: A shares her summary" a doctor-01 POST "/api/shared/$pa/entries" '{"type":"summary","text":"invented: before the cut"}'

step "The pharmacy stops"
links_cut a-pharmacy
cut+=("A's pharmacy node, stopped")
med=$(new_request medicine urgent "Saignement (inventé)" ',"medicine":"tranexamic-acid-1g","quantity":2')
expect "maternity can still ask" '[ -n "$med" ]'
expect "after a minute: Not received. Call them." 'until_ 100 "api maternity doctor-01 GET /api/requests/$med | grep -q \"\\\"call_them\\\":true\""'
waited+=("The request to the pharmacy, marked \"Not received. Call them.\"")
do_ "the midwife takes from the cupboard" maternity midwife-01 POST "/api/patients/$pa/care" '{"kind":"medicine","medicine":"oxytocin-5iu","quantity":2}'
worked+=("The maternity gave medicine from its own cupboard, with the pharmacy off")

step "A and B lose all links"
links_cut a-nebula b-nebula
cut+=("Every link of A and of B (their Nebula)")
id=$(ask_transfer life_threatening "invented: haemorrhage, needs surgery")
expect "A's doctor still writes the transfer" '[ -n "$id" ]'
do_ "the emergency is recorded without an agreement" a doctor-01 POST "/api/transfers/out/$id/phone" '{"emergency":"invented: no line to B, bleeding"}'
do_ "A's director confirms while cut off" a director-01 POST "/api/transfers/out/$id/confirm" '{}'
expect "form n°03 is printed with its codes" 'paper_codes "$id" && [ -s "$jar/codes" ]'
do_ "B scans the paper" b doctor-01 POST /api/paper/read "$(cat "$jar/codes")"
expect "B sees: signed by A" 'grep -q "\"signed_by\":\"A\"" "$jar/out"'
do_ "B submits the record, alone" b doctor-01 POST /api/paper/submit "$(cat "$jar/codes")"
expect "it is Waiting, not shown as agreed" '[ "$(answers waiting)" -ge 1 ] && [ "$(answers accepted)" = 0 ]'
waited+=("The transfer record: on paper, then Waiting at B until a majority returns")
worked+=("A wrote and printed the transfer, B read it and checked A's signature, with no link")

step "Links return"
back=$(now)
links_back a-pharmacy a-nebula b-nebula
expect "nothing waits at A or B" 'until_ 120 "[ \"\$(waiting_at a doctor-01)\" = 0 ] && [ \"\$(waiting_at b doctor-01)\" = 0 ]"'
recovery+=("From the links returning to nothing waiting at A and B: $(since "$back") s")
expect "the pharmacy receives the request" 'until_ 90 "api maternity doctor-01 GET /api/requests/$med | grep -q \"\\\"received\\\":true\""'
recovery+=("From the links returning to the pharmacy having the request: $(since "$back") s")
expect "B reads the transfer in Amina's file" 'until_ 60 "api b doctor-01 GET /api/shared/$pb | grep -q \"Transfer to hospital B\""'
expect "the audit survived the cut" 'podman exec hospitals-a-gateway /hospital audit check -config /etc/hospital/config.yaml >/dev/null 2>&1'

step "Zero duplicates"
try b doctor-01 POST /api/paper/submit "$(cat "$jar/codes")"
expect "submitted again: already there" '[ "$(answers already_here)" -ge 1 ] && [ "$(answers accepted)" = 0 ]'
sleep 5
expect "A, B and C hold the same agreed list, no entry twice" 'until_ 60 "no_duplicates a b c"'
dups+=("A, B and C: the same agreed list, $(count) entries, none twice, although A and B both held the record")

report demo/network/generated/amina-cut-off.md "Scenario 2: cut off, with Amina (#48)" "Work continues, no duplicate, the audit survives."
exit $failed
