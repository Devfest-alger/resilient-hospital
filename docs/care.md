# Urgent arrival, emergency cupboard and birth (issue #32)

The demo journey starts here. Invented data only. **No dose calculation and
no medical advice:** values are recorded, never interpreted.

## Urgent arrival (M2-01)

One record: reason, blood pressure, pulse, urgency, allergies. Vital signs
are optional: staff write what they have. Every entry keeps who recorded it
and when, and is never changed afterwards.

Allergies are one of:

| Status | Meaning |
|---|---|
| `unknown` | Nobody knows yet. Also what a patient with nothing recorded shows. |
| `none` | Asked: no allergy. |
| `known` | One to 20 named allergies. |

## Emergency cupboard (M2-03)

```mermaid
flowchart LR
    C[(Maternity cupboard)] -->|stock.moved, written by maternity| P[Patient]
    P --> R[care.medicine_given<br/>on the record]
    C -. events reach the pharmacy<br/>when it is back .-> Ph[Pharmacy sees<br/>what was used]
```

- Stock belongs to one department. **Only the owner lowers or corrects it**,
  so its own count is complete and never goes below zero. Others can only
  add to it by moving their own stock in (the pharmacy's refill, #34).
- Taking medicine works with the pharmacy stopped. It uses the batches
  expiring first, never an expired one, and refuses to take more than the
  cupboard holds.
- A count is corrected with a reason (a first count, a loss), never below zero.
- Every node checks that a stock event comes from the owner of what goes
  down. A forged one is ignored everywhere, and a repeated one counts once.

## Birth (M2-02)

A birth creates one newborn patient per child (twins: two), with time of
birth, sex and weight, linked to the mother. Only maternity records it.

## API

| Call | Body |
|---|---|
| `POST /api/patients/{id}/care` | `{"kind":"arrival","reason":…,"systolic":…,"diastolic":…,"pulse":…,"urgency":"normal\|urgent\|very_urgent","allergies":{"status":…,"items":[…]}}` |
| `POST /api/patients/{id}/care` | `{"kind":"medicine","medicine":"oxytocin-5iu","quantity":2}` (needs `medicine.give`) |
| `POST /api/patients/{id}/care` | `{"kind":"birth","children":[{"born_at":…,"sex":"F","weight_grams":2900}]}` |
| `GET /api/patients/{id}/care` | Needs `patient.clinical.read`. Entries, current allergies, mother, children. |
| `GET /api/stock?location=maternity` | Batches, expiring first, and what was used. For people of that department and pharmacists. |
| `POST /api/stock/corrections` | `location`, `medicine`, `batch`, `expiry`, `delta`, `reason`. A cupboard by its own care team; the pharmacy by pharmacists. |

## Limits

- Care departments are maternity and surgery.
- Care records go to every department of the hospital.
- No screen yet (#38).
