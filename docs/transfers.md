# Transfers between hospitals (#45)

Specs M4-01 to M4-03. Code: `internal/transfer`, screens `web/src/screens/transfers`.
We follow the official evacuation procedure (ministry instruction n°007 of
3 September 2006): the receiving hospital agrees by any means, the director on
duty confirms, form n°03 travels with the patient, and both sides keep a
register.

## The procedure

```mermaid
sequenceDiagram
    participant DA as Doctor, A
    participant GA as Gateway A
    participant GB as Gateway B
    participant DB as Doctor or nurse, B
    DA->>GA: ask (reason, condition, needs, urgency)
    GA->>GB: transfer.request (sex and age only, no identity)
    alt network up
        DB->>GB: agree or refuse on screen
        GB->>GA: transfer.answer
    else network down
        DA->>GA: phone agreement: who, when, which number
    else life-threatening, no agreement possible
        DA->>GA: the reason the transfer goes on
    end
    Note over GA: the director on duty confirms
    GA->>GA: access_grant for B, and a transfer entry, in the shared file
    GA->>GB: transfer.confirmed (the file)
    Note over DA,DB: form n°03 printed, ambulance
    DB->>GB: identity matches: registered from the file, stay opened
    GB->>GA: transfer.arrived (or to_check)
```

| Step | Route | Role |
|---|---|---|
| Ask | `POST /api/transfers` | doctor (`transfer.create`) |
| Phone agreement, or emergency without one | `POST /api/transfers/out/{id}/phone` | doctor |
| Agree or refuse | `POST /api/transfers/in/{id}/answer` | doctor (`transfer.create`) |
| Confirm | `POST /api/transfers/out/{id}/confirm` | director on duty (`transfer.confirm`) |
| Admit | `POST /api/transfers/in/{id}/arrive` | nurse (`handover.accept`) |
| Register | `GET /api/transfers`, `GET /api/transfers/{in,out}/{id}` | anyone who reads identities |

Form n°03: `#/transfers/out/{id}/form`, printed, French and Arabic side by
side whatever the screen's language. It holds identity, blood group with
"À recontrôler avant transfusion", allergies, treatments with their times,
released and pending results, reason, condition, needs, the agreement (who,
when, number) and places to sign. All in plain text: nothing needs a scan.

## Security audit

