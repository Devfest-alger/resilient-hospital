# Resilient Hospital

DevFest Algiers 2026, Challenge 01. A hospital system that keeps working when the network fails, and lets hospitals share patient records without a central server.

**Status:** program skeleton. No hospital features yet.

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

## Signed list of hospitals

Who takes part, with which keys, valid with two of the three founders' signatures: [docs/directory.md](docs/directory.md).

## Milestones

1. **Core 1: hospitals talk over Nebula.** Three hospitals exchange a message and recover from an outage.
2. **Core 2: secure exchange.** Records are sealed, access is checked, attacks fail.
3. **Hardening.** Key recovery and rotation, quotas, mutual TLS inside Nebula.
