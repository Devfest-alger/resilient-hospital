# Requests between departments (issue #30)

Medicine, lab tests, imaging, surgery and handovers are one thing: one team
asks, another does the work. Invented data only.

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
```

| Kind | Goes to | Steps, in order |
|---|---|---|
| `lab` | laboratory | collected, received, entered, released |
| `medicine` | pharmacy | prepared, dispensed |
| `imaging` | radiology | scheduled, arrived, performed, released |
| `surgery` | surgery | scheduled, ready, started, finished |
| `handover` | the department named in `to` | none |

## Who writes what

- The **requesting department** writes `request.created` and `request.cancel_asked`. Sending needs `request.create` (doctors).
- The **department doing the work** writes accept, decline, step, done and cancelled. Any person with a role in that department may.
- Every node checks the department an event claims against the node that
  wrote it, and counts a worker's event only from the request's target
  department. A forged answer is ignored everywhere.
- A request is worked out again from all its events each time one arrives,
  so events in any order, or twice, give the same state on every node.

## Cancelling

The requester asks. If the work has not started (requested or accepted),
the department doing the work cancels it as soon as it receives the demand.
If it has started, it continues, and both sides see `cancel_asked: true`
with the real state.

## Sent, received, call them

- `received` becomes true only when the target department's machine has
  confirmed storing the request (it asked the feed for what comes after it).
- An urgent request not received after one minute has `call_them: true` and
  the message "Not received. Call them."

## API

| Call | Body |
|---|---|
| `POST /api/requests` | `patient`, `kind`, `priority` (urgent, normal), `reason`; `to` for a handover; `from` if the person works in several departments here |
| `GET /api/requests?box=in` | The department's work list: still to do, urgent first, then oldest. At most 200. |
| `GET /api/requests?box=out` | What the department sent, newest first. At most 200. |
| `GET /api/requests/{id}` | Only for people of the requesting or the target department. |
| `POST /api/requests/{id}/accept` · `/decline` · `/step` · `/done` | `{}`, `{"reason": …}` (needed to decline), `{"step": …}` |
| `POST /api/requests/{id}/cancel` | `{}`, by the requesting department |

`?department=` picks the department when the person works in several here.

## Limits

- No screen yet (#38).
- Lab values and imaging reports are not carried yet (#33, #35).
- A request's events go only to the two departments and the gateway, except
  a handover, which goes everywhere because it moves responsibility (#31).
