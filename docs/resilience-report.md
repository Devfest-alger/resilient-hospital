# Resilience report (#123)

Synthetic demo data only. After each scenario run (#122), the runner can
save a report with numbers rather than claims: what was cut, what kept working,
what waited, recovery time, agreed entries lost, duplicates, leader change
time, each compared with the targets of `spec.md` section 9. There is no
screen: the live view of #121 is not built here, and neither is the
submission document (#50).

```mermaid
flowchart LR
    Runner[cmd/scenario -report] -->|GET /api/check/duplicates before and after| Sim[Simulator on 127.0.0.1]
    Sim -->|SSE frames with UTC times, recorded during the run| Runner
    Log[demo/simulator/generated/actions.jsonl] -->|strict, bounded parse| Build[internal/report]
    Runner -->|Record| Build
    Build --> MD[folder/scenario.md]
    Build --> JSON[folder/scenario.json]
```

## Running

The simulator must be running (`docs/simulator.md`). The folder must exist.

```sh
mkdir -p reports
go run ./cmd/scenario -name hospital-outage -report reports
go run ./cmd/scenario -all -report reports -overwrite
```

`-actions` names the action log, by default
`demo/simulator/generated/actions.jsonl`. Each run writes
`reports/<scenario>.md` and `reports/<scenario>.json`. A run that never
reached its first step (simulator down, demo off) has no report; a blocked
scenario has none either. A report that cannot be saved makes the exit
status 1.

Why an option of `cmd/scenario` and not a separate `cmd/report`: leader
change, detection and recovery times need the event stream's frames, and the
simulator keeps no history of them (no replay, latest state only). Only the
process that ran the scenario saw them. A separate program would need a new
intermediate file format, which would be one more untrusted input.

## Where each number comes from

| Figure | Source |
|---|---|
| What was cut, what was repaired | Action log entries inside the run's time window: `stop`, `power-cut`, `delete`, `cut`, `loss`, `delay` are cuts; `start`, `restore`, `delay 0ms` are repairs |
| What kept working | Node, department and reachability frames healthy (`running`, `reachable`) at the first cut and at every frame after it |
| What went down, recovery time | First unhealthy frame after the first cut, and the frame where it was healthy again. Recovery runs from the first repair to the last thing back |
| What waited | `queue` frames (`N waiting`, from `hospital peers`): most waiting, when it started, when it drained |
| Unreachable within 30 s | Per hospital stopped (whole, gateway stopped or powered off, deleted): time from the action to each other hospital's first `unreachable` frame |
| Leader change time | When the stopped hospital was the one leader named before the stop: time to the frame where every other hospital names one same new leader |
| Duplicates | `GET /api/check/duplicates` after the run (each gateway's agreed list, through `hospital agree list`) |
| Agreed entries lost | Per gateway, the larger of: entries another answering gateway holds and it does not (`missing`, added to the check for this), and entries fewer than before the run |
| Messages still waiting | The latest `queue` figure of every hospital pair at the end |
| Counts | Action log entries in the window against actions the runner sent; `audit`, `message` and `refusal` log lines seen on the stream |

## Targets (spec.md section 9)

| Target | How it is judged |
|---|---|
| Stopped hospital shown as unreachable (#9): within 30 s | One row per observer; met at 30 s or less |
| Message visible on the other hospital (#24): within 5 s | Always "not measured": no scenario step sends a message, and message log lines carry no id to pair a send with its arrival |
| Duplicates and lost messages after recovery: 0 | Three rows: duplicates, agreed entries lost, messages still waiting; each met at 0 |
| New leader after the leader stops: 6 to 10 s in the demo | Met at 10 s or less; "not applicable" when the stopped hospital was not the leader |

The other rows of section 9 (polling intervals, size limits, paper, QR codes,
request limits) are not observable in a run and are not listed.

Statuses: met, not met, not measured, not applicable. **Not measured counts
as not met.** "All targets met" needs no "not met" and no "not measured", so
today it is always "no", because of the message target. A row is not
applicable only when the run did not exercise it (no hospital stopped, or the
leader was not the one stopped).

A figure is "not measured", with the reason, when: the check did not answer;
a gateway did not answer; the agreed lists could not be read before the run;
the simulator does not report `missing`; a hospital pair has no queue figure;
no frame showed the change before the run ended; or the run dropped stream
frames past its bound (20000), which voids every timing.

## Safety

- The action log is untrusted: at most 16 MiB, 100000 lines, 16 KiB a line;
  one JSON object per line, valid UTF-8, unknown fields refused, known
  actions only, targets shaped as a hospital, node or link. Any fault refuses
  the whole log. It must be a regular file; a symlink is refused (`Lstat`,
  then `O_NOFOLLOW`).
- Stream frames are used only when every field has the shape the simulator
  sends (one capital letter for a hospital, lowercase node names, bounded
  states, queue counts of at most 9 digits); the others are counted as
  ignored.
- Text from the log or the simulator (details, errors, the result line)
  loses control and format characters (line breaks, escape sequences,
  direction overrides) and is bounded; in Markdown, every markup character
  is escaped, including `<`, `|`, `[`, `(` and `/`. JSON escapes `<`, `>` and `&`.
- The output folder given on the command line must exist, be a folder and
  not a symlink, and hold no `..`. Report names are scenario names. Both files
  are checked before any scenario runs and again before writing. Without
  `-overwrite` a file is created with `O_EXCL` and nothing is replaced; with
  it, only a regular file is replaced, by renaming a new file over it, so a
  symlink is never followed.
- The same input gives byte-identical files: the report reads no clock,
  sorts every list and writes times in UTC.
- HTTP goes only to the simulator at `http://127.0.0.1:port`, through the
  runner's existing loopback-only client. No program is run.

## Verification and limits

```sh
go test ./internal/report ./internal/scenario ./internal/simulator -count=1
```

The tests run the shipped `hospital-outage` scenario against the real
simulator API, controller, watcher, action log and duplicates check, with
only Podman faked. They check that the report's cuts and counts equal the
action log, its agreed-list rows equal what the gateways hold, both
hospitals see B unreachable, the leader moves from B to C and nothing is lost
or doubled. A duplicate or a lost entry planted on a gateway is shown and
fails. Unit tests cover not measured figures, hostile text, byte-identical
output, path refusals and malformed logs.

Not done: no report has been made from the live Podman demo, so "matches
the counts in the audit and in the databases" is shown against the fake only.
The fake does not prove real timings, Raft elections or deduplication. The
audit database is not compared: the simulator has no audit-record listing
API, and the report says so. Times are when the simulator observed a change,
late by up to its polling interval (5 s for gateways by default).
