# Set up and run

## You need

| For | Tools |
|---|---|
| Running the demos | Podman, `podman compose`, `bash`, `curl`, `/dev/net/tun`. `make` is optional |
| Building and testing outside containers | Go, the version in `go.mod` |

The first run downloads the base images and Nebula 1.12.0, so do it once with
internet. No `.env` file, database server or external account is needed.

### `podman compose` on Linux

`podman compose` may hand over to Docker's compose plugin. If it says
`Cannot connect to the Docker daemon at .../podman.sock`, start Podman's socket:

```sh
systemctl --user start podman.socket     # "enable --now" to keep it after a reboot
```

### macOS

Run `podman machine init` and `podman machine start` once. Not tried yet for
`make up`.

### Windows

Run `podman machine init` and `podman machine start` once, then run the
commands from Git Bash. `make` is not needed: `./demo/up.sh` is the same as
`make up`. Tried on Windows 11 with Podman 6.2.1.

## Run the three hospitals: one command

```sh
./demo/up.sh        # or: make up
```

It builds the program, starts hospital A (one node per department and a
gateway), B and C, checks that they reach each other over Nebula, and loads the
invented story of `demo/data/story.yaml` into each hospital, as its invented
people, through the API. The accounts and their random passwords are in
`demo/network/generated/accounts-A.txt` (B, C): a git-ignored folder, never
committed.

| Hospital | Screens | Trust this authority |
|---|---|---|
| A | <https://127.0.0.1:18080> (departments 18081 to 18086) | `demo/hospital-a/generated/ca.pem` |
| B | <https://127.0.0.1:18180> | `demo/network/generated/ca-b.pem` |
| C | <https://127.0.0.1:18280> | `demo/network/generated/ca-c.pem` |

| Command | Does |
|---|---|
| `./demo/up.sh`, `make up` | Starts everything. Safe to run again: keys and data are kept, and the story is loaded once |
| `make down` | Stops everything, keeps keys and data |
| `./demo/reset.sh`, `make reset` | Deletes only the twelve named demo volumes and generated files, then starts again from nothing |

Hospital A alone, without Nebula: see the README.

## Test

```sh
make test                    # Go tests
make check                   # the running three hospitals
./scripts/enrol_test.sh      # certificates and who may join
./demo/network/check_test.sh # one demo check, with a fake podman
```

Keys made by the demo are throwaway. For real keys see
[docs/enrolment.md](docs/enrolment.md).

## Without internet

The first `./demo/up.sh` downloads the following. Later runs may rebuild images or download missing dependencies:

| What | From | Used for |
|---|---|---|
| `docker.io/library/golang:1.27.5-alpine` | Docker Hub | building the program |
| `gcr.io/distroless/static-debian13:nonroot` | Google | the program's image |
| `docker.io/library/alpine:3.22` and the `nftables` package | Docker Hub, Alpine | the Nebula image |
| Nebula 1.12.0 for Linux | GitHub releases, checked by checksum | the Nebula image |
| The Go modules of `go.mod` | the Go module proxy | building the program |

For an offline demo, run the complete startup on that computer while connected.
Keep Podman's image cache, build cache, Go module cache and generated files.
Copying only the final images to a clean machine has not been verified.
For the program alone, run `go mod download` while connected before building.

## A port is already used

The demo expects ports 18080 to 18086 (A), 18180 (B) and 18280 (C).
Free those host ports before startup. Changing a compose mapping also requires
updating the matching checks in `demo/network/check.sh`.

## Interrupted seeding

The gateway saves synthetic account credentials and confirmed story steps in
`demo-state.json`, mode 0600, inside its data volume. Completed steps are
skipped on a retry, and completed credentials can be printed again. The backup
excludes this file.

If a process stops while a write is pending, its outcome may be unknown.
Seeding refuses to replay that write. After confirming that this is only the
synthetic demo, run `make reset`. A stale `demo-state.json.lock` after a
crash also requires reset. Never run seeding on a hospital with real data.

## A real hospital, without containers

One program file and one configuration file per machine. No database server,
no runtime to install.

1. **Build** on any computer with Go: `make build`, or for another system
   `GOOS=windows GOARCH=amd64 go build -o hospital.exe ./cmd/hospital`.
   Copy the one file to each machine.
2. **Configure** each machine with a file like
   [configs/example.yaml](configs/example.yaml): the hospital, the departments
   it runs, `gateway: true` on exactly one machine, the data folder.
3. **Identity of each node**, when a hospital has several:
   `hospital keygen -dir <data folder>` prints the fingerprint to write in the
   other nodes' `siblings`.
4. **HTTPS for the screens**: [docs/lan-https.md](docs/lan-https.md).
5. **The first administrator**, on the gateway: [docs/staff.md](docs/staff.md).
6. **Joining other hospitals**: [docs/enrolment.md](docs/enrolment.md) and
   [docs/directory.md](docs/directory.md).
