# Stays, beds and discharge (issue #31)

Always know which team is responsible and which bed is used. Invented data only.

```mermaid
sequenceDiagram
    participant Adm as Admission
    participant Mat as Maternity
    participant Sur as Surgery
    Adm->>Mat: stay.opened (responsible: maternity)
    Mat->>Mat: bed.assigned maternity-01
    Mat->>Sur: handover request
    Note over Mat: still responsible
    Sur->>Mat: request.accepted
    Note over Sur: now responsible, chooses its bed
    Sur->>Sur: discharge: decide on each open request
    Note over Sur: stay.closed, its bed becomes to_clean
```

## Rules

- **One open stay per patient** on a machine. Admission opens a stay for any
  care team; a care team (the emergency in maternity) only for itself.
- **Responsibility moves only when the receiving team accepts a handover**
  (a request of kind `handover`, see [requests.md](requests.md)). A refused
  handover shows its reason to the sender. A handover from a team that is
  not responsible at that point changes nothing.
- Every node works out the responsible team from the stay and the accepted
  handovers, so they all agree, whatever order events arrive in. Handover
  requests go to every department for that reason.
- **Discharge** is done by a doctor of the responsible team (new right
  `stay.discharge`). Every open request for the patient needs a decision,
  `cancel` or `keep`; otherwise the answer is `409 decide` with the list.
  The patient's beds in that team become `to_clean`.

## Beds

- A bed belongs to one department, which is the only one to change it. Its
  ID starts with the department: `maternity-01`. Events from any other
  department are ignored everywhere.
- States: `free`, `used`, `to_clean`, `closed`. Only a free bed is assigned,
  and only to a patient whose stay that department is responsible for.
- Changed by a person with `beds.write` or `care.write` in that department
  (the ward nurse, M1-06).
- The overview lists every bed, and for each department whether this machine
  runs it or when it was last heard.

## API

| Call | Body |
|---|---|
| `POST /api/stays` | `patient`, `reason`, `department` (responsible team) |
| `GET /api/stays` | Open stays the person's team is responsible for. `?department=` if several. At most 200. |
| `POST /api/stays/{id}/discharge` | `{"decisions": {"<request id>": "cancel" \| "keep"}}` |
| `GET /api/beds` | `beds` and `departments` with `last_heard` |
| `POST /api/beds` | `department`, `label` |
| `POST /api/beds/{id}/assign` | `{"stay": "<id>"}` |
| `POST /api/beds/{id}/state` | `{"state": "free" \| "to_clean" \| "closed"}`; `to_clean` on a used bed releases it |

## Limits

- Two machines cut off from each other can each open a stay for the same
  patient; both are kept.
- Appointments (M1-08, a Should) are not built.
- No screen yet (#38).
