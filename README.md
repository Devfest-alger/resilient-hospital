# Resilient Hospital (Wasl / وصل)

DevFest Algiers 2026, Challenge 01. A hospital system whose departments keep working when the network fails, and whose hospitals share a patient's file without any central server.

- **Solution document (4 pages):** [in the submission folder](https://drive.google.com/drive/folders/1qRATGwh5IIy8UUUU0rdGEwMkEcZ0ceHA?usp=sharing)
- **Video (3 to 5 minutes):** [in the submission folder](https://drive.google.com/drive/folders/1qRATGwh5IIy8UUUU0rdGEwMkEcZ0ceHA?usp=sharing)
- **The brief we answer:** [hospital-specifications](https://github.com/Devfest-alger/hospital-specifications)
- **Privacy and security audit:** [docs/security-audit.md](docs/security-audit.md)
- **Live demo (invented data only):** [hospital A](https://a.hospital.158-220-96-3.sslip.io), [B](https://b.hospital.158-220-96-3.sslip.io), [C](https://c.hospital.158-220-96-3.sslip.io). To sign in and test, use the invented accounts in [hospital-demo-accounts.pdf, in the submission folder](https://drive.google.com/drive/folders/1qRATGwh5IIy8UUUU0rdGEwMkEcZ0ceHA?usp=sharing).

Contents: [Problem](#the-problem) · [What it does](#what-it-does) · [Architecture](#architecture) · [Distributed system](#the-distributed-system) · [Install](#install-and-run) · [Fixtures](#synthetic-fixtures) · [Enrolment](#enrol-a-hospital-peer-enrolment) · [Operation](#normal-operation) · [Outage](#when-there-is-an-outage) · [Recovery](#recovery) · [Backups](#backups-and-restores) · [Troubleshooting](#basic-troubleshooting) · [Audit](#privacy-and-security-audit) · [Dependencies, credits, license](#dependencies)

## The problem

A woman with heavy bleeding after birth is moved from a local hospital to a specialist one. Her medical information travels separately from her, or not at all.

We treat **one cause**: information gets separated from the patient, because each hospital's system stops when its network does, and hospitals have no safe way to share a file without a central server that would fail all at once and hold every record in one place. We do not fix the shortage of specialists or equipment that makes transfers necessary.

Our answer has three rules:

1. **Local work never waits.** Each department keeps its own database and accounts, and works with every other machine off.
2. **Nothing is shown as agreed before it is.** A message that has not arrived says "waiting"; a shared entry is "agreed" only once a majority of hospitals saved it.
3. **A hospital sees only what was sealed for it.** Every shared record is signed, and locked with its own key for each hospital that may read it.

## What it does

**Built, tested and deployed:** three hospitals run on a public server, redeployed after each green push to `main`.

| | |
|---|---|
| One hospital | A node per department (admission, maternity, laboratory, pharmacy, radiology, surgery), each with its own database, working with the others off |
| Staff | Accounts, roles, deny by default, every refusal and every read audited |
| Between hospitals | One Nebula network with one authority per hospital, and mutual TLS on top |
| Shared patient file | One agreed list of entries (Raft), each record signed and sealed for its receivers |
| Membership | A new hospital joins with a single-use invitation and the approval of a majority |
| Delivery | Outbox with exactly-once delivery, signed courier bundles, partner laboratories, FHIR export |
| Safety of data | Encrypted backup and restore, and a backup key that two of three holders can rebuild |
| Evidence | Privacy and security audit, and eight attacks on the running hospitals, each stopped |
| Screens | The main work lists ([docs/screens.md](docs/screens.md)) |
| Transfer | A patient is transferred with the official form, and the receiving hospital knows who is coming and why |
| Paper record | The printed form carries the signed entry as a QR code, readable when every network is down |
| Courier device | An enrolled hospital tablet or laptop carries bundles across a dead network |
| Attack panel | Each attack is played live, refused, and leaves an audit line |
| Growing the network | A new hospital is admitted live, applies everywhere without a restart, catches up as an observer and is promoted to voter |

All data is invented. The demo runs on Podman and on the demo server.

![Maternity work list while the pharmacy is unreachable: the urgent request says "Not received. Call them.", and the other requests keep moving](docs/images/maternity-worklist.png)

*The maternity work list at hospital A while the pharmacy is unreachable (screens in French and Arabic, invented data). Work goes on, the waiting request is kept, and the screen says plainly that it was not received and whom to call.*

## Architecture

### The whole system

```mermaid
flowchart TB
    classDef hosp fill:#e8f1ff,stroke:#2b5fb4,color:#0b2a5b
    classDef shared fill:#fff4d6,stroke:#b07a00,color:#4a3300
    classDef outside fill:#f1f1f1,stroke:#777,color:#222

    subgraph A["Hospital A: its own Nebula authority"]
        direction TB
        AD["Department nodes<br/>own SQLite, accounts and audit"]
        AG["Gateway<br/>keys, outbox, audit, screens"]
        AD <-->|"mutual TLS<br/>numbered events"| AG
    end
    subgraph B["Hospital B"]
        BG["Gateway and nodes"]
    end
    subgraph C["Hospital C"]
        CG["Gateway and nodes"]
    end

    AG <-->|"Nebula, then TLS 1.3<br/>port 8443, signed-list keys only"| BG
    BG <--> CG
    AG <--> CG

    LIST["Signed list of hospitals<br/>names, keys, authorities<br/>a majority signs each change"]:::shared
    RAFT["Raft agreement<br/>one ordered list of sealed entries<br/>majority to commit"]:::shared
    LIST -.->|"who may speak"| AG
    LIST -.-> BG
    LIST -.-> CG
    RAFT --- AG
    RAFT --- BG
    RAFT --- CG

    PARTNER["Partner laboratory or pharmacy<br/>never votes, never holds a file key"]:::outside
    COURIER["Courier bundle files<br/>signed, when the network is dead"]:::outside
    PARTNER -->|"signed result waits<br/>for a person to accept"| AG
    COURIER -.->|"carried by hand"| BG

    class A,B,C hosp
```

## The distributed system

There is no central server. Each hospital holds its own data and keys, and a copy of everything the hospitals agreed on. Two hospitals out of three are enough to agree, and one hospital alone still does all its local work.

### Topology and replication

```mermaid
flowchart TB
    classDef leader fill:#dff5e1,stroke:#1e7d32,color:#0d3b12
    classDef voter fill:#e8f1ff,stroke:#2b5fb4,color:#0b2a5b
    classDef local fill:#fafafa,stroke:#999,color:#222
    classDef net fill:#fff4d6,stroke:#b07a00,color:#4a3300

    subgraph HA["Hospital A"]
        direction TB
        A1["Maternity node<br/>own database"]:::local
        A2["Laboratory node<br/>own database"]:::local
        A3["4 more department nodes"]:::local
        AGW["Gateway: Raft voter (leader)<br/>agreed log, outbox, keys"]:::leader
        A1 <-->|"numbered feeds, every second"| AGW
        A2 <-->|"numbered feeds"| AGW
        A3 <-->|"numbered feeds"| AGW
        A1 <-->|"siblings copy events"| A2
    end

    subgraph HB["Hospital B"]
        BGW["Gateway: Raft voter (follower)<br/>agreed log, outbox, keys"]:::voter
    end

    subgraph HC["Hospital C"]
        CGW["Gateway: Raft voter (follower)<br/>agreed log, outbox, keys"]:::voter
    end

    AGW ==>|"Raft: append sealed entries"| BGW
    AGW ==>|"Raft: append sealed entries"| CGW
    BGW <-.->|"outbox messages and receipts"| CGW
    AGW <-.->|"outbox messages and receipts"| BGW
    AGW <-.->|"outbox messages and receipts"| CGW

    LH["Nebula lighthouses: A and B<br/>they help hospitals find each other,<br/>they never see content"]:::net
    LH -.- AGW
    LH -.- BGW
    LH -.- CGW
```

The leader is chosen by the hospitals, not fixed: if it stops, another takes over in about 2 seconds in the tests. All traffic between hospitals uses one port, 8443, with keys from the signed list.

### What each part guarantees

| Data | Rule | When the network splits |
|---|---|---|
| A department's own records | Saved locally in one transaction | Always available, never waits for anyone |
| Events between a hospital's departments | Numbered, copied by sequence, kept by the gateway | A node that was away asks for what came after its last number |
| Messages between hospitals | Kept in the outbox until a receipt, stored once | Wait, then arrive exactly once |
| The shared patient file | Agreed by a majority (Raft) | The majority side goes on, the minority side cannot add, nothing forks |
| The list of hospitals | Signed by a majority, only newer versions accepted | No hospital can change it alone |

So local work stays **available** and the shared file stays **consistent**: in a split, we refuse to agree and never guess.

### When the network splits

```mermaid
flowchart LR
    classDef ok fill:#dff5e1,stroke:#1e7d32,color:#0d3b12
    classDef wait fill:#ffe9d6,stroke:#c05a00,color:#5a2a00

    subgraph MIN["Minority side: A alone"]
        direction TB
        m1["Departments keep working"]:::ok
        m2["Messages for B and C: Waiting"]:::wait
        m3["New shared entry: not agreed,<br/>kept and proposed again"]:::wait
    end
    subgraph MAJ["Majority side: B and C"]
        direction TB
        j1["Departments keep working"]:::ok
        j2["New shared entries agreed"]:::ok
        j3["A shown unreachable within 30 s"]:::ok
    end
    MIN ---|"cut"| MAJ
    MIN --> HEAL["Link returns"]
    MAJ --> HEAL
    HEAL --> R1["A receives the entries it missed"]:::ok
    HEAL --> R2["Outboxes deliver once each"]:::ok
    HEAL --> R3["Same entry proposed twice keeps one position"]:::ok
```

### A hospital that lost its disk

Plain Raft would let a hospital with an empty disk vote at once, and two such votes could erase an agreed entry. Ours does not vote until it has caught up with a leader that proved it still leads.

```mermaid
sequenceDiagram
    autonumber
    participant A as Hospital A (has the entry)
    participant B as Hospital B (new empty disk)
    participant C as Hospital C (was off)
    Note over A,B: A and B agreed an entry while C was off
    Note over B: B loses its disk, A stops
    B-->>C: B does not vote, it has not caught up
    Note over B,C: Nothing is agreed, the entry is not erased
    Note over A: A returns
    A->>B: B receives and saves every agreed entry
    A->>C: C receives what it missed
    Note over B: Now B may vote again
```

Details: [docs/agreement.md](docs/agreement.md), [docs/messages.md](docs/messages.md), [docs/nebula.md](docs/nebula.md).

### Four layers of trust

Each layer answers one question, and a failure at any layer stops the message. Stealing one hospital's Nebula authority is not enough: the thief still needs a key from the signed list (#22).

```mermaid
flowchart LR
    L1["Nebula certificate<br/><i>May this machine join<br/>the network?</i>"] --> L2["Mutual TLS 1.3<br/><i>Which hospital is calling?</i><br/>key must be in the signed list"]
    L2 --> L3["Signed record (COSE)<br/><i>Did that hospital write it,<br/>unchanged?</i> exact bytes checked"]
    L3 --> L4["Sealed per receiver (HPKE)<br/><i>May this hospital read it?</i><br/>own key for each receiver"]
    L4 --> L5["Audit line first<br/><i>Who read what?</i><br/>no line, no read"]
```

### Classes: how hospitals trust and exchange

The real types behind the picture above (Go packages `directory`, `peer`, `agree`, `envelope`, `queue`, `courier`).

```mermaid
classDiagram
    direction LR
    class List {
        directory.List
        +Version()
        +Hospitals()
        +Countersign() another hospital signs
        +Update() only newer and majority signed
    }
    class Member {
        directory.Member
        +string Name
        +string Type  hospital, lab, pharmacy, clinic
        +string NebulaCA
        +bytes SigningKey  Ed25519
        +bytes SealingKey  X25519
    }
    class Peer {
        peer.Peer
        +routes
        +quota  per hospital, per hour
        +Server() accepts only keys in the list
        +Call(to)
        +LimitRequests()
    }
    class Agreement {
        agree.Agreement
        +Propose(entry) position
        +Entries(after, limit)
        +Decision(position)
    }
    class Entry {
        envelope.Entry
        +Header header
        +bytes raw  signed COSE
        +Receivers()
        +Open() with this hospital's key
    }
    class Header {
        envelope.Header
        +string EntryID
        +string FileID
        +string Type
        +string Hospital  the signer
        +string Author  a staff number
        +int64 CreatedAt
        +bytes NINCode  HMAC, not the number
    }
    class Keyring {
        envelope.Keyring
        +Turn() new key each week
        +Destroy() old keys
        +Open(record)
    }
    class Queue {
        queue.Queue
        +Message outbox
        +Send()
        +Receive()
        +Run() retries until a receipt
    }
    class Outbox {
        courier.Outbox
        +Bundle bundles
        +Export(destination)
        +Confirm(receipt)
    }
    class Bundle {
        courier.Bundle
        +string Destination
        +string State
        +time Expires
        +time Delivered
    }
    List "1" o-- "many" Member : lists
    Peer ..> List : checks every caller
    Agreement --> Peer : talks through
    Agreement ..> List : voters come from
    Agreement "1" o-- "many" Entry : agreed list
    Entry *-- Header
    Keyring ..> Entry : opens only what was sealed for it
    Queue ..> Peer : delivers once
    Outbox ..> List : destination must be in it
    Outbox "1" o-- "many" Bundle
```

### Classes: inside one hospital

```mermaid
classDiagram
    direction LR
    class Node {
        node.Node
        +DB  own SQLite
        +Log  numbered events
        +Audit
        +Staff
        +Hospital
    }
    class StaffService {
        staff.Service
        +SignIn(id, password)
        +Require(permission, handler)
        +lock after 10 idle minutes
        +wait 5 minutes after 5 wrong passwords
    }
    class Account {
        staff.Account
        +string ID
        +string Name
        +RoleIn Roles
        +bool Disabled
    }
    class Checker {
        access.Checker
        +Read(request) deny by default
        +cedar rules
    }
    class AuditLog {
        audit.Log
        +Append(record) before the data is sent
        +Check() names a changed line
        +Compare() with agreed checkpoints
    }
    class Line {
        audit.Line
        +int64 Seq
        +bytes Prev  hash of the line before
        +bytes Hash
    }
    class HospitalService {
        hospital.Service
        +patients, requests, stays
        +laboratory, pharmacy, radiology, surgery
    }
    class SharedFiles {
        shared.Files
        +Share() a patient file
        +Grant() access
        +Read()
    }
    class Quarantine {
        quarantine.Store
        +Hold(incoming)
        +Decide() a person links or refuses
    }
    class Door {
        join.Door
        +Ask() public fields only
        +Sign() an approval
    }
    class Invitation {
        invite.Invitation
        +string From
        +string Name  the only name admitted
        +int64 Expires  30 minutes
        +bytes Secret  used once
    }
    class Part {
        recovery.Part
        +byte X
        +bytes Share  2 of 3 rebuild
        +string Public  key check
    }
    Node *-- StaffService
    Node *-- AuditLog
    Node *-- HospitalService
    StaffService o-- Account
    StaffService ..> AuditLog : every refusal
    Checker ..> AuditLog : every read, before it happens
    AuditLog "1" *-- "many" Line : hash chain
    SharedFiles ..> StaffService : who is asking
    SharedFiles ..> HospitalService : which patient
    SharedFiles ..> AuditLog : every read
    Quarantine ..> AuditLog : audit failure leaves it held
    Door ..> Invitation : checked first, used once
    Part ..> Node : three parts, two rebuild the backup key
```

### How a shared record is written

```mermaid
sequenceDiagram
    autonumber
    actor D as Doctor at A
    participant A as A's gateway
    participant R as Raft (A, B, C)
    participant B as B's gateway
    D->>A: share this patient with hospital B
    A->>A: write the audit line first
    A->>A: sign (COSE), pad, lock for B only (HPKE)
    A->>R: Propose(sealed entry)
    R->>R: a majority saves it, entry gets position N
    R-->>A: agreed at position N
    R-->>B: same entry, same position
    B->>B: check the exact bytes, then open with its own key
    A-->>D: "agreed" shown only now
    Note over A,B: A hospital without access stores the entry but cannot open it
```

### A message to a hospital that is down

```mermaid
stateDiagram-v2
    [*] --> Waiting: written in the same transaction as the change
    Waiting --> Waiting: hospital unreachable, try again
    Waiting --> Delivered: the other hospital answered
    Delivered --> [*]: same message twice changes nothing
    Waiting --> InBundle: cut off for long, copied into a signed bundle
    InBundle --> Delivered: a device carries it, signed receipt returns
    InBundle --> Waiting: bundle expired, nothing deleted
```

### Request between two departments

```mermaid
stateDiagram-v2
    [*] --> requested
    requested --> accepted
    requested --> declined: with a reason
    accepted --> in_progress: a step
    in_progress --> in_progress: a later step
    accepted --> done
    in_progress --> done
    requested --> cancelled: asked, not started
    accepted --> cancelled: asked, not started
    done --> [*]
    declined --> [*]
    cancelled --> [*]
```

Every node works the state out again from all of a request's events, so events in any order, or twice, give the same state everywhere. An urgent request not received after one minute says "Not received. Call them." ([docs/requests.md](docs/requests.md)).

### How the demo is built and deployed

```mermaid
flowchart LR
    DEV["Branch, pull request"] --> CI["CI on every pull request<br/>Go tests with race detector<br/>secret scan, dependency check"]
    CI --> MAIN["Merge to main"]
    MAIN --> CHECK["checks workflow passes"]
    CHECK --> DEPLOY["deploy workflow<br/>one forced SSH command only"]
    DEPLOY --> VPS["Team VPS<br/>three hospitals + public<br/>Nebula lighthouse and relay"]
    VPS --> URLS["a, b, c hospital addresses<br/>invented data only"]
```

**Trade-offs, plainly.** Agreement needs a majority, so a hospital cut off alone cannot add to the shared file until it reconnects (its local work continues). Headers show that a file exists and which hospitals write to it, and a record's size shows within three sizes. The list of hospitals needs a majority to change. Each is stated with the rest in [spec.md section 11](spec.md) ("Limits we say out loud") and the audit.

## Prerequisites

| For | You need |
|---|---|
| Running the demo | Podman with `podman compose`, `bash`, `curl`, `/dev/net/tun`. `make` is optional |
| Building and testing | Go, the version in `go.mod` (1.27.5) |
| Rebuilding the screens (rarely) | Node 20.19 or later. The built screens are committed, so you do not need it to run |

Linux is the tested platform, and Windows 11 with Podman 6.2.1 was also tried. Machines of a real hospital need disk encryption: it is an installation requirement. See [SETUP.md](SETUP.md) for each system.

## Install and run

```sh
git clone https://github.com/Devfest-alger/resilient-hospital
cd resilient-hospital
make build && make test      # the program and its tests
make up                      # builds, makes throwaway keys, starts A, B and C, checks them
```

The first run downloads base images and Nebula 1.12.0, so do it once with internet. There is no `.env` file, database server or external account.

| Hospital | Screens (from this computer) |
|---|---|
| A | <https://127.0.0.1:18080> (departments 18081 to 18086) |
| B | <https://127.0.0.1:18180> |
| C | <https://127.0.0.1:18280> |

The invented accounts and their random passwords are written to `demo/network/generated/accounts-A.txt` (and B, C). That folder is git-ignored and never committed. Which authority file to trust for each hospital: [SETUP.md](SETUP.md).

**Configuration** is one YAML file per node (see `configs/example.yaml`). No secret is in it: keys are separate files readable by the program only, and a node refuses a key file others can read. Running without containers: [SETUP.md](SETUP.md#a-real-hospital-without-containers). Minimum equipment: [SETUP.md](SETUP.md#minimum-equipment).

| Command | Does |
|---|---|
| `make up` | Start everything. Safe to repeat: keys and data are kept |
| `make check` | Network checks, including stopping each lighthouse in turn and trying the firewall |
| `make down` | Stop everything, keep keys and data |
| `make reset` | Erase only the demo's named volumes and generated files, then start again |
| `make test` | All Go tests with the race detector |
| `make web` | Rebuild the screens into `web/dist` (needs Node) |

## Synthetic fixtures

Everything is invented. [demo/data/story.yaml](demo/data/story.yaml) holds the demo's staff and patients: every name ends in "Exemple" (مثال), every national number starts with `000000` (which no real one does), and there is no phone number. A test checks it ([internal/demo/story_test.go](internal/demo/story_test.go)).

`make up` loads the story through the real API, as those invented people, each on their own department's node. Passwords are random and live only in the git-ignored `generated` folder. A rule of this project: never real patient data in code, tests, issues or AI tools.

## Enrol a hospital (peer enrolment)

A new hospital D needs two things: a Nebula certificate from its own authority, and a place in the signed list, which a majority of the hospitals must sign.

```mermaid
sequenceDiagram
    autonumber
    actor AA as A's administrator
    participant D as New hospital D
    participant Door as A's join door (port 7443)
    actor BC as Administrators of B and C
    participant L as Agreement (signed list)
    AA->>D: single-use invitation, 30 minutes, for the name "D" only
    D->>D: makes its own keys (private keys never leave D)
    D->>Door: guest certificate, then the request with public keys only
    Door->>Door: code checked first, used once, 16 KiB, 6 a minute
    Door-->>BC: the draft list: current list plus D
    BC->>BC: compare the fingerprint, read to each other by phone
    BC->>Door: approvals (a majority: 2 of 3, 3 of 4)
    Door->>L: propose the new list
    L-->>D: agreed by every hospital at one position
```

- Step by step, with every command: [docs/enrolment.md](docs/enrolment.md) and [docs/directory.md](docs/directory.md#admit-a-new-hospital-d).
- `demo/network/check_join.sh` proves the join end to end on the running demo, including that one approval is not enough.
- Once admitted, every hospital applies the new list by itself, with no restart. The newcomer catches up as an observer, which never slows agreement, and is then promoted to voter by a majority. With five voters, agreement survives the loss of two hospitals.
- Removing a hospital cuts it off everywhere within 30 seconds. An admitted hospital has the same rights as A, B and C, and still cannot open a file it was not granted.
- A partner laboratory, pharmacy or clinic is enrolled with a certificate of its sponsor. It never votes and never holds a file key: [docs/enrolment.md](docs/enrolment.md#a-partner-laboratory-pharmacy-or-clinic).

## Normal operation

| Who | Does | Where |
|---|---|---|
| Administrator (once) | Creates the first account on the gateway, then everyone else | `hospital staff init`, [docs/staff.md](docs/staff.md) |
| Admission, nurses, doctors | Register patients, send requests between departments, hand over stays | [docs/patients.md](docs/patients.md), [docs/requests.md](docs/requests.md), [docs/stays.md](docs/stays.md) |
| Laboratory, pharmacy, radiology, surgery | Receive requests, decide, give results | [docs/laboratory.md](docs/laboratory.md), [docs/pharmacy.md](docs/pharmacy.md), [docs/radiology.md](docs/radiology.md), [docs/surgery.md](docs/surgery.md) |
| A doctor | Shares a patient's file with another hospital | [docs/shared-file.md](docs/shared-file.md) |
| Any signed-in account | Sees which hospitals are reachable and what waits for them | `GET /api/network/status`, `hospital peers` |

Roles, lock after inactivity, slow-down after five wrong passwords and an audit line for every refusal: [docs/staff.md](docs/staff.md). Screens: [docs/screens.md](docs/screens.md).

## Transfer a patient

The doctor confirms a transfer, and confirming gives the receiving hospital access to the patient's file. The form is readable without scanning anything, and the blood group says "Check again before transfusion".

- **Network up:** the receiving hospital is told who is coming and why.
- **Network down:** the phone agreement is recorded: who, when and which number.
- **Every network down:** the printed form holds the signed entry. Another hospital scans it and sees "Signed by hospital A". A changed code or an unknown hospital is refused, anyone else learns nothing from it, and if two hospitals submit the same paper it exists once, even if the first hospital was destroyed after printing.
- **Courier:** an enrolled tablet or laptop carries signed bundles. A device with no certificate, a revoked one or too many bundles is refused, and a lost device reveals no patient content.

## When there is an outage

```sh
make stop-b       # hospital B disappears; A and C go on
make start-b      # B returns and catches up
make demo-core    # the whole story: message, stop B, send while it is down, restart, stop a lighthouse
```

Watch it live at <http://127.0.0.1:8081/side.html> ([docs/test-page.md](docs/test-page.md)). `make demo-core` ends with "everything passed" or names what failed, and writes a report with measured times.

```mermaid
sequenceDiagram
    autonumber
    participant A as Hospital A
    participant C as Hospital C
    participant B as Hospital B
    Note over B: network or site fails
    A->>A: A's own screens keep answering
    A->>A: messages for B wait in the outbox, shown as "Waiting"
    A->>C: A and C still agree (2 of 3 is a majority)
    A-->>A: B shown unreachable within 30 s
    Note over B: B returns
    B->>A: reachable again
    A->>B: outbox delivers, once each
    C->>B: B catches up on the agreed list
    Note over A,C: Never shown as agreed before it was
```

**Measured, one run of `make demo-core` on 12 December 2026** ([docs/core1-report.md](docs/core1-report.md)): A saw B unreachable in 3.5 s; A kept 5 messages for B as "Waiting" in 0.1 s; meanwhile A to C delivered in 1.0 s; B was reachable again 6.9 s after `make start-b`, and its recovery to all 5 delivered took 9.0 s; with lighthouse A down, C to B delivered in 0.6 s. A single run is evidence, not a benchmark.

**Targets we set, and what was measured** (spec.md section 9):

| Target | Value |
|---|---|
| Stopped hospital shown as unreachable | within 30 s: checked every 10 s, seen within about 15 s in the test |
| Message visible on the other hospital | within 5 s |
| Duplicates and lost messages after recovery | 0 |
| New leader after the leader stops | about 2 s in the tests, 6 to 10 s in the demo, containers included |
| Requests one hospital may make to another | 3600 an hour; a working hospital made at most 3 an hour in the demo |
| Raft connections one hospital may hold | 16 open at once, 600 new an hour |
| Entry content | at most 64 KB |

More failures, replayed on demand through the demo-only simulator ([docs/simulator.md](docs/simulator.md)):

```sh
go run ./cmd/simulator -config demo/simulator/simulator.yaml   # demo only: refuses to start without "demo: true"
make scenario name=hospital-outage                              # PASS, or FAIL naming the step that broke
make scenarios                                                  # all of them
go run ./cmd/scenario -name hospital-outage -report reports     # saves a resilience report, checked against the targets
```

Scenarios: [docs/scenarios.md](docs/scenarios.md). Report: [docs/resilience-report.md](docs/resilience-report.md). The report compares each figure with its target, and a figure that cannot be measured counts as **not met**, never as met.

## Recovery

| Situation | What happens, and where |
|---|---|
| A hospital returns after an outage | Its outbox delivers once and it catches up on the agreed list: [docs/agreement.md](docs/agreement.md) |
| A department machine lost its disk | Start again with the same key; it recovers its events from the gateway: [docs/demo-guide.md](docs/demo-guide.md#how-nodes-keep-in-step) |
| A hospital is cut off for long | Signed bundles carried by a device, a receipt removes the bundle: [docs/courier-outbox.md](docs/courier-outbox.md), [docs/courier.md](docs/courier.md) |
| A node must be rebuilt from nothing | Restore an encrypted backup to an empty folder (below) |
| The backup key is lost or its holder is gone | Any two of three holders rebuild it; one alone opens nothing: [docs/key-recovery.md](docs/key-recovery.md) |
| A hospital leaves or a key changes | A new signed list, majority-signed; old sealing keys are destroyed after use: [docs/key-rotation.md](docs/key-rotation.md) |

Not recoverable, and said out loud: work saved only on a destroyed machine and not yet copied; and if two hospitals lose their disks together, agreement stops until people decide.

## Backups and restores

```mermaid
flowchart LR
    LIVE["Running node<br/>databases"] -->|"SQLite snapshots,<br/>while it runs"| STAGE["Private staging"]
    STAGE -->|"encrypted with the<br/>public key (age)"| FILE["Backup file<br/>no private key inside"]
    FILE -->|"checked in isolation:<br/>a changed byte or wrong<br/>node is refused"| EMPTY["Empty data folder<br/>new life, new numbers"]
    KEY["Backup private key<br/>split in 3: B, C, sealed envelope<br/>any 2 rebuild it"] -.->|"opens"| FILE
```

```sh
hospital backup keygen -out backup.key        # once; move backup.key OFFLINE, there is no passphrase
hospital backup create -config /etc/hospital/config.yaml -recipient age1pq1… -out node.backup   # while the node runs
hospital backup restore -config /etc/hospital/config.yaml -identity /media/usb/backup.key -from node.backup   # empty folder only
```

A backup never contains a private key. A restore never writes over data, and the restored node starts a new life so it never reuses old numbers. Full procedure, with the demo version: [SETUP.md](SETUP.md#backup-and-restore). Each node is backed up separately.

## Basic troubleshooting

| You see | Do |
|---|---|
| `Cannot connect to the Docker daemon at .../podman.sock` | `systemctl --user start podman.socket` ([SETUP.md](SETUP.md#podman-compose-on-linux)) |
| A port is already used | Free ports 18080 to 18086, 18180, 18280, then `make up` ([SETUP.md](SETUP.md#a-port-is-already-used)) |
| After pulling a change to the demo, odd behaviour | `make down`, then `make up`; `make reset` to start from nothing |
| One gateway restarted alone and cannot be reached | Restart its Nebula container too; `make stop-b start-b` does both |
| A refused machine just times out | Expected: Nebula drops silently. Check the signed list and the machine's group |
| Seeding stopped midway | See [SETUP.md](SETUP.md#interrupted-seeding); on the invented demo, `make reset` |
| No internet on demo day | Run `make up` once while connected and keep the caches ([SETUP.md](SETUP.md#without-internet)) |
| A hospital says it cannot agree | A majority (2 of 3) must be reachable. `hospital peers -config <gateway.yaml>` shows who is |
| A node refuses its key file | The file is readable by others: `chmod 600` it. By design |

## Privacy and security audit

For every component the audit gives the information touched, who reaches it and why, the risks, the controls, how each was tested and the risk that remains, with the real status of each control.

- Audit, component by component: [docs/security-audit.md](docs/security-audit.md)
- Dated test results: [docs/audit-results.md](docs/audit-results.md), rerun with `./demo/audit/tests.sh`
- The eight attacks on the running hospitals: [docs/attacks-results.md](docs/attacks-results.md), rerun with `make attacks`
- Algerian law 25-11 and the crypto equipment order, mapped to controls: [docs/law-25-11.md](docs/law-25-11.md) (an engineering reading by students, not legal advice)

```mermaid
flowchart LR
    subgraph attacks["Eight attacks, each must fail"]
        direction TB
        a1["1 Read without permission"]
        a2["2 Pharmacy claims to be a hospital"]
        a3["3 One byte changed in a record"]
        a4["4 Same record sent twice"]
        a5["5 B's record given to D"]
        a6["6 Old list of hospitals replayed"]
        a7["7 Audit line edited"]
        a8["8 Wrong national number on a referral"]
    end
    a1 --> c1["Refused 403, logged in the audit"]
    a2 --> c2["Firewall and signed-list key refuse it"]
    a3 --> c3["Exact bytes checked: 4537 of 4537 tries refused"]
    a4 --> c4["Stored once, one position"]
    a5 --> c5["Cannot open: locked for other hospitals"]
    a6 --> c6["Version is not newer: refused"]
    a7 --> c7["Check names the changed line"]
    a8 --> c8["Held for a person, no file changed"]
```

Attack 8 is shown by a package test. Our program sends nothing to us: there is no remote telemetry.

## Tests and CI

`make test` runs every Go test with the race detector. The web screens have their own tests (`cd web && npm test`). On every pull request CI runs the Go tests, a secret scan (Gitleaks) and a dependency check; a green push to `main` redeploys the demo server.

## Repository map

| Path | Holds |
|---|---|
| `cmd/hospital` | The program: node, gateway, backup, recovery, courier, directory, join |
| `cmd/simulator`, `cmd/scenario` | Demo-only failure controller and scenario runner |
| `internal/` | `staff`, `access`, `audit`, `envelope`, `backup`, `recovery`, `courier`, `quarantine`, `store`, `network/{agree,directory,invite,join,peer,queue,shared,partner}` and more |
| `web/` | The screens (React, built into `web/dist`, embedded in the program) |
| `demo/` | The three-hospital demo, the invented story, attacks, audit and scenario files |
| `deploy/vps/` | The demo server's deployment |
| `docs/` | One page per feature, the audit and the results ([demo guide](docs/demo-guide.md)) |
| `SETUP.md`, `CONTRIBUTING.md` | Setup for a newcomer; how we work |

## Dependencies

Go modules (versions fixed in `go.mod`; a known-vulnerability scan runs in CI):

| Module | Used for | License |
|---|---|---|
| `filippo.io/age` | Encrypted backups | BSD |
| `github.com/hashicorp/raft`, `raft-boltdb/v2`, `go.etcd.io/bbolt` | Agreement between hospitals, its log | MPL 2.0, MPL 2.0, MIT |
| `github.com/veraison/go-cose` | Signing records (COSE) | MPL 2.0 |
| `github.com/fxamacker/cbor/v2` | Strict encoding of what is signed | MIT |
| `github.com/cedar-policy/cedar-go` | Access rules | Apache 2.0 |
| `github.com/corvus-ch/shamir` | Splitting the backup key in three | MPL 2.0 |
| `modernc.org/sqlite` | Each node's database, no C compiler needed | BSD |
| `golang.org/x/crypto` | Password hashing (Argon2id), key handling | BSD |
| `github.com/oklog/ulid/v2` | Sortable identifiers | Apache 2.0 |
| `github.com/hashicorp/go-hclog` | Logging for Raft | MIT |
| `go.yaml.in/yaml/v3` | Configuration | MIT |

Screens: React, React Router, TanStack Query, Vite, and the self-hosted fonts Schibsted Grotesk and Vazirmatn. Network and containers: [Nebula](https://github.com/slackhq/nebula) 1.12.0 (checked by checksum), Podman, distroless and Alpine images. The licenses above are read from the downloaded modules; check upstream before redistributing.

## Credits

- **Team (GitHub):** `walidozich`, `01amine`, `ahmedgourmat`, `yanixooo`.
- **AI tools used while building:** AI coding assistants helped write and review code and documents. They only ever saw our code and invented data, never patient data. A person read and ran what they produced.
- **Challenge:** DevFest Algiers 2026, Challenge 01, with its authors' specification.

## License

[Apache License 2.0](LICENSE). Copyright 2026 the Devfest-alger team. Dependencies keep their own licenses (table above).
