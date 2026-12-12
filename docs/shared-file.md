# The shared patient file (issue #41)

A hospital shares with another hospital only what it needs, and only when a
person presses share. Code: `internal/network/shared`. Built on the agreement
([agreement.md](agreement.md), #39 and #40) and the sealed entries (#11).

## What is stored where

| Where | What | Who can read it |
|---|---|---|
| Every gateway, `agreement/entries.db` | Every agreed entry, sealed, with its answer | Headers (who, when, which file, which type): every hospital. Content: only the hospitals it was locked for |
| The gateway's node database, `shared_files` | Which file is which local patient's | This hospital |

Nothing is kept opened. A hospital opens an entry when a person reads it.

## A file

- **Number:** random (`f-…`), so a number says nothing about the patient or how
  many files a hospital has.
- **Found again by the NIN:** the opening entry carries a **NIN code**, an
  HMAC-SHA-256 of the NIN with a key all hospitals hold (`nin_key` in the network
  file). Without the key, the code cannot be computed from a guessed NIN.
- **Opening entry:** an `access_grant` from the hospital to its **backup**, with
  who the patient is (names, sex, birth) inside.
- **Backup:** the hospital before it in the signed list. With A, B and C: C
  holds A's files, A holds B's, B holds C's.
- **Keys:** each entry has its own key, locked for every hospital with access
  at that moment. An `access_grant` to a new hospital carries the keys of every
  earlier entry, so it reads the whole file. Only a grant the rules accepted
  gives keys.

## Routes (gateway)

| Route | Role must allow | Does |
|---|---|---|
| `GET /api/shared/{patient}` | `patient.clinical.read` | The file: access, and each entry with hospital, author, time, version, answer and, when this hospital can open it, its content |
| `POST /api/shared/{patient}/entries` | `file.share` | Shares one entry. Opens the file first if there is none |
| `POST /api/shared/{patient}/access` | `file.share` | Gives another hospital access |
| `POST /api/shared/{patient}/settle` | `file.share` | Ends a dispute: `{"text", "allergies"}` |
| `GET /api/network/queue` | `patient.clinical.read` | What waits, the last return after a cut, and when the others were last heard |

Share body: `{"type": "...", "text": "...", "source": "...", "replaces": [...]}`.

| Type | Content |
|---|---|
| `lab` | The **released** result of `source`, a lab request of this patient. Not released: 409 `not_released` |
| `imaging` | The **released** conclusion of `source`, an imaging request of this patient |
| `summary`, `care_event`, `transfer`, `remark` | `text`, required |

The answer is the agreed position with `accepted`, `disputed`, or `rejected`
and a reason (200), or `waiting` (202). Opening, sharing, giving access and
settling are written to the audit trail.

A summary may list allergies (`"allergies": [...]`). With no `replaces`, a
summary replaces the one this hospital sees as latest, its own waiting one
included.

## Cut off, then back (issue #42)

- **Waiting.** A shared entry is sealed and signed when the person presses
  share, then saved in `shared_queue` in the node's database, and only then
  sent. If two hospitals of three cannot be reached, it waits: answer 202
  `waiting`. It survives a restart. Nothing in the queue is ever deleted.
- **Back.** A sender tries every 5 seconds, oldest first, and stops at the first
  that fails, so the order holds. Sending one again is safe: the same bytes are
  agreed once (#39). Each agreed entry is saved here only after everything
  agreed before it, so what was missed arrives first.
- **A person does not wait.** A share tries for at most 3 seconds, and not at
  all once the others are known to be away.
- **Labels.** Each entry has a `label`: `agreed`, `waiting`, `to_check` or
  `rejected`. Its `state` is `current`, `replaced` or, for a summary not
  settled, `disputed`. "Local only" is everything never shared: it is not in
  this file. The file shows `last_confirmed_at`.
- **Disputes.** While a summary is disputed, `allergies` lists those of the
  current summary **and** of every disputed one, each with its hospital. A
  doctor settles it: the new summary replaces the current and the disputed
  ones, and both old versions stay readable. An ordinary new summary never
  ends a dispute.
- **The last return** (`last_round`): how many were agreed, need a person, or
  were refused, and how long it took.

## Tests

| Done when | Test |
|---|---|
| Nothing leaves without a person pressing share | `TestNothingLeavesWithoutPressingShare`: a real gateway, local work, a nurse, refused shares: nothing agreed. Then the doctor shares |
| Every entry shows hospital, author, time and version | `TestEveryEntryShowsWhoWhenAndVersion` |
| A hospital without access cannot read a copy of the database | `TestNoAccessCannotReadACopy`: with every agreed byte and its own key, B opens nothing, and the database file holds no name, NIN or result |
| A destroyed: its backup still opens A's files | `TestTheBackupOpensAfterTheLoss`: C reads A's file with A gone, gives B access, and B reads it all |
| 10 waiting entries with two more drops give exactly 10 new entries (#42) | `TestTenWaitingTwoDrops` |
| Waiting entries survive a restart (#42) | `TestWaitingSurvivesARestart` |
| While disputed, allergies from both versions show; the doctor's version becomes current, both old ones stay readable (#42) | `TestADisputeShowsBothAndADoctorSettlesIt` |

On the demo, after `make up`: `./demo/network/check_shared.sh`, then
`./demo/network/check_waiting.sh` (B cut off, restarted, back).

## Limits

- **Only on the gateway.** A department node does not pass these routes to its
  gateway yet (`gateway_down` in the contracts).
- "Last confirmed at" and the last return are kept in memory: after a
  restart, they are empty until the others are heard again.
- Side-by-side comparison is the screens' work (#43): the routes give both
  versions with hospital, author and time.
- **The backup is fixed by the list order.** The choice is still open against
  the key split of #19.
- **One sealing key per hospital,** from the signed list. The weekly keys of
  #20 are not used here yet.
- **The NIN key is shared by every hospital.** One stolen copy lets a thief
  test NINs against the codes in the headers. And any listed hospital can open
  a file with any NIN: `Find` gives the first one accepted.
- Linking two files of one person (M3-05) is not built.
- Reading a file reads the whole agreed list. Fine for the demo, slow for
  years of entries.
