# Resilient Hospital: product requirements

**Event:** DevFest Algiers 2026, Challenge 01
**Date:** 2026-12-11
**Status:** As built at submission.
**Updated:** 2026-12-12, to say what is built.

This page says what we build and why. Detailed acceptance criteria stay in
[hospital-specifications](https://github.com/Devfest-alger/hospital-specifications),
cited here by story ID (`M1-09`, `M4-05`). The specs record the decisions of
[issue #1](https://github.com/Devfest-alger/resilient-hospital/issues/1) since
[issue #25](https://github.com/Devfest-alger/resilient-hospital/issues/25)
was merged on 2026-12-11. Where the two still differ, section 12 says where.

## Project Facts

- **Stack:**
  - Go 1.27.5, one program
  - SQLite inside the program, pure Go driver `modernc.org/sqlite`, no ORM
  - Raft through `hashicorp/raft`, its log in `raft-boltdb`, agreed entries in SQLite
  - Nebula 1.10.3 or later between hospitals
  - React screens built into the program
  - Entries: COSE signatures over CBOR (`veraison/go-cose`, `fxamacker/cbor`)
  - Locking: HPKE (RFC 9180, Go standard library) protects each entry's key.
    XChaCha20-Poly1305 encrypts the content.
  - Permission rules in Cedar (`cedar-go`), checked against a schema
  - Package managers: Go modules, and npm for the screens
- **Architecture:** peer-to-peer, no central server. One program started with a
  role. Modules: `internal/feed`, `internal/hospital`, `internal/access`,
  `internal/network`, `internal/envelope`, `web/`.
- **Language & Layout:** screens in French (left to right) and Arabic (right to
  left). Numbers and units stay left to right. Fonts: Schibsted Grotesk and Vazirmatn (Arabic). The
  submitted document is in Arabic or English.
- **Platform:** department PCs in a browser, scan screen also on a phone. Demo
  in Podman. A real installation is one program file and
  one configuration file per machine, without containers.
- **Performance targets:** see section 9. Data volume and concurrent users:
  unbounded, revisit at Final Phase.
- **Mode:** collaborative (three people, pull requests, review).
- **Constraints:**
  - Two days of event
  - Synthetic data only, never real patient data
  - No internet, cloud or external login needed for local work
  - Old PCs, slow or intermittent links
  - We write no cryptography ourselves

## 1. Problem

A woman with heavy bleeding after birth is moved from a local hospital to a
specialist one. Her medical information travels separately from her, or not at
all.

We treat **one cause**: information gets separated from the patient. We do not
fix the shortage of specialists or equipment that makes transfers necessary.

Evidence and its limits are in the specs'
`dev-team/2026-12-10_research-evidence.md`. No practitioner has reviewed our
screens yet.

## 2. Goals and non-goals

**Goals**

1. One hospital runs its core operations alone.
2. A department keeps working when the others are down.
3. Hospitals agree on a shared patient file without a central authority.
4. A transfer carries the record even when every network is dead.
5. Access is refused by default, and every access is recorded.

**Non-goals**

- Replacing the national electronic medical record (DME). We sit beside it.
- Medical advice, dose calculation, drug interaction checks
- Billing, meals, cleaning, ambulance tracking, supplier orders
- Medical image archives (PACS, DICOM), analysis machine connections
- FHIR import
- Protection against a hospital that cheats on agreement

## 3. How we are judged

| Criterion | Points |
|---|---:|
| One hospital works well on its own | 35 |
| Distributed architecture: agreement, failure, recovery | 25 |
| Completeness: a stranger can install and run it | 25 |
| Problem, impact and innovation | 10 |
| Usability and communication | 5 |

## 4. Users

| Role | Can do |
|---|---|
| Administrator | Staff, peers, backups, audit. **No medical content** |
| Admission clerk | Patients, admissions, beds, appointments. No results |
| Doctor | Patients in their care, requests, transfer, share |
| Nurse or midwife | Care notes, give medicine, collect specimens, handovers |
| Lab technician | Receive specimens, enter results |
| Lab doctor | Verify, release, correct results |
| Pharmacist | Dispense, stock |
| Radiology staff | Schedule, perform, report |
| Guard director | Confirm a transfer for the hospital |

## 5. Architecture

```mermaid
flowchart TB
    subgraph A["Hospital A: one node per department"]
        direction LR
        AD[Admission] & MA[Maternity] & LA[Laboratory] & PH[Pharmacy] & RA[Radiology] & SU[Surgery] <--> GA[Gateway]
    end
    subgraph B["Hospital B: one node"]
        GB[All departments and gateway]
    end
    subgraph C["Hospital C: one node"]
        GC[All departments and gateway]
    end
    GA <-->|"Raft over Nebula"| GB
    GB <-->|"Raft over Nebula"| GC
    GA <-->|"Raft over Nebula"| GC
    A -.->|"printed form with QR code"| B
```

| Hospital | Role in the story |
|---|---|
| A | Local public hospital. The patient starts here |
| B | Specialist mother and child hospital. Receives her |
| C | University hospital. Third voter and backup for A |

### Inside a hospital

- Each thing has **one owner department**. Others send requests.
- Each node has its own database and signs staff in by itself.
- Departments pull each other's numbered event feeds directly. No message
  broker. A restarted department asks "what came after 41?".
- The gateway holds the hospital's keys and speaks to other hospitals.
- Backup (#47): an online backup is encrypted for a public key, so the machine
  that makes it cannot open it. A restore writes only databases and public
  files, checks each against its fingerprint, and never replaces data that is
  there. A restored node starts a new feed identity (`SETUP.md`).
- Screens use port 8080, node to node traffic uses 8443 with mutual TLS.
  Screens are served over HTTPS (#16). A hospital has one certificate authority
  for its screens, kept off the nodes, and each node has its own certificate and
  key from it (#68, `docs/lan-https.md`).

### Between hospitals

- **Network:** Nebula. Each hospital runs **its own certificate authority**, and
  every node trusts all three. The CA key is used only to sign, never at
  runtime.
- One network, `10.42.0.0/16`. A partner laboratory or clinic has no authority
  of its own: the hospital that sponsors it signs its certificate (#4).
- **Identity:** a caller is identified by its keys in the signed list, with
  mutual TLS inside Nebula (#7). Never by its Nebula address: any of the
  authorities can issue any address (#3).
- Two lighthouses plus fixed addresses (#5).
- Deny by default: hospitals reach port 8443 only (#6).
- The Nebula certificate admits a machine to the network. It gives **no access
  to records**.
- **Membership:** a signed list of members, valid with two of the three founding
  hospitals' signatures. Its version only goes up (#12).
- **Agreement:** Raft, three voters, one log. An entry is final when two of
  three hospitals have stored it. It runs on the same peer port (#39,
  `docs/agreement.md`). A hospital that lost its disk does not vote until it has
  caught up, so it cannot erase an agreed entry. The first start needs all three
  hospitals reachable once. Each hospital then applies the same acceptance rules to every entry (#40,
  `docs/agreement.md`).
- **Locking (#11, #23):** each entry has its own key. The content is compressed,
  filled with zeros to 4, 16 or 64 KB so its size tells little, and locked. The
  entry's key is locked with HPKE for each receiving hospital, and the header is
  tied to every lock. The author's hospital signs all of it. Shared files get
  random numbers (`docs/message-size.md`).
- **Messages (#8):** a message to another hospital is saved in the gateway's
  outbox with the change that caused it, then sent in order, once per
  receiver. A hospital that is down is tried again after 1, 2, 4 seconds, up to
  30 s apart. The receiver stores each message once, by sender and ID, and
  names the sender from the key, never from the message (`docs/messages.md`).
- **Audit checkpoints (#52):** each gateway agrees on the line count and last
  fingerprint of its own audit every 10 minutes, as an ordinary entry that the
  other two store but cannot read. A rewritten audit differs from its last
  checkpoint and the check names the line. Lines written after the last
  checkpoint can still be cut, and only the gateway's audit is covered, not the
  departments' (`docs/audit-checkpoints.md`).
- **Courier outbox (#112):** while #9 shows a hospital unreachable, its waiting messages are copied every 30 s into bundles that expire after 7 days. The destination signs a receipt under its own label, binding sender, destination, bundle ID and the bundle's SHA-256. A valid receipt, audited first, deletes the bundle and its device copies and marks the messages delivered. Seen is kept in the database (migration 13), so a restart no longer forgets it. Status: waiting, in transit, delivered, expired (`docs/courier-outbox.md`).
- **Partners (#51):** a partner gets one request of its kind of work, never votes, and is never a receiver: the rules refuse any entry locked for a non-hospital (`not_hospital`). Its signed result waits in `partner-held.db` until a person accepts it. FHIR R4 export is a `collection` Bundle with one Provenance per resource, checked in tests; the public validator has not been run. `partner-held.db` is not in the encrypted backup yet.
- **Simulation controller (#120):** `cmd/simulator`, demo only (`demo: true` required), a loopback HTTP API plus server-sent events. It acts only on names read from the demo compose files, through podman argument arrays, and logs every action with its UTC time to `demo/simulator/generated/actions.jsonl` for the report (#123). Not yet run against live Podman: delay needs `iproute2` in the perimeter image.
- **Scenario runner (#122):** `cmd/scenario` runs YAML scenarios from `demo/scenarios/` (steps, then the expected result) through the simulator's loopback API only, after `GET /api/demo` says true. Files are strictly validated (known fields, allow-listed kinds, names checked against the demo setup, bounded steps and waits). Six scenarios run; replayed-messages and wrong-clock are blocked until the simulator gains replay and clock actions. Tested against a fake Podman runner only, not yet run on the live demo (`docs/scenarios.md`).
- **Resilience report (#123):** each scenario run can save a report (`cmd/scenario -report`) in Markdown and JSON, comparing the section 9 targets with measured numbers. A figure that cannot be measured is reported "not measured" and counts as not met, so the overall verdict cannot pass until every target is measured. Tested against a fake Podman runner only (`docs/resilience-report.md`).
- **Key recovery (#19):** the backup private key is split with Shamir 2 of 3 (`github.com/corvus-ch/shamir`): parts sealed with HPKE to B's and C's directory sealing keys, and a printed envelope. Every part is checksummed and bound to its hospital and split. A rebuilt key is used only if it matches the backup public key. Two of three directors decide a hospital is lost (`docs/key-recovery.md`). Replaces the single backup hospital of M3-12.
- **Courier bundle (#111):** a bundle of sealed entries signed by the sending
  hospital, to carry on a device that cannot read or change it. On arrival, in
  this order: size, signature by a hospital in the signed list, expiry, replay,
  each entry, then the waiting area, where a person must still accept it. The
  sender hears one generic "rejected"; the reason goes to the local audit only.
  Seen bundle IDs are kept in the database since #112 (`docs/courier.md`). Messages waiting for a hospital are kept and
  confirmed by the courier outbox (#112). Carrying a bundle on an enrolled
  device is #114, not built.
- **When even the local network is down: opportunistic networking**
  Nebula connects hospital gateways, but it cannot help when a department
  loses its local connection or when two hospitals have no reachable internet
  path. For these cases, Wasl uses Delay-Tolerant Networking (DTN).

  The mobile application turns each pending update or transfer into an
  encrypted, signed bundle with a unique identifier, destination, creation
  time and expiry policy. It is kept locally until delivery is confirmed.
  Nearby enrolled devices exchange bundles using Bluetooth or Wi-Fi Direct.
  Each device checks the bundle's integrity, stores it and forwards it when
  it encounters another authorised relay or the destination.

  There is no fixed route and no assumption that two devices are connected
  at the same time. A doctor can carry a bundle between departments, or a
  staff member travelling from A to B can carry a patient's transfer package.
  The network is formed by the devices that happen to be available.

  Relays never need to read patient information. The bundle is encrypted
  for its intended hospital, and its signature identifies the hospital
  that created it. Duplicate copies are harmless: gateways process a
  message identifier only once and return a signed delivery receipt.
  The sender keeps its copy until that receipt arrives.

  A DTN delivery is still a pending delivery, not an agreed record. Once
  the destination gateway receives the bundle, it performs the normal
  validation and submits the entry to the Raft group. The existing
  two-of-three rule decides when the shared record becomes final.
- **Network status (#9):** each gateway asks the other hospitals every 10 seconds
  and keeps the answers in memory. A hospital is reachable when its last check
  succeeded, not longer ago than 30 s. `hospital peers` and
  `GET /api/network/status` show it with the messages waiting, for a signed-in
  account only.
- **The mobile layer: communication without infrastructure**
  An optional Wasl application runs on doctors', nurses' and other authorised
  staff devices. It keeps an encrypted local queue of the records and messages
  the user is allowed to access. When the hospital network is unavailable, the
  application discovers nearby enrolled devices using Bluetooth Low Energy
  (BLE) and transfers encrypted bundles over Bluetooth or Wi-Fi Direct.
  A device stores what it receives and forwards it when another suitable device
  becomes reachable. It does not need to know the final route.

  The same mechanism works between hospitals. If A cannot reach B through
  Nebula, a signed transfer bundle can travel with staff devices until an
  enrolled device at B receives it. The receiving gateway verifies the
  hospital signature, permissions and message identifier before accepting it.
  A signed receipt travels back through the same mechanism.

  Phones are transport relays, not trusted record holders or Raft voters.
  They cannot open records for which their users have no permission, and
  carrying a message does not make it agreed. The two-of-three gateway rule
  remains unchanged.
- **Limits on what one hospital can ask (#21):** one hospital may make 3600
  requests an hour to another's peer port, counted by the name its key has in
  the signed list. Above that it gets "429 Too Many Requests" with the wait,
  and the refusal is logged once a minute with how many were refused. A message
  refused this way is not lost: its sender tries again. Messages are limited to
  64 KB, and the receiver stops reading at that limit, so a huge message does
  not use its memory. Raft connections have their own limits: 16 open at once
  and 600 new ones an hour per hospital (#116). Received text is kept as it
  came and shown quoted, never as markup (`docs/limits.md`).
- **Keys (#20):** each hospital makes a new sealing key every week and announces
  it with its own signature. A sender locks only for a key whose announcement
  holds. A key is destroyed 44 days after it is made (14 days announced, then
  the 30 days a message may wait). A waiting message is locked again under the
  current key before its old key goes (`docs/key-rotation.md`).

```mermaid
sequenceDiagram
    participant A as Hospital A
    participant L as Current leader
    participant O as Third hospital
    A->>A: encrypt, then sign
    A->>L: propose
    L->>O: store at position 108
    O-->>L: stored
    Note over L,O: 2 of 3 have it: final
    L-->>A: agreed, position 108
```

| Data | Rule | When cut off |
|---|---|---|
| Stock, beds, rooms, specimens | Only the owner writes | Owner keeps working, others see "last heard at" |
| Requests | Each side writes only its own steps | Waits, marked "not received" |
| Audit | Append only, chained | Keeps writing locally |
| Shared patient file | Agreed order, 2 of 3 | Queued. Nothing new agreed without a majority |
| Paper record | Same signed entry as the network | Checked offline, submitted later |

## 6. Features

### M0: access and audit

| ID | Priority | Requirement |
|---|---|---|
| M0-01 | Must | Administrator creates staff with a role in a department |
| M0-02 | Must | Staff sign in on their department's node with everything else off. 5 wrong passwords: 5 minute wait. 10 idle minutes: lock, nothing lost |
| M0-03 | Must | Staff see only what their job needs. Refusals are enforced by the server and recorded |
| M0-04 | Must | Every access is recorded, without medical content |
| M0-05 | Must | A changed or removed audit line is detected and named |
| M0-06 | Should | Hospitals hold each other's audit fingerprints |

### M1: hospital core

| ID | Priority | Requirement |
|---|---|---|
| M1-01 | Must | Find or register a patient, names in Arabic or French |
| M1-02 | Must | Open a provisional patient with sex and approximate age |
| M1-03 | Must | Confirm an identity or link two records. Nothing merges by itself |
| M1-04 | Must | Admit with a reason and a responsible team |
| M1-05 | Must | Hand over. The sender stays responsible until accepted |
| M1-06 | Must | Beds: free, used, to clean, closed |
| M1-07 | Must | Discharge, deciding on every open request |
| M1-08 | Should | Appointments |
| M1-09 | Must | Send a request, even when the other department is down |
| M1-10 | Must | One work list, urgent first |
| M1-11 | Should | Cancel a request that has not started |
| M1-12 | Must | Show received or "Not received. Call them." after 1 minute |
| M1-13 | Must | A department works when all others are stopped |
| M1-14 | Must | Catch up after an outage, no loss, no duplicate |
| M1-15 | Should | Rebuild a replaced machine from the gateway's copy |

### M2: departments

| ID | Priority | Requirement |
|---|---|---|
| M2-01 | Must | Urgent arrival on one screen, with allergies or "not known" |
| M2-02 | Should | Birth and newborn, linked to the mother |
| M2-03 | Must | Emergency cupboard works with the pharmacy down |
| M2-04 | Must | Follow each specimen |
| M2-05 | Must | Results visible only after a second person verifies them |
| M2-06 | Should | Correct a result, old value stays readable |
| M2-07 | Must | Dispense, partial quantities shown |
| M2-08 | Must | Stock by batch and expiry, never below zero |
| M2-09 | Must | Schedule imaging, one examination per room |
| M2-10 | Must | Released report with one image up to 2 MB, image never shared |
| M2-11 | Must | Schedule operations without room overlap |
| M2-12 | Must | Readiness list |
| M2-13 | Must | Handover after the operation |

### M3: shared patient file

| ID | Priority | Requirement |
|---|---|---|
| M3-01 | Must | Open a shared file with a random number |
| M3-02 | Must | Share a result or event, only on a person's action |
| M3-03 | Must | Update the summary. A concurrent change becomes "To check" |
| M3-04 | Must | Only the author hospital corrects its entry |
| M3-05 | Should | Link two files of one person |
| M3-06 | Must | Entries accepted by a majority, same order everywhere |
| M3-07 | Must | Agreement continues with one hospital down |
| M3-08 | Must | Labels: Local only, Waiting, Agreed, To check, Rejected |
| M3-09 | Must | Give a hospital access to a file |
| M3-10 | Must | A hospital without permission is refused and cannot read a copy |
| M3-11 | Should | Emergency access (open question 3) |
| M3-12 | Must | A backup hospital holds the key (open question 4) |
| M3-13 | Must | Entries wait safely while cut off |
| M3-14 | Must | Catch up without duplicates |
| M3-15 | Must | A doctor compares two versions and decides |
| M3-16 | Must | Three founding hospitals start from one checked member list |
| M3-17 | Must | A new hospital joins by written steps |
| M3-18 | Could | Remove a hospital or replace its keys |
| M3-19 | Should | A partner laboratory sends a result, accepted by a person |
| M3-20 | Should | FHIR R4 export |

**Shared:** summary (allergies, blood group, long-term conditions and
medicines), released lab results, imaging conclusions, care events, transfers,
remarks.
**Stays local:** daily notes, drafts, unreleased results, images, beds, stock,
staff, appointments.

### M4: transfer

| ID | Priority | Requirement |
|---|---|---|
| M4-01 | Must | Ask another hospital and record its agreement, also by phone |
| M4-02 | Must | Official evacuation form filled from the record, French and Arabic |
| M4-03 | Must | Receive and admit with the information, blood group marked "check again" |
| M4-04 | Must | QR code printed twice, each at least 7 cm |
| M4-05 | Must | Scan with no network. A changed code is refused |
| M4-06 | Must | The scanned record joins the shared file once, even if the sender is gone |
| M4-07 | Should | Show whether others had already agreed |
\paragraph{If the hospitals cannot reach each other}
The transfer does not stop when the direct connection fails. A's doctor
can prepare the signed transfer bundle in the mobile application.
It is stored on the device and forwarded through nearby enrolled staff
devices until it reaches B. The receiving team is notified when its
gateway accepts the bundle, and A receives a signed delivery receipt
when a path back becomes available. The printed form and its QR code
remain the fallback when no enrolled device can be reached.

### M5: delivery

| ID | Priority | Requirement |
|---|---|---|
| M5-01 | Must | One command starts the three hospitals |
| M5-02 | Must | Encrypted backup and restore |
| M5-03 | Must | Invented data and a reset command |
| M5-04 to M5-06 | Must | Three demo scenarios (section 8) |
| M5-07, M5-08 | Must | Security audit with tests |
| M5-09 to M5-11 | Must | Document of 4 pages, video of 3 to 5 minutes, clean install |

## 7. Security rules

- Deny by default. An error while checking access means "denied".
- Trust nothing a peer says about itself. Its rights come from our signed list.
- Verify the exact bytes received before decoding them.
- Nothing medical is deleted. A correction is a new version.
- Nothing is shown as agreed before it is.
- Incoming outside records wait until a person accepts them (#14).
- Never commit keys, private certificates, tokens or `.env` files.
- Every security control has a test proving the attack fails.

## 8. Demo

The patient, Amina, 29, is invented.

| Scenario | What happens | What it proves |
|---|---|---|
| Normal day | Admission, lab, medicine, ultrasound at A. B shares a result. C is refused, then gets access through a transfer | Departments and hospitals work together |
| Cut off | A's pharmacy stops, maternity uses its cupboard. B and C lose all links, C scans B's paper record. Links return | Work continues, no duplicate, audit survives |
| Hospital destroyed | B is deleted after printing. C submits the record and reads the whole file | One lost hospital loses nothing agreed or printed |

Sharing and transfers run between B and C: at A they are on the gateway, where
no doctor can sign in yet.

Each run reports what was cut, what worked, what waited and the recovery time.

## 9. Measurable targets

| Target | Value |
|---|---|
| Stopped hospital shown as unreachable (#9) | within 30 s. Built: checked every 10 s, seen within about 15 s in the test |
| Message visible on the other hospital (#24) | within 5 s |
| Department feed polling | every 1 s, backing off to 15 s |
| Entry content | at most 64 KB |
| Paper record before base45 | at most 1,100 bytes |
| QR scan from folded paper | at least 9 of 10 |
| Duplicates and lost messages after recovery | 0 |
| Requests one hospital may make to another | 3600 an hour (#21). A working hospital made at most 3 an hour in the demo |
| Raft connections one hospital may hold | 16 open at once, 600 new an hour (#116). In the demo at most 2 at once and 26 in 12 minutes |
| New leader after the leader stops | about 2 s in the tests, 6 to 10 s in the demo, stopping the containers included (#39) |

To measure during the event: memory and disk per node, catch-up time, entry
size.

## 9.1 Impact model

\emph{Activities:} install a node per department, enrol peers, share at
transfer, and enrol staff devices in the mobile relay network.

\emph{Outputs:} departments that keep working during cuts. A shared
file the receiving hospital can read when the patient arrives.
An audit of every access. Encrypted bundles that can travel between
departments and hospitals without a continuous network connection.

## 10. Build order

| Milestone | Issues |
|---|---|
| Core 1: hospitals talk over Nebula | #2 to #10, #24, #25 |
| Core 2: secure exchange and agreement | #11 to #18, #39, #40 |
| Hospital operations | #27 to #38 |
| Shared file, transfer and delivery | #41 to #52 |
| Hardening | #19 to #23 |

Hospital operations depend only on #2, so they run in parallel with Core 1
rather than after it. They carry the largest share of the score. Test the paper
scan (#44) on the first day.

**Closed is not always running.** These are tested libraries that the running
program does not call yet: permission rules per patient (#13), emergency access
(#17) and weekly key rotation (#20).

## 11. Limits we say out loud

- A cheating leader can delay entries, not forge them.
- Access is per patient file and cannot yet be taken back.
- At hospital A, shared files and transfers are on the gateway, which runs no
  department, so no doctor of A can sign in there. B and C do them.
- Peers see that a file exists and which hospitals write to it.
- Local disks rely on the operating system's encryption.
- A cut-off department keeps accounts disabled elsewhere until it reconnects.
- \emph{The network can move with the staff.} If a department loses
  its connection to the local node, its staff can exchange pending
  information through the mobile application using Bluetooth or Wi-Fi
  Direct. If A and B lose their connection entirely, an encrypted
  transfer bundle travels between enrolled devices until it reaches B.
  Devices store and forward messages without needing a permanent route.
  Unique message identifiers prevent duplicate processing, and signed
  receipts confirm delivery. Relays cannot read patient records, and
  the hospital gateways still validate and agree on every shared entry.
- If two hospitals lose their disks together, agreement stops until people
  decide: the third may hold entries only it has.
- If one hospital sets itself up for the first time and restarts before the
  other two have, agreement does not start. Deleting the `agreement` folder on
  all three fixes it, and nothing is lost because nothing was agreed yet. Known,
  not fixed.
- A hospital removed from the list is cut off, but still counts as one of the
  three voters. A fourth hospital can be admitted (#171) but cannot vote yet.
- Any of the three can still add bytes, up to 128 KB, to the agreed list. Every
  hospital rejects an entry that breaks the acceptance rules (#40), but keeps
  it in the list.
- The limits on requests and connections are counted in memory and start again
  when the gateway restarts. A hacked voter can still send Raft messages, such
  as vote requests, on the connections it is allowed: Raft's own rules decide
  them. Known, not fixed.
- Any screen that shows a received message must show it as text. The program
  never turns a note into markup.
- A stolen sealing key opens only what was locked for it, in the two weeks it
  was announced. A record already read is not locked again.
- A record's size shows within three sizes, and who talks to whom shows. No
  dummy traffic is sent: it costs bandwidth (#23).
- Work saved only on a destroyed machine, not yet copied, is lost.

Opportunistic delivery is not immediate delivery. It depends on staff
carrying enrolled devices, Bluetooth or Wi-Fi Direct being available, and a
device eventually encountering another relay or the destination. A message can
remain pending for hours if nobody carries it. Devices must be enrolled,
protected against loss and remotely revocable. The application limits stored
records to those needed for the user's work, encrypts its local queue and
removes delivered bundles after a signed receipt. DTN improves the chance of
delivery; it does not guarantee it.

## 9.2 Let's launch pilot steps

After step 3 (Paper QR fold-and-scan test), add:
\item Test opportunistic delivery inside and between hospitals.
Disconnect two department nodes and verify that enrolled staff devices
can exchange and forward encrypted bundles. Then isolate A from B and
simulate a transfer carried by staff devices. Verify signatures,
destination restrictions, duplicate handling and signed delivery
receipts. \emph{Team and hospital IT staff.}
[Enrolled Android devices, Bluetooth or Wi-Fi Direct, and test data.]

\emph{Decide to proceed or stop:}
The opportunistic delivery test must deliver all queued test bundles
without loss or duplicate processing, reject unauthorised devices and
records, and preserve the pending status until the destination gateway
accepts the entry.

## 12. Open questions

### Where the issues and the specs disagree

| # | Question | Specs say | Issues say | Proposal | Blocks |
|---|---|---|---|---|---|
| 3 | Emergency access | M3-11: approved by a doctor first, opens the file | #17: summary only, reviewed within 24 h, Must | #17: discloses less and works at night. Built as #17 says (`internal/access/emergency.go`), not called by the program yet | #17 |

### Answered by what we built

| # | Question | Answer | Where |
|---|---|---|---|
| 2 | How a record is locked | HPKE locks each entry's key for each receiver. XChaCha20-Poly1305 locks the content. Both come from the Go libraries, not our own code | #11, `internal/envelope` |
| 4 | Surviving a destroyed hospital | The backup key is split 2 of 3 among B, C and a printed envelope, replacing the single backup hospital of M3-12 | #19, `internal/recovery` |
| 5 | Permission rules | Cedar, as the issue said, with the rules in `internal/access/rules.cedar` and a schema checked by the tests. Any Cedar error means denied. The proposal was plain Go rules: issue #13 chose Cedar instead | #13, `internal/access` |
| 6 | Exchange model | In part. One replicated log (#39) carries entries that are each locked per receiver (#11). The queue (#8) is built: it carries messages between hospitals until they arrive. The acceptance rules (#40) and the shared file (#41) put entries into the log. Keys are per entry, not per patient file | #39, #11, #41 |

### Not yet checked

7. Answered: a per-hospital Nebula authority cannot be restricted to its own
   address range without cutting hospitals off (#3). Section 5 says how
   callers are identified instead.
8. Answered: the sponsoring hospital's authority signs a partner (#4).
9. The QR scan from folded paper (section 9) has no measured result recorded in
   this repository (#44).

### Still open

10. No midwife, emergency doctor or ambulance worker has reviewed our screens.
