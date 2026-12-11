# Patients (issue #29)

Find the right patient, or open one in seconds when there are no papers.
Invented data only, in code, tests and demos.

## Who may do what

| Action | Role | Department |
|---|---|---|
| Search, see a patient | anyone with `patient.identity.read` | any |
| Register with a full identity | admission clerk | admission |
| Open a provisional patient | admission clerk; doctor or nurse (midwife) | admission, maternity |
| Confirm an identity, link or unlink records | admission clerk | admission |

Every node checks who **wrote** an event too, not only who asked: a patient
event from any other department is ignored, wherever it arrives.

```mermaid
flowchart LR
    M[Maternity<br/>admission is down] -->|patient.provisional| F[(feed)]
    F --> P[Pharmacy, surgery, ...<br/>identity not confirmed]
    A[Admission, back] -->|patient.confirmed| F
    F --> P2[Every department<br/>mark removed]
```

## API

All calls need a signed-in session. Answers are `{ "data": …, "error": … }`.

| Call | Body | Notes |
|---|---|---|
| `GET /api/patients?q=` | | Name in French or Arabic letters, birth date, national number or hospital number. At most 50. Everyone who matches is shown: it never picks one. |
| `POST /api/patients` | `name_fr`, `name_ar`, `sex`, `birth_date`, `nin`, `hospital_number` | A national number already used answers `409 exists` with that patient. |
| `POST /api/patients` | `"provisional": true`, `sex` (F, M or U), `approx_age` | Marked `"identity_confirmed": false` everywhere. |
| `GET /api/patients/{id}` | | With `linked` records and `possible_duplicates`. |
| `POST /api/patients/{id}/confirm` | an identity, as for registering | Only for a provisional patient. |
| `POST /api/patients/{id}/link` · `/unlink` | `"other": "<id>"` | Nothing merges: both records stay and show each other. |

## How names are compared

Lower case, accents removed, Arabic short vowels and tatweel removed, and
`أ إ آ` → `ا`, `ى ئ` → `ي`, `ة` → `ه`. So `امينه` finds `أمينة`.

## Possible duplicates

Another record, not linked to this one, with the same national number, or the
same name with a compatible sex and a birth year at most two years apart.
Two departments registering the same person during an outage both keep their
record; a clerk decides, by linking them.

## Limits

- The national number is unique on one machine only: two departments cut off
  from each other can both use it. Both records then show as possible
  duplicates.
- No connection to the civil registry.
- Newborns, linked to their mother, come with maternity (#32).
