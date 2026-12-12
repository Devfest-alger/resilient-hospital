# Edge-case scenarios (#122)

Synthetic demo data only. A scenario replays one failure of the demo the same
way every time, then checks the expected result automatically. It runs from
the command line; there is no screen.

```mermaid
flowchart LR
    File[demo/scenarios/name.yaml] --> Parse[Strict parse: known fields, allow-listed kinds, bounds]
    Parse --> Runner[cmd/scenario]
    Runner -->|GET /api/demo must be true| Sim[Simulator API on 127.0.0.1]
    Runner -->|GET /api/setup: names must be in the demo| Sim
    Runner -->|POST one action per step| Sim
    Sim -->|SSE latest states| Runner
    Sim --> Podman[Podman argument arrays]
    Runner --> Result[PASS, or FAIL at step n with its name]
```

## Running

The simulator must be running (`docs/simulator.md`). Then:

```sh
go run ./cmd/scenario -list
go run ./cmd/scenario -name hospital-outage
go run ./cmd/scenario -all          # the one that deletes a hospital runs last
```

Add `-report <folder>` to save each run's resilience report as Markdown and
JSON (`docs/resilience-report.md`).

Exit status: 0 when every scenario run passed, 1 when one failed or is
blocked, 2 when the runner could not start (bad name, bad file, bad address).
A failure prints `FAIL <scenario> at step <n> "<step name>": <what was last seen>`.
The runner stops at the first failing step; later steps do not run.

`hospital-destroyed` deletes hospital A's containers and data volumes. Reset
the demo (`demo/reset.sh`, then the usual setup) before running anything else.
To check "passes twice in a row", reset, run `-all`, reset, run `-all` again.

## Scenario file

Steps first, then the expected result. Each step is an action (`do`) or a
check (`check`); the expected result holds checks only.

```yaml
name: partition-a-b          # must match the file name
about: one line for -list
timeout: 5m                  # whole scenario, at most 30m, default 10m
steps:
  - name: cut the link between A and B
    do: cut-link
    hospital: A
    peer: B
  - name: A sees B unreachable
    check: state
    type: reachability
    hospital: A
    peer: B
    state: unreachable
    within: 30s              # default 30s for checks, 3m for actions, at most 10m
expect:
  - name: no duplicate, every gateway holds the same agreed list
    check: agreed
```

Actions, one simulator route each: `stop-hospital`, `start-hospital`,
`delete-hospital` (needs `destroys: true` at the top), `stop-node`,
`start-node`, `power-cut`, `cut-link`, `restore-link`, `loss` (`percent` 1 to
99), `delay` (`milliseconds` 0 to 10000), `cut-department-link`,
`restore-department-link`, and `wait` (`for`, at most 10m).

Checks:

- `state`: the latest value the simulator's event stream holds for one thing
  (`type`: node, department, reachability, queue, leader, agreement), waited
  for up to `within`. A value already true before the action passes at once,
  so a check reads "the demo is in this state", not "this changed".
- `agreed`: `GET /api/check/duplicates` shows no duplicate and the same list on
  every gateway, or only on the `hospitals` listed (after one is destroyed).
- `new-leader`: every hospital except the old leader names one same leader,
  neither the old one nor nobody.

`hospital: leader` means the hospital leading the agreement when a step first
names it, read from the stream. It stays that hospital for the rest of the
scenario, so the crashed leader can be started again.

`blocked: <reason>` marks a scenario that cannot run yet. It is parsed, never
run, and reported `BLOCKED`, which is not a pass.

## Safety

Scenario files are input and are checked before anything runs:

- Unknown fields, unknown step kinds and fields of another kind are refused.
- Hospitals are one capital letter, nodes lowercase letters; every name is
  then checked against the simulator's `GET /api/setup` before the first step.
- At most 50 steps and 20 expected results; every wait and the whole scenario
  have a bound; files over 64 KB or with two YAML documents are refused.
- Names and text printed to the terminal hold no control characters; the
  simulator's error messages are stripped of them too.
- The runner talks to `http://127.0.0.1:port` only, checks the address again
  when connecting, ignores proxies and does not follow redirects.
- It refuses to run unless `GET /api/demo` answers `{"demo": true}`.
- It never runs a program. Every action goes through the simulator, which
  uses Podman argument arrays and its own allow-list.

## Scenarios

| Scenario | State |
|---|---|
| `hospital-outage` | runs |
| `pharmacy-down` | runs |
| `partition-a-b` | runs |
| `leader-crash` | runs |
| `power-cut-while-writing` | runs; the kill races the write, mid-write is not proven (`docs/simulator.md`) |
| `hospital-destroyed` | runs, deletes A; restoring C from a backup is not a simulator action |
| `replayed-messages` | blocked: no simulator action sends stored message bytes again |
| `wrong-clock` | blocked: no way to shift one container's clock |

Not built here: record by courier (#115), record by paper (#46), the three
normal-day scenarios with Amina (#48).

## Verification and limits

```sh
go test ./internal/scenario ./internal/simulator -count=1
```

The tests run every shipped scenario twice, each time from a fresh demo,
against the real simulator API, controller and watcher, with Podman faked and
hospital A's department status served from the same fake states. They also
prove a broken expectation fails naming its step, and that the runner
refuses unknown kinds and fields, hostile or unknown names, a simulator that
does not say demo is on, and targets off this computer, and that a stuck step
ends at its limit.

Not done: no scenario has run against the live Podman demo, so "passes twice
in a row from a clean `demo/reset.sh`" is not yet shown. The fake does not
prove reachability timing, Raft elections, Nebula filtering or real
deduplication.
