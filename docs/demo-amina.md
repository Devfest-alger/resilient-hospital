# The three scenarios with Amina (#48)

Amina is invented ([demo/data/story.yaml](../demo/data/story.yaml)). Each
scenario is one command, on the three demo hospitals (Podman, `bash`, `curl`,
`python3`). Each resets the demo first, so it is repeatable.

| Scenario | Command | What it shows |
|---|---|---|
| Normal day | `make amina-normal` | Admission, laboratory, medicine, ultrasound at A. B shares a result, C is refused, then reads it through a confirmed transfer |
| Cut off | `make amina-cut` | A's pharmacy stops and its maternity uses its cupboard. B and C lose all links, C scans B's paper record. Links return |
| Hospital destroyed | `make amina-destroyed` | B prints the record and is deleted, storage included. C submits the paper and reads the whole file |

Sharing and transfers run between B and C. At A they are on the gateway, which
runs no department, so a doctor of A cannot sign in there yet
([transfers.md](transfers.md#limits)). A shows the departments.

Each writes a report to `demo/network/generated/amina-*.md`: what was cut,
what kept working, what waited, the recovery time, duplicates, every step.

`amina-destroyed` deletes hospital B's demo volumes. Run `make reset` after it.
`NO_RESET=1` keeps the running hospitals; then give a patient not used yet,
for example `NIN=000000000000000102`.
