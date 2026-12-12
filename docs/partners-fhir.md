# Partner laboratory relay and FHIR R4 export

Issue #51 implements M3-19 and M3-20. Synthetic data only.

A sponsoring hospital gives a listed laboratory one open laboratory request.
The grant identifies the laboratory, the request, its patient and its kind of
work. It gives no patient file key. A partner never becomes a Raft voter.
The signed directory, not the caller's claimed type, determines these rights.
The agreement rules reject an entry encrypted for any non-hospital recipient.

```mermaid
sequenceDiagram
    participant Lab as Partner laboratory
    participant Staff as Sponsoring hospital staff
    participant API as Staff session API
    participant Held as Local waiting area
    participant File as Shared patient file
    Staff->>API: Grant one request to one partner
    API-->>Staff: Work for that partner and patient
    Staff->>Lab: Carry request file
    Lab->>Staff: Signed result file
    Staff->>API: Import signed bytes
    API->>API: Verify listed signer, signature, schema, grant
    API->>Held: Hold, never share automatically
    Staff->>API: Accept for the request's patient
    API->>Held: Record person's decision
    Staff->>API: Share accepted result
    API->>File: Hospital-signed entry with partner and acceptor
    Staff->>API: Export FHIR with reason
    API-->>Staff: R4 collection Bundle with Provenance
```

## Runtime entry points

These are staff relay routes on a gateway that has its network and agreement
configured. The partner gets neither staff credentials nor a peer connection.
A doctor carries files between the partner and the hospital. There is no
partner screen, direct partner network API, automatic polling or FHIR import.

Use the existing HTTPS screen address and trust its screen CA. First sign in
as a synthetic doctor using the normal `/api/session` endpoint. Keep its
session cookie in `cookies.txt`, outside source control. The examples assume
`BASE=https://localhost:8080`; set the actual gateway address. `PATIENT` and
`REQUEST` are IDs returned by the hospital's existing patient/request APIs.
`L1` must be a laboratory in the checked signed directory.

```sh
curl --cacert screens-ca.crt -b cookies.txt -H 'Content-Type: application/json' \
  -d '{"partner":"L1","request":"REQUEST"}' "$BASE/api/partners/grants"
curl --cacert screens-ca.crt -b cookies.txt \
  "$BASE/api/partners/L1/work?kind=lab&patient=PATIENT"
curl --cacert screens-ca.crt -b cookies.txt -H 'Content-Type: application/cbor' \
  --data-binary @result.cbor "$BASE/api/partners/results"
curl --cacert screens-ca.crt -b cookies.txt \
  "$BASE/api/partners/held?limit=50&offset=0"
curl --cacert screens-ca.crt -b cookies.txt -H 'Content-Type: application/json' \
  -d '{"action":"link","patient":"PATIENT","note":"Compared invented identity and request"}' \
  "$BASE/api/partners/L1/results/result-1/decision"
curl --cacert screens-ca.crt -b cookies.txt -H 'Content-Type: application/json' \
  -d '{"patient":"PATIENT"}' "$BASE/api/partners/L1/results/result-1/share"
curl --cacert screens-ca.crt -b cookies.txt -H 'X-Access-Reason: synthetic transfer' \
  "$BASE/api/shared/PATIENT/fhir" -o bundle.json
```

Replace the literal IDs inside JSON and URLs. Before sharing a partner result,
the patient must already have an agreed shared file (use the existing shared
file screen/API to share a summary). A supplied arbitrary file ID is never
accepted. A local patient without a NIN needs an existing `shared_files` link.
Staff role checks and the node's cross-origin protection wrap all relay routes.
A nurse and administrator cannot use this relay. Refusals name no medical
content in the response; the audit records the reason and relevant patient. The reason goes in the
`X-Access-Reason` header, never in the address (it would land in logs and
browser history).
The pending list defaults to 50, allows at most 100, and limits offset to 10000.

