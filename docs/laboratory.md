# Laboratory (issue #33)

A result is checked by a second person before the care team relies on it.
Invented data only. No connection to analysis machines: results are typed.

```mermaid
sequenceDiagram
    participant W as Ward
    participant L as Laboratory
    W->>L: lab request
    L->>L: accept, specimen (number, time, collector), received
    L->>L: technician enters values (lab.result_entered, laboratory only)
    L-->>W: step "entered", without values
    L->>L: a lab doctor verifies
    L-->>W: step "released", with values, who verified and when
```

## Rules

- **An unreleased result is invisible outside the laboratory.** The typed
  values travel in `lab.result_entered`, sent only to the laboratory (and
  the gateway's backup copy). The ward learns only that a result was entered.
- **The person who entered a result cannot verify it.** One person alone on
  duty may release with a reason; the result then shows
  `verified_by_one_person: true` and the reason.
- Every node checks a release itself: a released step without a result, or
  verified by its enterer without the one-person reason, counts nowhere,
  even from the laboratory.
- **A rejected specimen** is a decline with a reason, possible until a
  result is entered. The ward sees the reason and sends a new request.
- The `collected`, `entered` and `released` steps carry data, so they have
  their own calls; the plain step call refuses them.

## API

| Call | Who | Body |
|---|---|---|
| `POST /api/requests/{id}/specimen` | `specimen.receive` in the laboratory | `number`, `collected_at` (RFC 3339), `collector` |
| `POST /api/requests/{id}/step` | the laboratory | `{"step":"received"}` |
| `POST /api/requests/{id}/result` | `result.enter` in the laboratory | `{"values":[{"test":…,"value":…,"unit":…}]}` |
| `POST /api/requests/{id}/release` | `result.release` and `result.verify` | `{}`, or `{"one_person":true,"reason":…}` with only `result.release` |
| `POST /api/requests/{id}/decline` | the laboratory | `{"reason":…}`: rejects the specimen |
| `GET /api/requests/{id}/result` | the two departments | `released`; `draft` only for the laboratory |

## Limits

- With today's roles a technician enters and a lab doctor verifies. Releasing
  alone needs one person holding both roles.
- Correcting a released result (M2-06, a Should) is not built yet.
- No screen yet (#38).