7. **Run it as a service**, so it starts with the machine. On Linux, with
   systemd:

   ```ini
   # /etc/systemd/system/hospital.service
   [Unit]
   Description=Resilient hospital node
   After=network-online.target

   [Service]
   User=hospital
   ExecStart=/usr/local/bin/hospital -config /etc/hospital/config.yaml
   Restart=always
   NoNewPrivileges=true
   ProtectSystem=strict
   ReadWritePaths=/var/lib/hospital

   [Install]
   WantedBy=multi-user.target
   ```

   On Windows, a scheduled task "at startup" running
   `hospital.exe -config C:\hospital\config.yaml` does the same.

## Backup and restore

A backup is one encrypted file of a node's data: every database, copied while
the node works, and its public files. **It never holds a private key.**

```mermaid
flowchart LR
    Live[Running node databases] -->|SQLite snapshots| Stage[Private staging]
    Stage -->|age public key| Encrypted[Encrypted backup]
    Encrypted -->|offline private key| Checked[Staged integrity and identity checks]
    Checked -->|publish without replacing files| Empty[Empty restored data folder]
```

### Once: the backup key

```sh
hospital backup keygen -out backup.key     # prints the public key, age1pq1…
```

- `backup.key` is the **private** key. Copy it to a USB stick or another
  offline device, keep that in a safe, and delete it from the computer. Only
  it opens the backups. There is no passphrase.
- The public key goes on the machines that make backups. It cannot open them.

The hospital's other private keys (`node.key`, `hospital.key`, the screens'
`server-key.pem`, Nebula's `host.key`) are not in any backup either. Keep a
sealed copy of each on the same offline device. A backup lists their names,
so a restore says which ones to put back.

### Make a backup, while the node runs

```sh
hospital backup create -config /etc/hospital/config.yaml \
  -recipient age1pq1… -out /backups/A-maternity-2026-12-11.backup
```

In the demo, hospital B while it runs, then the file copied off its machine:

```sh
podman exec hospitals-b-gateway /hospital backup create -config /etc/hospital/config.yaml \
  -recipient age1pq1… -out /tmp/b.backup
podman cp hospitals-b-gateway:/tmp/b.backup .
```

Copy the file off the machine. It is useless without the private key.

### Restore on an empty machine

```sh
hospital backup restore -config /etc/hospital/config.yaml \
  -identity /media/usb/backup.key -from A-maternity-2026-12-11.backup
```

- The data folder must be empty: a restore never writes over data.
- Every file and the node identity are checked in an isolated staging folder before publication. A changed byte, another
  key or another node's backup is refused.
- The node starts a **new life**: what it wrote after the backup is already
  with its siblings and the gateway, so it never reuses those numbers. A
  department then recovers those events from the gateway by itself.
- The audit chain is checked, and the numbers of patients, requests and stays
  are shown.
- Then put back the private keys it names, from the offline copy, and start
  the node.

In the demo, B restored on a new, empty volume:

```sh
podman volume create hospital-b-restored
podman run --rm -v hospital-b-restored:/var/lib/hospital \
  -v ./demo/network/generated/b.yaml:/etc/hospital/config.yaml:ro -v /media/usb:/usb:ro \
  localhost/resilient-hospital:dev backup restore -config /etc/hospital/config.yaml \
  -identity /usb/backup.key -from /usb/b.backup
```

Actions saved only on a lost machine after its last backup, and not yet copied
to another node, are lost. Inside a hospital, nodes copy each other within
seconds, so the gateway's copy (#27) usually holds them.

## Minimum equipment

Measured, not guessed, on 2026-12-11: the demo running with its story loaded,
idle, on a laptop with an AMD Ryzen 7 PRO 3700U and 14 GB of memory, Windows 11,
Podman 6.2.1 with a virtual machine of 4 processors and 2 GB.

| One machine running | Memory | Processor, idle | Data with the story |
|---|---|---|---|
| A department node (hospital A) | 13 to 16 MB | about 4% of one core | 4.2 MB |
| A gateway with every department (hospitals B, C) | 24 MB | under 1% | 0.8 MB |
| Nebula, on a gateway | 5 to 6 MB | under 1% | |

- The program is one file of about 14 MB; its container image is 18 MB.
- A department node's processor time is mostly asking its six siblings for
  news every second, over TLS. It does not grow with the number of patients.
- Its 4.2 MB are mostly SQLite's write-ahead log, which SQLite keeps at about
  4 MB and empties into the database by itself.

So the program itself needs very little: any 64-bit PC that runs Windows 10,
Linux or macOS today is enough for a node. What decides the real minimum is
the browser showing the screens, and, for the demo only, Podman's virtual
machine on Windows and macOS (2 GB of memory given to it). Not yet measured:
a long day of real use, and printing.

## Partner laboratory relay

A gateway with a checked signed directory and running agreement exposes the
staff relay described in [partners and FHIR](docs/partners-fhir.md), with its
[HTTP contract](docs/partners-fhir.openapi.yaml). It adds `partner-held.db` in
the existing private data directory, using the existing quarantine schema.
No new dependency, environment variable or node store migration is required.
Partners carry signed result files through authorized staff; they receive no
staff credentials or peer connection. Back up `partner-held.db` separately:
the current backup selector does not include that waiting database.