`partner-held.db` lives in the gateway's existing private data directory. It
uses the existing quarantine schema, with no node store migration, dependency,
configuration setting or environment variable added. Close and reopen preserves
held results and decisions. Replaying exactly the same signed result changes
nothing; changing bytes under an existing result ID is refused. Shared entries
are checked for an already-shared partner/result pair before another proposal.
Concurrent imports are handled by the quarantine database primary key. Concurrent
share calls are not serialized by this package and can propose duplicate results;
use one staff share action at a time until a durable proposal identity is added.

## Signed result format

`partner.Result` version 1 is canonical deterministic CBOR with fields `version`,
`id`, `partner`, `request`, `made` (positive Unix seconds), `values` and optional
`note`. Each value has `test`, `value`, `unit`. There are 1 to 64 values, bounded
text fields, a 1000 byte note, and a 16 KiB signed message limit. Unknown fields,
duplicate keys, indefinite lengths and tags are rejected. The body is signed
with COSE Sign1, Ed25519, using `envelope.SignPartner`, external AAD
`resilient-hospital/partner-result/v1/sign`. `partner` must equal the verified
signer in the current signed directory. The signing helper is a Go API, not a
command for the partner. Integration software must produce this exact format;
ordinary unsigned laboratory JSON is not accepted.

The result's request must still be open and granted to that exact laboratory.
The hospital reads the patient identity locally, never from partner claims.
The person accepting it must link it to that request's patient. A correction is
a new result ID and a new shared entry; medical content is never deleted.

## Export format and verification

FHIR exports only agreed, readable, current clinical entries. Replaced,
disputed, rejected and unreadable entries and access grants are excluded.
The opening patient entry becomes `Patient`; laboratory results become
`Observation` components with text values and units; imaging conclusions become
`DiagnosticReport`; summary, care event, transfer and remark become text-valued
`Observation`. This is a conservative mapping, not clinical terminology coding.
Every exported clinical resource has its own `Provenance`, including the
patient. Partner results name the performing organization, hospital custodian,
entry author and the accepting practitioner. Stable UUID resource IDs and
`urn:uuid:` references stay inside the bundle. The same input yields the same
bytes. Malformed clinical details fail the whole export rather than silently
losing measurements. Exports have `application/fhir+json` and `no-store`.

The mapping follows the official R4 definitions:
[Bundle](https://hl7.org/fhir/R4/bundle.html),
[Provenance](https://hl7.org/fhir/R4/provenance.html),
[Observation](https://hl7.org/fhir/R4/observation.html),
[DiagnosticReport](https://hl7.org/fhir/R4/diagnosticreport.html).
Local tests check required elements, cardinalities used here, code values,
FHIR ID/date/instant formats, reference resolution and one Provenance per
exported resource. They deliberately corrupt output to prove the checker
rejects malformed bundles. This local checker is not the public validator.

**Public HL7 validator not run.** That Done when item remains unverified.
To produce synthetic data and run it yourself after downloading the validator:

```sh
FHIR_OUT="$PWD/bundle.json" go test -run '^TestTheFHIRExportHasAProvenancePerEntry$' ./internal/network/shared
java -jar validator_cli.jar bundle.json -version 4.0.1
```

Do not use real patient data. No terminology server calls or internet access
are needed by the runtime export itself. The validator may need downloads.

## Checks and limits

```sh
go test ./internal/network/partner ./internal/network/shared ./internal/network/rules ./internal/network/agree ./internal/envelope ./internal/quarantine
go vet ./...
gofmt -l .
```

Partner workflow tests use the real SQLite node, signed member directory,
quarantine, hospital services and agreement rules. HTTP tests use a real local
server with normal login cookies and cross-origin protection. Agreement tests
run the three real Raft hospitals with a listed partner and attempt partner
connections and proposals. No project database or service is mocked.

The partner waiting database is not currently included in the existing backup
selection, so held or accepted but unshared results need their own operational
backup. Local disks still rely on OS encryption. Staff relay permissions have
the existing hospital-wide doctor scope; care-team authorization is not added.
FHIR does not export images, staff passwords, file keys or the NIN. The pending
staff view intentionally contains the local identity and signed lab payload.