| | |
|---|---|
| **Information** | Before confirmation: reason, condition, needs, urgency, sex, age, the staff number of the doctor. After: the whole shared file, through the existing access grant (#41). |
| **Who, why** | The receiving hospital, to decide and prepare. It learns who the patient is only once the director on duty confirms. |
| **Risks** | 1. A hospital reads a patient's file by asking for or faking a transfer. 2. A third hospital changes another's transfer (confirms, or marks arrived). 3. A malformed message corrupts the register. 4. A replayed message runs a step twice. 5. Someone without the role confirms. 6. The transfer is shown as done before it is. |
| **Controls** | 1. The request carries no identity; access is an `access_grant`, agreed by the hospitals under the rules of #40, only after confirmation. The agreement rules were not loosened: a hospital without access still cannot write to or be sealed for a file. 2. The sender of a message is the hospital the peer port authenticated over Nebula, never a name in the message. A transfer is stored under (direction, other hospital, ID): a message from C about A's transfer finds nothing. 3. Messages are decoded strictly (unknown fields refused), every text field is length-limited and stripped of control characters, IDs must be ULIDs. 4. The queue stores a message once, and its handler runs in the same transaction (#8). 5. Each route requires its action; refusals are audited by `staff.Require`. 6. Steps only move forward from the expected state; the access shows "waiting" until agreed. |
| **Audit** | `transfer.ask`, `transfer.agreement`, `transfer.answer`, `transfer.confirm`, `transfer.arrive`, with the other hospital as recipient; plus the queue's `message_sent` and `message_received`. |
| **Tests** | `internal/transfer`: `TestTheRequestTellsWhyButNotWho`, `TestConfirmingGivesTheReceiverAccess`, `TestNetworkDownThePhoneAgreementIsRecorded`, `TestNoAgreementOnlyForALifeThreateningEmergency`, `TestArrivalAdmitsHerWithHerInformation`, `TestAWrongIdentityStaysToCheck`, `TestAnotherHospitalCannotTouchATransfer`, `TestAMalformedRequestIsRefused`, `TestTheSameMessageTwiceChangesNothing`, `TestOnlyToAListedHospital`, `TestArrivalWhereAdmissionDoesNotRun`, and `TestTheProcedureThroughTheRoutes` (two real nodes, real sign-in: each step refused to the wrong role). |
| **Residual risk** | A phone agreement is what the doctor types: the system records who wrote it and when, not that the call happened, as on paper. The receiving hospital sees a sex, an age and the clinical reason before confirmation. Arrival registers the patient and opens the stay in two steps; if the second fails, the patient exists without a stay and admission opens it by hand. |

## The record on paper (#46)

When the network is dead, the shared file travels with the patient. Once the
director on duty confirms, form n°03 ends with QR codes, two to a page, each
8 cm when printed: the two entries the confirmation wrote, as the exact signed
and sealed bytes. First the access given to the receiving hospital, then the
transfer.

A sealed entry is padded to 4 KB and encrypted, so it does not compress: about
4.6 KB, or 6,900 characters of base45. One entry is printed as four codes of
at most 1,800 characters (QR version 25, about 0.6 mm a module). Each code is
`HP:<tag>:<i>/<n>:<piece>`. The tag is the first 6 hexadecimal digits of the
entry's SHA-256, so the scanner knows which codes go together. Joined, the
pieces are `H1:` + base45(zlib(entry)), as #198 defined.

At the receiving hospital, the **Fiche papier** screen reads the codes from
the camera, from a photo, or from their text, all offline. It shows who
signed each entry and, if the entry is locked for this hospital, what it
says. **Soumettre** puts them in this hospital's queue, the access first,
and they are agreed when the other hospitals answer. Admission then registers
the patient from the plain text of form n°03.

| Route | Role |
|---|---|
| `GET /api/transfers/out/{id}/paper`: the codes, once confirmed | anyone who reads identities |
| `POST /api/paper/read`: check scanned codes | `patient.clinical.read` (doctor, nurse) |
| `POST /api/paper/submit`: submit them | `file.share` (doctor) |

### Security audit

| | |
|---|---|
| **Information** | The two sealed entries: their headers in clear (file, entry, type, hospital, author, time, receivers), their content locked for the sending and receiving hospitals only. The access also locks the keys of the file's earlier entries. |
| **Who, why** | Whoever holds the paper, so the receiving hospital gets the file without a network. Only the receiving hospital can open it. |
| **Risks** | 1. A changed code puts false medical text in the file. 2. Someone prints codes in a hospital's name. 3. A third hospital, or whoever finds the paper, reads the patient's file. 4. The same entry submitted twice, by the receiver and by the sender once back, is recorded twice. 5. Codes of two entries mixed, or the transfer submitted before the access. 6. A huge or malformed code fills the memory. |
| **Controls** | 1. The gateway checks the exact bytes against the signature of a hospital of the signed list before anything is shown; base45, zlib's checksum and the tag each also refuse a change. 2. Only a hospital's own key signs its entries; an unknown signer is refused (`ErrNotEntry`). 3. The content is sealed (HPKE) for the receivers only; a third hospital sees the header, and the code shows nothing in clear. 4. Agreement keeps an entry once, by its bytes (#39); a hospital that already has one does not send it again. 5. The tag groups codes and is checked against the joined entry; the gateway submits the access first, whatever the order of scanning. 6. At most 9 codes of 1,800 characters an entry, 4 entries, 64 KB a request; unpacking stops at 128 KB. |
| **Audit** | `transfer.paper` at the sender; `paper.read` and `paper.submit` at the receiver, with the signing hospital as recipient. Refusals are audited by `staff.Require`. |
| **Tests** | `internal/paper`: `TestPartsRoundTripInAnyOrder`, `TestJoinRefuses`, `FuzzJoin`. `internal/network/shared`: `TestBScansWhatASigned`, `TestAChangedCodeOrStrangerIsRefused`, `TestSubmittedByBothItExistsOnce`, `TestADestroyedBSubmitsItStillSignedByA`, `TestTheAccessComesFirst`. `internal/transfer`: `TestThePaperThroughTheRoutes`. Web: `qr.test.ts` (a printed code decodes back exactly), `paperCodes.test.ts`. Live: `demo/network/check_paper.sh`, 17 checks. |
| **Residual risk** | Whoever holds the paper learns the header: which hospitals, when, which staff number, and that a transfer took place. The paper can be lost: it is a copy, the sender still holds the entries and sends them on return. Proofs that other hospitals had stored the entry (the "should" item) are not printed: the receiver relies on the sender's signature, then on agreement. |

## Limits

- Only on the gateway, like the shared file. B and C run as one node, so the
  whole procedure works there. At A, the gateway runs no department: arrival
  answers `not_here`, and admission registers the patient from its own screen.
- No ambulance tracking, and we do not choose the hospital (spec exceptions).
- Two destinations (M4-04) are not done.
