# Simulation controller (#120)

Synthetic demo data only. This API controls local Podman containers and can
permanently remove a demo hospital's containers and named data volumes.
It does not change clinical permissions or agreement rules. Its screen is the
Live tab of `story/` (#121), served beside the API: see "The screen" below.

```mermaid
flowchart LR
    Config[demo compose files] --> Topology[Validated topology]
    Local[Local operator HTTP client] --> Guard[Loopback Host Origin size checks]
    Guard --> Controller[Action controller]
    Topology --> Controller
    Controller --> Podman[Podman argument arrays]
    Controller --> Log[Timestamped JSONL action log]
    Podman --> Nodes[Real hospital nodes]
    Nodes --> Watcher[CLI status logs and HTTPS department status]
    Watcher --> SSE[Bounded SSE hub]
    SSE --> Local
```

Start after the existing demo setup has prepared its containers, generated
configuration and HTTPS authorities:

```sh
go run ./cmd/simulator -config demo/simulator/simulator.yaml
curl http://127.0.0.1:18900/api/setup
curl -N http://127.0.0.1:18900/api/events
```

The simulator refuses missing or false `demo: true`, unknown YAML fields,
non-loopback screen URLs and any listen address except `127.0.0.1:port`.
Paths are relative to the configuration file. The sample uses both demo
compose files, in their normal overlay order. Hospitals, departments, container
names, images, configuration paths and volumes come from those files.
No patient names or record contents are needed by the simulator.

The API accepts local clients only. `Host` must be `127.0.0.1:port` or
`localhost:port`; when present, `Origin` must exactly match `http://` plus that
Host. Cross-site Fetch Metadata and non-JSON POST bodies are refused. A POST
without a body is allowed. Request bodies are limited to 4096 bytes, including
chunked bodies. Eight SSE clients can connect; each has 128 buffered events.
New clients receive the latest bounded state snapshot, then live changes.
Slow clients may lose events. SSE is an observation channel, not a durable log.

## HTTP contract

Every JSON response is `{ "data": ..., "error": null }` on success, or
`{ "data": null, "error": { "message": "..." } }` on failure.
Unknown topology names return 404, invalid action arguments 400, local-access
violations 403, oversized bodies 413, invalid media types 415, unavailable
Podman 502, and an exhausted SSE limit 503. Internal Podman diagnostics are
visible to this local operator.

| Method | Route | JSON body or result |
|---|---|---|
| GET | `/api/setup` | Hospitals, nodes, departments, container states and volumes |
| GET | `/api/demo` | `{"demo": true}`, the configuration's demo flag, for the scenario runner (#122) |
| GET | `/api/actions` | Latest 10000 logged actions |
| GET | `/api/events` | SSE, no JSON wrapper |
| GET | `/api/check/duplicates` | Agreement hashes, duplicates and equality among responding gateways; a missing gateway makes equality false. Each gateway's `missing` counts entries another responding gateway holds and it does not (#123) |
| POST | `/api/hospitals/{h}/stop` | No body |
| POST | `/api/hospitals/{h}/start` | No body |
| POST | `/api/hospitals/{h}/delete` | `{"confirm":"A"}` repeats selected hospital |
| POST | `/api/hospitals/{h}/nodes/{n}/stop` | No body |
| POST | `/api/hospitals/{h}/nodes/{n}/start` | No body |
| POST | `/api/hospitals/{h}/nodes/{n}/power-cut` | No body |
| POST | `/api/links/{a}/{b}/cut` | No body |
| POST | `/api/links/{a}/{b}/restore` | No body; removes cut/loss and sets pair delay to zero |
| POST | `/api/links/{a}/{b}/loss` | `{"percent":30}`, integer 1 to 99 |
| POST | `/api/links/{a}/{b}/delay` | `{"milliseconds":250}`, integer 0 to 10000 |
| POST | `/api/hospitals/{h}/links/{x}/{y}/cut` | No body |
| POST | `/api/hospitals/{h}/links/{x}/{y}/restore` | No body |

Example, with the running demo and the operator's approval to interrupt it:

```sh
curl -X POST http://127.0.0.1:18900/api/links/A/B/cut
curl -X POST http://127.0.0.1:18900/api/links/A/B/restore
curl -H 'Content-Type: application/json' -d '{"percent":30}' \
  http://127.0.0.1:18900/api/links/A/B/loss
```

Hospital cuts and loss use peer-specific nftables tables on both Nebula
containers. Department cuts use a short-lived helper in each node's network,
with `NET_ADMIN`, filtering only the selected peer's internal address. Starting
a gateway starts its Nebula container after it; stopping does the reverse.
Restoring a link attempts both sides even if one fails. Actions run one at a
time, and an action that has started finishes even if the HTTP client hangs
up (each Podman command is still bounded to 60 seconds). An interrupted or
partially successful action is logged as failed and may need another restore.

Delay needs iproute2 (`ip -j` and `tc` with netem) in the Nebula perimeter
image. Today that image is Alpine with nftables only, so delay is expected to
fail with a Podman error until `iproute2` is added to
`demo/network/Containerfile`; loss and cut work without it. It discovers the route
interface, adds its own root priority qdisc and peer-specific destination filter,
then replaces that peer's netem delay. It refuses an existing root qdisc rather
than overwriting it. The controller tracks those qdiscs only during its process
lifetime. Restarting it while delay is active can require manual recovery or
recreating the demo network namespace. Zero delay restores timing but leaves the
simulator's qdisc in place. No shell parses any action command.

A gateway power cut launches a detached synthetic agreement write, then sends
SIGKILL. Launch failure is reported. Actual write and kill timing race: there is
no storage failpoint proving that power was lost in the middle of a write.
Department power cuts send SIGKILL without a synthetic departmental write.
Container restart policy may restart a killed container.

Deleting a hospital is irreversible through this API: `start` cannot recreate
removed containers or data. Prepare an encrypted backup through the existing
backup workflow first, or use disposable synthetic data. To reset the complete
demo, follow the existing demo setup instructions; the simulator does not run a
reset or a build on your behalf.

## Events and report

Each SSE frame has an `event:` name and JSON `data:` containing UTC time,
type, hospital, node/peer, state/value and text when applicable. Event types:
`node`, `department`, `reachability`, `queue`, `leader`, `agreement`, `message`,
`refusal`, `audit`, `log`, `action`. Gateway status uses the existing hospital
CLI against its real peer API; messages/refusals/audit-related events classify
the hospital's existing logs. Audit-related log messages are not a complete
stream of durable audit database records. There is no audit-record listing API.
The stream does not read medical database tables.

Container polling defaults to 1 second, gateway CLI polling to 5 seconds and
HTTPS department status polling to 2 seconds. A failed/slow Podman command can
delay observation. Historical logs are read from one second before first poll;
older events are not replayed. There is no SSE Last-Event-ID recovery.

The action log is `demo/simulator/generated/actions.jsonl`, ignored by git.
Every accepted action records UTC start time, action, selected target, detail
and any failure. Appends are synced before the in-memory list is updated.
Corrupt existing JSONL refuses startup. A log write failure is returned after
the attempted action, so operators must treat that response as an incomplete
report, not proof that nothing changed. The file is not rotated automatically.

## Verification and current limits

```sh
go test ./internal/simulator -count=1
gofmt -l .
go vet ./...
```

Tests fake only the Podman boundary. They exercise real HTTP/SSE, topology
parsing and action logs. The department status integration test additionally
runs real SQLite nodes, the mutual TLS feed reader, HTTPS department API and
SSE, observing a stopped department within five seconds.

The hospital-cut test uses fake Podman status text. It does not prove the real
30-second reachability target, Nebula/nftables/tc behavior, restored transport
message deduplication or agreement convergence. The duplicate endpoint compares
agreed-entry hashes, not transport inbox IDs. These need a live demo run before
#120's hospital cut/recovery acceptance criterion can be claimed. The
mid-write guarantee and complete audit-line stream remain unavailable. No real
Podman command, demo startup, production build or destructive action was run
as part of this test evidence.

## The screen (#121)

The simulation app in `story/` has a **Live** tab that shows this API: the
map from `GET /api/setup`, kept up to date by `GET /api/events`, and buttons
that call the actions above. The simulator serves the built app at `/` when its
configuration names it:

```yaml
page: ../../story/dist   # build it first: cd story && npm run build
```

```sh
make up
cd story && npm run build && cd ..
go run ./cmd/simulator -config demo/simulator/simulator.yaml
# then open http://127.0.0.1:18900/?view=live
```

The page and the API share one origin, so nothing in the checks above
changes. The page has a strict content-security policy (its own files only,
no inline script, no framing); folders are never listed, and `/api` stays the
API's. Without `page:` the simulator serves the API alone, as before.

In development, `npm run dev` in `story/` forwards `/api` to the simulator
(`WASL_SIMULATOR`, default `http://127.0.0.1:18900`), dropping the browser's
`Origin` header so the simulator sees a same-origin request.

| On the map | From |
|---|---|
| Machine up or down | `node` events (the container's state) |
| A department's cable cut | `department` events: its gateway cannot reach it while it runs |
| Link between hospitals red | `reachability` events, either direction |
| "↻ n" beside a gateway | `queue` events: messages waiting in its outbox |
| "★ Meneur", "en retard de n" | `leader` and `agreement` events (positions in the shared record) |
| Timeline, with filters | every event; received text is shown as text, never as markup |

Not given by the simulator yet, and shown as such: the requests waiting for a
stopped department (its queue shows "File · ?"), and patients with where their
records are.

