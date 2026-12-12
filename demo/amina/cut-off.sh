#!/usr/bin/env bash
# Scenario 2 with Amina (#48): cut off. A's pharmacy stops and the maternity
# uses its cupboard; B and C lose all links; C scans B's paper record; the
# links return. Invented data only.
#   ./demo/amina/cut-off.sh           (resets the demo first; NO_RESET=1 keeps it)
source "$(dirname "$0")/lib.sh"
cleanup() { links_back a-pharmacy b-nebula c-nebula; }
prepare
sign maternity doctor-01 midwife-01
sign b doctor-01 director-01
sign c doctor-01

pa=$(patient maternity doctor-01 "$NIN")
pb=$(patient b doctor-01 "$NIN")
pc=$(patient c doctor-01 "$NIN")
[ -n "$pa" ] && [ -n "$pb" ] && [ -n "$pc" ] || { echo "Amina is not in A, B and C" >&2; exit 1; }
do_ "while connected: A's maternity cupboard is stocked" maternity midwife-01 POST /api/stock/corrections '{"location":"maternity","medicine":"oxytocin-5iu","batch":"INV-AMINA","expiry":"2028-12-31","delta":10,"reason":"invented delivery"}'
do_ "while connected: B shares her summary" b doctor-01 POST "/api/shared/$pb/entries" '{"type":"summary","text":"invented: before the cut"}'

step "A's pharmacy stops"
links_cut a-pharmacy
cut+=("A's pharmacy node, stopped")
med=$(new_request medicine urgent "Saignement (inventé)" ',"medicine":"tranexamic-acid-1g","quantity":2')
expect "maternity can still ask" '[ -n "$med" ]'
expect "after a minute: Not received. Call them." 'until_ 100 "api maternity doctor-01 GET /api/requests/$med | grep -q \"\\\"call_them\\\":true\""'
waited+=("The request to the pharmacy, marked \"Not received. Call them.\"")
do_ "the midwife takes from the cupboard" maternity midwife-01 POST "/api/patients/$pa/care" '{"kind":"medicine","medicine":"oxytocin-5iu","quantity":2}'
worked+=("A's maternity gave medicine from its own cupboard, with the pharmacy off")

step "B and C lose all links"
links_cut b-nebula c-nebula
cut+=("Every link of B and of C (their Nebula)")
id=$(ask_transfer life_threatening "invented: haemorrhage, needs surgery")
expect "B's doctor still writes the transfer" '[ -n "$id" ]'
do_ "the emergency is recorded without an agreement" b doctor-01 POST "/api/transfers/out/$id/phone" '{"emergency":"invented: no line to C, bleeding"}'
do_ "B's director confirms while cut off" b director-01 POST "/api/transfers/out/$id/confirm" '{}'
expect "form n°03 is printed with its codes" 'paper_codes "$id" && [ -s "$jar/codes" ]'
do_ "C scans the paper" c doctor-01 POST /api/paper/read "$(cat "$jar/codes")"
expect "C sees: signed by B" 'grep -q "\"signed_by\":\"B\"" "$jar/out"'
do_ "C submits the record, alone" c doctor-01 POST /api/paper/submit "$(cat "$jar/codes")"
expect "it is Waiting, not shown as agreed" '[ "$(answers waiting)" -ge 1 ] && [ "$(answers accepted)" = 0 ]'
waited+=("The transfer record: on paper, then Waiting at C until a majority returns")
worked+=("B wrote and printed the transfer, C read it and checked B's signature, with no link")

step "Links return"
back=$(now)
links_back a-pharmacy b-nebula c-nebula
expect "nothing waits at B or C" 'until_ 120 "[ \"\$(waiting_at b doctor-01)\" = 0 ] && [ \"\$(waiting_at c doctor-01)\" = 0 ]"'
recovery+=("From the links returning to nothing waiting at B and C: $(since "$back") s")
expect "the pharmacy receives the request" 'until_ 90 "api maternity doctor-01 GET /api/requests/$med | grep -q \"\\\"received\\\":true\""'
recovery+=("From the links returning to the pharmacy having the request: $(since "$back") s")
expect "C reads the transfer in Amina's file" 'until_ 60 "api c doctor-01 GET /api/shared/$pc | grep -q \"Transfer to hospital C\""'
expect "the audit survived the cut" 'podman exec hospitals-b-gateway /hospital audit check -config /etc/hospital/config.yaml >/dev/null 2>&1'

step "Zero duplicates"
try c doctor-01 POST /api/paper/submit "$(cat "$jar/codes")"
expect "submitted again: already there" '[ "$(answers already_here)" -ge 1 ] && [ "$(answers accepted)" = 0 ]'
sleep 5
expect "A, B and C hold the same agreed list, no entry twice" 'until_ 60 "no_duplicates a b c"'
dups+=("A, B and C: the same agreed list, $(count) entries, none twice, although B and C both held the record")

report demo/network/generated/amina-cut-off.md "Scenario 2: cut off, with Amina (#48)" "Work continues, no duplicate, the audit survives."
exit $failed
