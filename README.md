# Resilient Hospital

DevFest Algiers 2026, Challenge 01. A hospital system that keeps working when the network fails, and lets hospitals share patient records without a central server.

**Status:** nodes keep their own database and stay in step through numbered feeds. No hospital screens yet.

- What we build: [hospital-specifications](https://github.com/Devfest-alger/hospital-specifications)
- How we work: [CONTRIBUTING.md](CONTRIBUTING.md)
- Plan: the milestones and issues of this repository

## Run

Needs the Go version in `go.mod`.

```sh
make build && make test
./bin/hospital -config configs/example.yaml
curl http://127.0.0.1:8080/healthz
```

### Hospital A: one node per department

Needs Podman with `podman compose`. Each department runs its own node, with its
own SQLite database, and keeps working when the others stop.

```sh
cd demo/hospital-a
./setup.sh              # builds the image, makes the keys and certificates, writes the configurations
podman compose up -d
curl --cacert generated/ca.pem https://127.0.0.1:18082/api/departments/status   # the maternity's banner data

podman compose stop a-gateway a-pharmacy             # maternity keeps working,
curl --cacert generated/ca.pem https://127.0.0.1:18082/api/departments/status   # and says since when they are unreachable
podman compose start a-gateway a-pharmacy
```

### Three hospitals on one Nebula network

Needs Podman with `podman compose`, `make`, `bash` and `curl`: see
[SETUP.md](SETUP.md).

```sh
make reset     # erase only demo data and keys, then start again
make up        # builds, makes throwaway keys, starts A, B and C, checks them
make stop-b    # hospital B disappears; A and C go on
make start-b
make check     # also stops each lighthouse in turn, and tries the firewall
make down      # keeps keys and data
```

```mermaid
flowchart LR
    subgraph A["Hospital A"]
        AD[6 department nodes] <--> AG[gateway] --- AN["Nebula 10.42.1.1<br/>lighthouse"]
    end
    subgraph B["Hospital B"]
        BG[one node] --- BN["Nebula 10.42.2.1<br/>lighthouse"]
    end
    subgraph C["Hospital C"]
        CG[one node] --- CN["Nebula 10.42.3.1"]
    end
    AN <--> BN
    BN <--> CN
    AN <--> CN
```

Screens, from this computer only: A <https://127.0.0.1:18080>, B on port 18180,
C on 18280. After pulling a change to the demo, run `make down` before `make up`.

The three Nebula containers share one pretend internet. Each closes everything
there except Nebula's UDP port 4242, as a hospital's firewall would
(`demo/network/perimeter.sh`). If a gateway is restarted on its own, restart its
Nebula container too, or the rule is missing: `make stop-b start-b` does both.

Over Nebula, deny by default:

| From | May reach |
|---|---|
| A hospital | TCP 8443, and ping |
| A pharmacy, laboratory or clinic | Nothing yet |
| Anyone else | Nothing: no tunnel |

Nebula drops silently, so a refused member sees a timeout.

### How hospitals talk

HTTPS inside Nebula, TLS 1.3, port 8443, on the hospital's Nebula address only.
Each side proves it holds the signing key that the signed list gives that
hospital. The address and the name a caller gives identify nobody.

```mermaid
sequenceDiagram
    participant A as A's gateway
    participant B as B's gateway
    A->>B: connect, with a certificate holding A's key
    B->>B: is this key a hospital's in the list?
    B-->>A: certificate holding B's key
    A->>A: is this the key the list gives B?
    A->>B: GET /peer/hello (claims "A")
    B->>B: does the claim match the key?
    B-->>A: {"name":"B","version":1}
```

```sh
podman exec hospitals-a-gateway /hospital peer hello -config /etc/hospital/config.yaml -to B
```

The hospitals agree on one list of entries over this port:
see [docs/agreement.md](docs/agreement.md).
A patient's shared file is built on it, sealed so only the hospitals with
access read it: see [docs/shared-file.md](docs/shared-file.md). Check it on the
demo with `./demo/network/check_shared.sh`.

To watch the three hospitals talk, and cut one with a switch, open the test
page at http://127.0.0.1:8081/side.html after `make up`:
see [docs/test-page.md](docs/test-page.md).

### Core 1 demo

One command plays the whole Core 1 story: start, exchange a message, stop B,
send while it is down, restart B, then stop a lighthouse. It needs Podman,
bash and curl, like `make up`:

```sh
make demo-core
```

Follow it live at http://127.0.0.1:8081/side.html. It ends with "everything
passed" or names what failed, and writes a report with measured times to
`demo/network/generated/core1-report.md`. A report of one run:
[docs/core1-report.md](docs/core1-report.md).

### Core 2 demo: eight attacks fail

```sh
make attacks
```

On the running hospitals, it plays eight attacks, from a hospital reading
without permission to an edited audit line, and each must be stopped. It
needs Go as well. Results: [docs/attacks-results.md](docs/attacks-results.md).

The privacy and security audit, component by component, is
[docs/security-audit.md](docs/security-audit.md); `./demo/audit/tests.sh`
reruns its tests and dates the results in
[docs/audit-results.md](docs/audit-results.md).

A message to a hospital that is down waits in the outbox, then arrives exactly
once: see [docs/messages.md](docs/messages.md).

`hospital audit check -config <file>` also compares the audit with the last
checkpoint the three hospitals agreed on, and `hospital audit checkpoint` agrees
on a new one: see [docs/audit-checkpoints.md](docs/audit-checkpoints.md).

Courier outbox (#112): messages for a hospital that stays cut off are copied into signed bundles that a device carries (`hospital courier export/receive/confirm`). The destination's signed receipt removes the bundle: see [docs/courier-outbox.md](docs/courier-outbox.md).

Partner laboratories: a hospital grants a listed partner one laboratory request. The partner's signed result waits until a person accepts it, then is shared under the hospital's signature. Partners never vote or hold a file key. `GET /api/shared/{patient}/fhir` exports a FHIR R4 Bundle with a Provenance per entry (see [docs/partners-fhir.md](docs/partners-fhir.md)).

`go run ./cmd/simulator -config demo/simulator/simulator.yaml` starts a demo-only controller on 127.0.0.1:18900 that stops, cuts, delays or deletes demo hospitals through Podman and streams what happens (see [docs/simulator.md](docs/simulator.md)). It refuses to start without `demo: true`.

`make scenario name=hospital-outage` (or `go run ./cmd/scenario -all`) replays a demo failure through the running simulator and prints PASS, or FAIL naming the step that broke (see [docs/scenarios.md](docs/scenarios.md)).

`go run ./cmd/scenario -name hospital-outage -report reports` saves the run's resilience report (`reports/hospital-outage.md` and `.json`), compared with the targets of spec.md section 9 (see [docs/resilience-report.md](docs/resilience-report.md)).

Key recovery (#19): a hospital's backup key is split in three (B, C and a sealed envelope). Any two rebuild it and one opens nothing: see [docs/key-recovery.md](docs/key-recovery.md).

A courier bundle is a set of sealed entries signed by the sending hospital, which
a device can carry without reading or changing it. On arrival it is checked and
held for a person: see [docs/courier.md](docs/courier.md).

`hospital peers -config <gateway.yaml>` and `GET /api/network/status` show each
other hospital as reachable or last seen, with the messages waiting for it. The
gateway checks every 10 seconds, and the route needs a signed-in account.

How much one hospital may ask of another, the size of a message and how a received
note is shown: see [docs/limits.md](docs/limits.md).

The configuration's `network` file, on a gateway:

```yaml
key: /var/lib/hospital/hospital.key     # from "hospital directory keygen"
departments_listen: 10.89.45.250:8443   # only when departments are other machines
```

The list is read again before every decision, so importing a new one takes
effect at once: a removed hospital is cut off, and a list that cannot be read
refuses everyone.

**Stealing one hospital's Nebula authority is not enough (#22).** It lets a
thief admit a machine to Nebula, but that machine still needs a key from the
signed list to be heard. `make up` proves it on the running demo: a program
on B's machine, with B's real Nebula certificate, calls A with a new key while
claiming to be B, and A refuses it (`remote error: tls: bad certificate`, and
"the key belongs to no hospital in the signed list" in A's log). B's own
program, from the same machine, gets in. The attacker is
[`demo/network/stranger`](demo/network/stranger/main.go).

### How nodes keep in step

- Each node saves its own actions as numbered events in its database, in the
  same transaction as the change they cause.
- Its siblings read them with `GET /feed?after=N` on port 8443, every second,
  and save what is addressed to them. A node that was away asks for what came
  after the last number it saved, so nothing is lost or repeated.
- Nodes know each other by pinned keys, with mutual TLS. Make a node's key and
  print its fingerprint with `hospital keygen -dir <data folder>`, then put the
  fingerprint in the other nodes' `siblings`.
- The gateway keeps a copy of every event. A department machine that lost its
  disk starts again with the same key and recovers its events from the gateway.

Encrypted online backups and restore to an empty data folder are described in
[SETUP.md](SETUP.md#backup-and-restore). Each node is backed up separately.
A restored node gets a new feed identity before it resumes replication.

## Patients

Register, search, provisional patients and duplicates: [docs/patients.md](docs/patients.md).

Requests between departments, with work lists and "Not received. Call them.": [docs/requests.md](docs/requests.md).

Stays, beds, handover and discharge: [docs/stays.md](docs/stays.md).

Urgent arrival, emergency cupboard and birth: [docs/care.md](docs/care.md).

Laboratory: specimens, and results verified by a second person: [docs/laboratory.md](docs/laboratory.md).

Pharmacy: dispensing and refilling cupboards: [docs/pharmacy.md](docs/pharmacy.md).

Radiology: rooms, reports and the key image: [docs/radiology.md](docs/radiology.md).

Surgery: operating rooms, readiness and handover after the operation: [docs/surgery.md](docs/surgery.md).

## Signed list of hospitals

Who takes part, with which keys, valid with two of the three founders' signatures: [docs/directory.md](docs/directory.md).

A new sealing key every week, and old ones destroyed once no waiting message needs them: [docs/key-rotation.md](docs/key-rotation.md).

Every record filled to 4, 16 or 64 KB, so its size tells a watcher little: [docs/message-size.md](docs/message-size.md).

## Joining the network

```mermaid
flowchart LR
    CA["Each hospital's own<br/>Nebula authority"] -->|signs its machines<br/>and its partners| M[Member machine]
    L["Signed list<br/>2 of 3 founders"] -->|trusted authorities| N["Nebula<br/>may it connect?"]
    L -->|keys| T["Mutual TLS inside Nebula (#7)<br/>who is it?"]
    M --> N --> T
```

How to enrol a hospital or a partner: [docs/enrolment.md](docs/enrolment.md).

## Milestones

1. **Core 1: hospitals talk over Nebula.** Three hospitals exchange a message and recover from an outage.
2. **Core 2: secure exchange.** Records are sealed, access is checked, attacks fail.
3. **Hardening.** Key recovery and rotation, quotas.
