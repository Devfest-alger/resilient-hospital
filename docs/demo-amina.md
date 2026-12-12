# The three scenarios with Amina (#48)

Amina is invented ([demo/data/story.yaml](../demo/data/story.yaml)). Each
scenario is one command, on the three demo hospitals (Podman, `bash`, `curl`,
`python3`). Each resets the demo first, so it is repeatable.

| Scenario | Command | What it shows |
|---|---|---|
| Normal day | `make amina-normal` | Admission, laboratory, medicine, ultrasound. A shares a result, B is refused, then reads it through a confirmed transfer |
| Cut off | `make amina-cut` | The pharmacy stops and the maternity uses its cupboard. A and B lose all links, B scans the paper record. Links return |
| Hospital destroyed | `make amina-destroyed` | A prints the record and is deleted, storage included. B submits the paper, C opens the file as backup |

Each writes a report to `demo/network/generated/amina-*.md`: what was cut,
what kept working, what waited, the recovery time, duplicates, every step.

`amina-destroyed` deletes hospital A's demo volumes. Run `make reset` after it.
`NO_RESET=1` keeps the running hospitals; then give a patient not used yet,
for example `NIN=000000000000000102`.
