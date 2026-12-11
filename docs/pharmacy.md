# Pharmacy (issue #34)

Only the pharmacy changes its stock. Invented data only; no dose
calculation and no medical advice.

```mermaid
flowchart LR
    W[Ward: request<br/>amoxicillin-500 × 4] --> Ph[Pharmacy accepts]
    Ph --> D{Dispense}
    D -->|stock.moved per batch,<br/>expiring first, never expired| Pt[Patient]
    D -->|step dispensed: 3| W2[Ward sees 3 of 4]
    Ph -->|Refill: stock.moved| C[(Department cupboard)]
```

## Rules

- A medicine request may name the medicine and a quantity (both or
  neither). One that names them is dispensed only through the dispense
  call; one that does not works as before (#30).
- **Dispensing gives what the pharmacy can**, up to what was asked: the
  batches expiring first, never an expired one. The stock moves and the
  `dispensed` step, carrying how much was given, are written in one
  transaction. The ward sees "3 of 4". With nothing usable it is refused.
- **The same request received twice lowers stock once.** Events are stored
  by their ID, and a request can be dispensed only once.
- **Stock never goes below zero**, and **an expired batch is refused**: it
  cannot be taken into stock, and dispensing and refilling skip it.
- Every node checks a `dispensed` step itself: between one unit and what
  was asked, written by the pharmacy, or it counts nowhere.
- **Refill** moves pharmacy stock into a department's cupboard (#32). It
  creates no stock and refuses more than the pharmacy can give.
- Medicine requests show the patient's allergies as this node knows them
  (`unknown` when nothing is recorded).

## API

| Call | Who | Body |
|---|---|---|
| `POST /api/requests` | `request.create` | as before, plus `"medicine":"amoxicillin-500","quantity":4` |
| `POST /api/requests/{id}/dispense` | `medicine.dispense` in the pharmacy | `{}` |
| `POST /api/stock/moves` | `stock.write` in the pharmacy | `{"to":"maternity","medicine":…,"quantity":…}` |
| `POST /api/stock/corrections` | as in #32 | taking a delivery in is a correction with a reason |

## Limits

- A request is dispensed once; the missing unit is a new request.
- No screen yet (#38).
