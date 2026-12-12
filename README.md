# Resilient Hospital (Wasl / وصل)

DevFest Algiers 2026, Challenge 01. A hospital system whose departments keep working when the network fails, and whose hospitals share a patient's file without any central server.

- **Solution document (4 pages):** link to be added here before submission.
- **Video (3 to 5 minutes):** link to be added here before submission.
- **The brief we answer:** [hospital-specifications](https://github.com/Devfest-alger/hospital-specifications)
- **Privacy and security audit:** [docs/security-audit.md](docs/security-audit.md)
- **Live demo (invented data only):** [A](https://a.hospital.158-220-96-3.sslip.io), [B](https://b.hospital.158-220-96-3.sslip.io), [C](https://c.hospital.158-220-96-3.sslip.io). Sign-in accounts are invented and kept on the demo server; ask the team.

## What is built, and what is not

| | State |
|---|---|
| One hospital: a node per department (admission, maternity, laboratory, pharmacy, radiology, surgery), each with its own database, working with the others off | Built, tested |
| Staff accounts, roles, deny by default, audited reads | Built, tested |
| Three hospitals on one Nebula network, with mutual TLS between them | Built, tested, checked by `make check` |
| One agreed list of entries across hospitals (Raft), sealed per record | Built, tested |
| Outbox, courier bundles carried by a device, partner laboratories, FHIR export | Built, tested |
| Backup, restore, and recovery of a lost key by two of three holders | Built, tested |
| Screens for the main work lists | Built, see [docs/screens.md](docs/screens.md) |
| Eight attacks on the running hospitals, each stopped | Built: `make attacks`, results in [docs/attacks-results.md](docs/attacks-results.md) |
| Demo on a public server, redeployed after each merge to `main` | Deployed: see the links above |
| Emergency access to a patient's summary | Written and tested as a library, **not yet called by the running program** |
| Disk encryption of a hospital's machines | **Not enforced by our program**: an installation requirement |
| Real patients, a real hospital, a pilot | **None.** Invented data only, everywhere |

Most tests run inside one process or against a simulator. The three-hospital demo runs on Podman (and on the demo server).

## The problem

When a hospital's network or a neighbouring hospital goes down, work stops: a request from the maternity to the laboratory is lost, a transferred patient arrives without a file, nobody knows whether a message arrived. Central systems fail all at once and put every record in one place.

We keep each department's work **local**, so it never waits for another machine. Hospitals exchange only sealed, signed entries, agree on their order by consensus, and keep a patient's shared file readable only by the hospitals it was sealed for.

## Architecture

```mermaid
flowchart TB
    subgraph A["Hospital A"]
        direction TB
        AD["Department nodes<br/>own SQLite, own accounts"] <-->|"mutual TLS,<br/>numbered feeds"| AG["Gateway<br/>keys, audit, outbox"]
    end
    subgraph B["Hospital B"]
        BG["Gateway + nodes"]
    end
    subgraph C["Hospital C"]
        CG["Gateway + nodes"]
    end
    AG <-->|"Nebula mesh<br/>one authority per hospital<br/>port 8443, TLS 1.3"| BG
    BG <--> CG
    AG <--> CG
    DIR["Signed list of hospitals<br/>majority signs"] -.->|"who is a hospital,<br/>with which keys"| AG
    DIR -.-> BG
    DIR -.-> CG
    RAFT["Raft agreement<br/>one ordered list of sealed entries"] --- AG
    RAFT --- BG
    RAFT --- CG
    P["Partner laboratory or pharmacy<br/>never votes, never holds a file key"] -->|"signed results wait<br/>for a person"| AG
    COUR["Courier device<br/>signed bundles, paper code"] -.->|"when the network is dead"| BG
```

How the pieces fit:

- **Inside a hospital:** each department node keeps its own database and works alone. Nodes copy each other's events by number, and the gateway keeps a copy of everything, so a node that lost its disk recovers from it. See [docs/demo-guide.md](docs/demo-guide.md#how-nodes-keep-in-step).
- **Between hospitals:** Nebula gives the network, with one authority per hospital. On top, the peer port accepts only keys in the **signed list**, which a majority of hospitals must sign. The address a caller claims identifies nobody. See [docs/nebula.md](docs/nebula.md), [docs/directory.md](docs/directory.md).
- **The shared patient file:** every record is signed (COSE), padded, and locked (HPKE) with its own key for each receiving hospital, then added to the one list the hospitals agree on with Raft. A hospital without access holds the record but cannot open it. See [docs/agreement.md](docs/agreement.md), [docs/shared-file.md](docs/shared-file.md).
- **When a hospital is unreachable:** messages wait in an outbox and arrive exactly once. If it stays cut off, signed bundles can be carried by a device. See [docs/messages.md](docs/messages.md), [docs/courier-outbox.md](docs/courier-outbox.md).

```mermaid
sequenceDiagram
    participant D as Doctor at A
    participant A as A's gateway
    participant R as Raft (A, B, C)
    participant B as B's gateway
    D->>A: share the file with B
    A->>A: sign, lock for B, write the audit line first
    A->>R: propose the sealed entry
    R-->>A: agreed at position N, on a majority
    R-->>B: same entry, same position
    B->>B: check the exact bytes, open with its own key
    Note over A,B: Told "agreed" only after it is saved on a majority
```

Trade-offs, plainly: agreement needs a majority, so a hospital cut off alone cannot add to the shared file until it reconnects (its local work continues); headers show who writes to which file and when; the list of hospitals needs a majority to change.

## Prerequisites

| For | You need |
|---|---|
| Running the demo | Podman with `podman compose`, `bash`, `curl`, `/dev/net/tun`. `make` is optional |
| Building and testing | Go, the version in `go.mod` (1.27.5) |
| Rebuilding the screens (rarely) | Node 20.19 or later. The built screens are committed, so you do not need it to run |

Linux is the tested platform. Windows 11 with Podman 6.2.1 was tried; macOS is not verified for `make up`. See [SETUP.md](SETUP.md) for each system.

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

The signed-in accounts and their random passwords are written to `demo/network/generated/accounts-A.txt` (and B, C). That folder is git-ignored and never committed. Trust each hospital's own authority file listed in [SETUP.md](SETUP.md).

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
flowchart LR
    I["A's administrator<br/>makes a single-use invitation<br/>30 minutes"] --> G["D gets a guest certificate<br/>reaches the join door only"]
    G --> Q["D asks to join<br/>with public keys only"]
    Q --> V["Each hospital's administrator<br/>compares the fingerprint by phone"]
    V --> S["Majority signs<br/>(2 of 3, 3 of 4)"]
    S --> L["New signed list agreed<br/>by every hospital at one position"]
```

- Step by step, with every command: [docs/enrolment.md](docs/enrolment.md) and [docs/directory.md](docs/directory.md#admit-a-new-hospital-d).
- `make up` proves the join end to end: `demo/network/check_join.sh`.
- A partner laboratory, pharmacy or clinic is enrolled the same way but never votes and never holds a file key: [docs/enrolment.md](docs/enrolment.md#a-partner-laboratory-pharmacy-or-clinic).

## Normal operation

| Who | Does | Where |
|---|---|---|
| Administrator (once) | Creates the first account on the gateway, then everyone else | `hospital staff init`, [docs/staff.md](docs/staff.md) |
| Admission, nurses, doctors | Register patients, send requests between departments, hand over stays | [docs/patients.md](docs/patients.md), [docs/requests.md](docs/requests.md), [docs/stays.md](docs/stays.md) |
| Laboratory, pharmacy, radiology, surgery | Receive requests, decide, give results | [docs/laboratory.md](docs/laboratory.md), [docs/pharmacy.md](docs/pharmacy.md), [docs/radiology.md](docs/radiology.md), [docs/surgery.md](docs/surgery.md) |
| A doctor | Shares a patient's file with another hospital | [docs/shared-file.md](docs/shared-file.md) |
| Any signed-in account | Sees which hospitals are reachable and what waits for them | `GET /api/network/status`, `hospital peers` |

Roles, lock after inactivity, slow-down after five wrong passwords and an audit line for every refusal: [docs/staff.md](docs/staff.md). Screens: [docs/screens.md](docs/screens.md).

## When there is an outage

```sh
make stop-b       # hospital B disappears; A and C go on
make start-b      # B returns and catches up
make demo-core    # the whole story: message, stop B, send while it is down, restart, stop a lighthouse
```

Watch it live at <http://127.0.0.1:8081/side.html> ([docs/test-page.md](docs/test-page.md)). `make demo-core` ends with "everything passed" or names what failed, and writes a report with measured times ([docs/core1-report.md](docs/core1-report.md) is one run).

```mermaid
sequenceDiagram
    participant A as Hospital A
    participant B as Hospital B (cut off)
    participant C as Hospital C
    Note over B: network or site fails
    A->>A: local work continues, message waits in the outbox
    A->>C: A and C still agree (majority of 3)
    Note over A,B: A shows "waiting for B", never "agreed" before it is
    B-->>A: B returns
    A->>B: outbox delivers, once
    C->>B: B catches up on the agreed list
```

More failures, replayed on demand through the demo-only simulator ([docs/simulator.md](docs/simulator.md)):

```sh
go run ./cmd/simulator -config demo/simulator/simulator.yaml   # demo only: refuses to start without "demo: true"
make scenario name=hospital-outage                              # PASS, or FAIL naming the step that broke
make scenarios                                                  # all of them
go run ./cmd/scenario -name hospital-outage -report reports     # saves a resilience report, checked against the targets
```

Scenarios: [docs/scenarios.md](docs/scenarios.md). Report: [docs/resilience-report.md](docs/resilience-report.md). Two scenarios need simulator actions not built yet and are marked blocked there.

## Recovery

| Situation | What happens, and where |
|---|---|
| A hospital returns after an outage | Its outbox delivers once and it catches up on the agreed list: [docs/agreement.md](docs/agreement.md) |
| A department machine lost its disk | Start again with the same key; it recovers its events from the gateway: [docs/demo-guide.md](docs/demo-guide.md#how-nodes-keep-in-step) |
| A hospital is cut off for long | Signed bundles carried by a device, receipt removes the bundle: [docs/courier-outbox.md](docs/courier-outbox.md), [docs/courier.md](docs/courier.md) |
| A node must be rebuilt from nothing | Restore an encrypted backup to an empty folder (below) |
| The backup key is lost or its holder is gone | Any two of three holders rebuild it; one alone opens nothing: [docs/key-recovery.md](docs/key-recovery.md) |
| A hospital leaves or a key changes | A new signed list, majority-signed; old sealing keys are destroyed after use: [docs/key-rotation.md](docs/key-rotation.md) |

## Backups and restores

```sh
hospital backup keygen -out backup.key        # once; move backup.key OFFLINE, there is no passphrase
hospital backup create -config /etc/hospital/config.yaml -recipient age1pq1… -out node.backup   # while the node runs
hospital backup restore -config /etc/hospital/config.yaml -identity /media/usb/backup.key -from node.backup   # empty folder only
```

A backup never contains a private key. Tampered, forged or wrong-key archives are refused, and a restore never writes over data. The restored node starts a new life, so it never reuses old numbers. Full procedure, with the demo version: [SETUP.md](SETUP.md#backup-and-restore). Each node is backed up separately. Actions saved only on a lost machine since its last backup and not yet copied to another node are lost; inside a hospital that is usually a matter of seconds.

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

For every component the audit gives the information touched, who reaches it and why, the risks, the controls, how each was tested and the risk that remains. Each control is marked **built**, **library** (written, not called by the running program) or **not built**.

- Audit, component by component: [docs/security-audit.md](docs/security-audit.md)
- Dated test results: [docs/audit-results.md](docs/audit-results.md), rerun with `./demo/audit/tests.sh`
- The eight attacks on the running hospitals: [docs/attacks-results.md](docs/attacks-results.md), rerun with `make attacks`
- Algerian law 25-11 and the crypto equipment order, mapped to controls: [docs/law-25-11.md](docs/law-25-11.md) (an engineering reading by students, not legal advice)

The attacks include a hospital reading without permission, a pharmacy claiming to be a hospital, one changed byte, a replayed record, a record given to the wrong hospital, an old list replayed, and an edited audit line. Each is stopped, and each refusal is logged. Our program sends nothing to us: there is no remote telemetry.

## Tests and CI

`make test` runs every Go test with the race detector. The web screens have their own tests (`cd web && npm test`). On every pull request CI runs the Go tests, a secret scan (Gitleaks) and a dependency check; a release to `main` deploys the demo.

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

Go modules (versions fixed in `go.mod`; known-vulnerability scan in CI):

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
- **AI tools used while building:** Claude Code (Anthropic) and Codex (OpenAI) helped write and review code and documents. They only ever saw our code and invented data, never patient data. A person read and ran what they produced.
- **Challenge:** DevFest Algiers 2026, Challenge 01, with its authors' specification.

## License

Not chosen yet: the team still has to decide. Until a `LICENSE` file is added, all rights are reserved by the authors.
