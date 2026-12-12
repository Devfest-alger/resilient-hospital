# Attack results (#18)

Made by `make attacks` on 2026-12-12 05:29, Darwin, on the three demo hospitals.
Invented data only. "ok" means the attack was stopped.

| # | Attack | Expected | Result |
|---|---|---|---|
| 1 | D asks for Amina, no permission | denied, logged | ok: C refused (403 no_access); logged: 2 refused file.read by doctor-01 in C's audit |
| 2 | Pharmacy claims to be a hospital | denied | ok: pharmacy: tunnel up, peer port closed to its group; unknown key claiming B: refused: Get "https://10.42.1.1:8443/peer/hello": remote error: tls: bad certificate |
| 3 | One byte changed in a record | refused | ok: refused: a real 4537-byte record, each byte changed in turn (4537 tries), none accepted |
| 4 | Same record sent twice | stored once | ok: stored once: both answers "agreed, position 11", 11 entries before and after |
| 5 | B's record given to D | cannot open | ok: cannot open: C stores 7 records locked for other hospitals, opens none |
| 6 | Old list of hospitals replayed | refused | ok: refused: hospital: directory: version is not newer |
| 7 | Audit line edited | the check names the line | ok: found: hospital: audit: line 2: content does not match its fingerprint: the line was changed |
| 8 | Clinic referral with a wrong national number | held | ok: held, no file changed (package test only: not in the running program yet) |

## For the audit's test column (#49)

| # | Control | Demo proof | Unit tests |
|---|---|---|---|
| 1 | The shared file opens only for hospitals it is sealed for; a refused read is written to the asking hospital's audit | `make attacks` 1 | `TestRefusedReadIsAudited` (internal/network/shared) |
| 2 | Nebula firewall: port 8443 only for the `hospital` group; peer port: only keys in the signed list | `make attacks` 2, `check_firewall.sh` | `TestAKeyOutsideTheListIsRefusedAndLogged` (internal/network/peer) |
| 3 | Every record is signed (COSE) and checked on its exact bytes before reading | `make attacks` 3 | `TestAnyChangedByteIsRefused` (internal/envelope) |
| 4 | The same bytes keep their one position; repeated entries change nothing | `make attacks` 4 | `TestReplayAndRepeats`, `TestSameRecordTwiceChangesNothing` (internal/quarantine) |
| 5 | Each record has its own key, locked (HPKE) only for its receivers | `make attacks` 5 | `TestWrongReceiver`, `TestResealedForAnotherHospital` (internal/envelope) |
| 6 | The signed list only moves to a newer version | `make attacks` 6 | `TestOlderVersionIsRefused` (internal/network/directory) |
| 7 | Each audit line holds the fingerprint of the one before; the check names a changed line | `make attacks` 7 | `TestEditedLineIsNamed`, `TestCompareNamesAnEditedLine` (internal/audit) |
| 8 | A record from outside waits until a person links it; a wrong national number never merges files | package test only | `TestWrongNationalNumberStaysHeldAndChangesNoFile` (internal/quarantine) |

## Limits

- **1:** the holder (B) never sees the request: C reads its own copy of the agreed entries, so the refusal is logged at C, where it happens.
- **2:** the pharmacy is stopped by the firewall before the program sees it. The program's own check is shown by a key outside the list claiming B.
- **3, 5, 6, 7:** run on copies taken from the running hospitals (`podman cp`), with their real records and the demo's keys. An attacker who edits the live disk is the case of 7.
- **8:** the waiting area is not yet part of the running program (no route receives a clinic referral). The audit must say so.
