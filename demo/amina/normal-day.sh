#!/usr/bin/env bash
# Scenario 1 with Amina (#48): a normal day. Admission, laboratory, medicine,
# ultrasound; A shares a result; B is refused, then gets access through a
# transfer. Invented data only.
#   ./demo/amina/normal-day.sh        (resets the demo first; NO_RESET=1 keeps it)
source "$(dirname "$0")/lib.sh"
prepare
sign admission clerk-01
sign maternity doctor-01
sign laboratory labtech-01 biologist-01
sign pharmacy pharmacist-01
sign radiology radiology-01
sign a doctor-01 director-01
sign b doctor-01 nurse-02

step "Admission"
pa=$(patient admission clerk-01 "$NIN")
expect "admission finds Amina's file" '[ -n "$pa" ]'
[ -n "$pa" ] || exit 1

step "Laboratory"
lab=$(new_request lab urgent "Numération (inventé)")
expect "maternity asks the laboratory" '[ -n "$lab" ]'
do_ "the laboratory accepts" laboratory labtech-01 POST "/api/requests/$lab/accept" '{}'
do_ "the specimen is recorded" laboratory labtech-01 POST "/api/requests/$lab/specimen" "{\"number\":\"INV-L-1\",\"collected_at\":\"$(date -u +%Y-%m-%dT%H:%M:%SZ)\",\"collector\":\"labtech-01\"}"
do_ "and received" laboratory labtech-01 POST "/api/requests/$lab/step" '{"step":"received"}'
do_ "the result is typed" laboratory labtech-01 POST "/api/requests/$lab/result" '{"values":[{"test":"Hémoglobine","value":"8.1","unit":"g/dL"}]}'
do_ "a second person releases it" laboratory biologist-01 POST "/api/requests/$lab/release" '{}'
expect "maternity sees it done" 'until_ 30 "[ \"\$(state_of $lab)\" = done ]"'

step "Medicine"
do_ "the pharmacy takes a delivery in" pharmacy pharmacist-01 POST /api/stock/corrections '{"location":"pharmacy","medicine":"oxytocin-5iu","batch":"INV-AMINA","expiry":"2028-12-31","delta":20,"reason":"invented delivery"}'
med=$(new_request medicine normal "Prévention (inventé)" ',"medicine":"oxytocin-5iu","quantity":2')
do_ "the pharmacy accepts" pharmacy pharmacist-01 POST "/api/requests/$med/accept" '{}'
do_ "prepares" pharmacy pharmacist-01 POST "/api/requests/$med/step" '{"step":"prepared"}'
do_ "and dispenses" pharmacy pharmacist-01 POST "/api/requests/$med/dispense" '{}'

step "Ultrasound"
img=$(new_request imaging normal "Contrôle (inventé)")
do_ "radiology accepts" radiology radiology-01 POST "/api/requests/$img/accept" '{}'
do_ "schedules" radiology radiology-01 POST "/api/requests/$img/schedule" "{\"room\":\"room-1\",\"start\":\"$(date -u +%Y-%m-%dT%H:%M:%SZ)\",\"end\":\"$(date -u +%Y-%m-%dT%H:%M:%SZ -d '+20 min' 2>/dev/null || date -u -v+20M +%Y-%m-%dT%H:%M:%SZ)\"}"
do_ "she arrives" radiology radiology-01 POST "/api/requests/$img/step" '{"step":"arrived"}'
do_ "the examination is done" radiology radiology-01 POST "/api/requests/$img/step" '{"step":"performed"}'
do_ "the report is written" radiology radiology-01 POST "/api/requests/$img/report" '{"conclusion":"invented: normal"}'
do_ "and released" radiology radiology-01 POST "/api/requests/$img/report/release" '{}'
worked+=("Admission, laboratory, pharmacy and radiology, each on its own node")

step "A shares a result; B is refused"
do_ "A's doctor shares a summary" a doctor-01 POST "/api/shared/$pa/entries" '{"type":"summary","text":"invented: Hb 8.1 g/dL after delivery"}'
pb=$(patient b doctor-01 "$NIN")
expect "B finds the same patient" '[ -n "$pb" ]'
expect "B cannot read her file" '[ "$(api b doctor-01 GET "/api/shared/$pb" | field code)" = no_access ]'

step "B gets access through a transfer"
id=$(ask_transfer urgent "invented: needs a specialist")
expect "A asks B for a transfer" '[ -n "$id" ]'
do_ "B's doctor agrees on screen" b doctor-01 POST "/api/transfers/in/$id/answer" '{"agreed":true}'
do_ "A's director on duty confirms" a director-01 POST "/api/transfers/out/$id/confirm" '{}'
expect "B now reads the summary A shared" 'until_ 30 "api b doctor-01 GET /api/shared/$pb | grep -q \"Hb 8.1\""'
worked+=("Hospitals A and B: refused without access, read after the confirmed transfer")

step "Zero duplicates"
expect "A, B and C hold the same agreed list, no entry twice" 'no_duplicates a b c'
dups+=("A, B and C: the same agreed list, $(count) entries, none twice")

report demo/network/generated/amina-normal-day.md "Scenario 1: a normal day with Amina (#48)" "Departments and hospitals work together."
exit $failed
