# Radiology (issue #35)

An examination gets a room and a time; the care team gets a written report
and one key image, only once released. Invented data only. No imaging
archive (PACS) and no DICOM files.

```mermaid
sequenceDiagram
    participant W as Ward
    participant R as Radiology
    W->>R: imaging request
    R->>R: accept, schedule (room, start, end)
    R->>R: performed
    R->>R: report and image (imaging.report_entered, imaging.image_part: radiology only)
    R-->>W: image parts, then step "released" with the conclusion
```

## Rules

- **Two examinations cannot use one room at the same time.** Radiology is
  the only one writing its rooms, so it checks in the same transaction as
  it schedules. One ending when the next starts is fine. Cancelled and
  declined requests free their room. A slot is at most 12 hours.
- **The report is invisible to the care team before release.** The
  conclusion and the image go only to radiology (and the gateway's backup
  copy). On release, radiology sends the image's parts to the requesting
  department, then the released step with the conclusion, who wrote it and
  who released it.
- **The image** is one PNG or JPEG of at most 2 MB and 4096 pixels a side.
  Its exact bytes are checked: the type from the bytes, nothing after the
  image's end, and a full decode. A feed event holds at most 64 KiB, so the
  image travels in parts of 45,000 bytes, named by the SHA-256 of the whole
  image. A node shows it only when every part is there and the bytes match
  that name.
- **Only the written conclusion may leave the hospital.**
  `ImagingReport.Shared()` is the only form for other hospitals: the
  conclusion and when it was released, never the image. Sharing with other
  hospitals (#41) must use it. Report events are addressed only to this
  hospital's departments.
- Every node checks report events itself: drafts and image parts only from
  radiology, parts of the right length, and a release only with a report.

## API

| Call | Who | Body |
|---|---|---|
| `POST /api/requests/{id}/schedule` | `imaging.schedule` in radiology | `{"room":"room-1","start":…,"end":…}` (RFC 3339) |
| `POST /api/requests/{id}/step` | radiology | `{"step":"arrived"}`, `{"step":"performed"}` |
| `POST /api/requests/{id}/report` | `imaging.report` in radiology | `{"conclusion":…}`. Writing again replaces it until release |
| `PUT /api/requests/{id}/report/image` | `imaging.report` in radiology | the image bytes, `Content-Type: image/png` or `image/jpeg` |
| `POST /api/requests/{id}/report/release` | `imaging.report` in radiology | `{}` |
| `GET /api/requests/{id}/report` | the two departments | `released`; `draft` only for radiology |
| `GET /api/requests/{id}/report/image` | the two departments | the image, with `nosniff`, `no-store` and a sandbox policy |

## Limits

- An urgent request taking another's slot, with the moved patients' teams
  told (M2-09), is not built.
- A bedside ultrasound recorded at once without scheduling is not built.
- No screen.
