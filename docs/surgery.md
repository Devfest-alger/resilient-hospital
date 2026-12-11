# Surgery (issue #36)

The room, the team and the patient are known to be ready, and the patient
is handed over clearly after the operation. Invented data only. No
anaesthesia record and no equipment tracking.

```mermaid
stateDiagram-v2
    [*] --> free: room added
    free --> reserved: operation scheduled (slot not over)
    reserved --> in_use: operation started
    in_use --> to_clean: operation finished
    to_clean --> free: room cleaned
```

## Rules

- **Two operations cannot overlap in one room.** An operation is
  scheduled only in a room surgery has added, and surgery checks in the
  same transaction that no other operation uses it then. Rooms belong to
  one department: radiology's `room-1` and surgery's are different rooms.
- **Room states** are worked out, never stored: in use while an operation
  in it is started; to clean once one finished after the last cleaning;
  reserved by a scheduled or ready operation whose slot is not over; free
  otherwise.
- **Readiness list:** identity checked, consent, allergies read, blood
  available, team present, room ready. The `ready` step records what was
  checked; every node works out what is missing itself, never taking a
  peer's word for it. This list is an assumption until an Algerian
  operating team has seen it.
- **Starting with a missing item needs a reason**, recorded on the
  operation with who started it (for example, consent impossible in a
  life-threatening emergency). With no readiness list, everything is
  missing. Every node checks this, even on surgery's own feed.
- **Handover after the operation:** a handover from surgery must carry its
  note: what was done, what to watch, the medicines given and the next
  check time. **Surgery stays responsible until the other team accepts**
  (#31's rule).

## API

| Call | Who | Body |
|---|---|---|
| `POST /api/rooms` | `care.write` in the department | `{"department":"surgery","label":"theatre-1"}` |
| `GET /api/rooms?department=surgery` | people of that department | rooms and their state |
| `POST /api/rooms/{label}/clean` | `care.write` in the department | `{"department":"surgery"}` |
| `POST /api/requests/{id}/schedule` | `care.write` in surgery | `{"room":…,"start":…,"end":…}` |
| `POST /api/requests/{id}/readiness` | `care.write` in surgery | `{"checked":["identity_checked",…]}` |
| `POST /api/requests/{id}/start` | `care.write` in surgery | `{}`, or `{"reason":…}` with an item missing |
| `POST /api/requests/{id}/step` | surgery | `{"step":"finished"}` |
| `POST /api/requests` | `request.create` | a handover from surgery adds `"handover":{"done":…,"watch":…,"medicines":…,"next_check":…}` |

## Limits

- An emergency taking a reserved room, the moved operation returning as
  "to reschedule" (M2-11), is not built.
- Rooms must be added for surgery; radiology's rooms are not checked
  against a list (#35).
- No screen.
