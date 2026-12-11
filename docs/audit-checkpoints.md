# Audit checkpoints (issue #52)

Specification M0-06: no hospital can rewrite its own history alone.

The audit chain (#15) finds a changed, removed or moved line. It cannot find a
chain written again from the start with every fingerprint correct, or lines cut
from the end. A checkpoint can: the hospitals agree on how many lines the audit
had and the fingerprint of the last one, and the audit is compared with it.

```mermaid
sequenceDiagram
    participant G as Gateway of A
    participant R as Agreement (Raft, #39)
    participant D as Rules (#40), in every hospital
    G->>G: check the chain, compare with the last agreed checkpoint
    G->>R: audit_checkpoint, signed by A, locked for A
    R->>D: decide, in order
    D-->>R: accepted, or rejected with a reason
    R-->>G: agreed and saved here: position, answer
```

## Use it

On a gateway:

```sh
hospital audit checkpoint -config config.yaml   # agree on the latest fingerprint now
hospital audit check -config config.yaml        # check the chain and compare
hospital audit check -db data/audit.db          # one database alone, as before
```

The gateway also proposes a checkpoint every 10 minutes. A check that fails
exits with an error that names the line, for example:

```
compared with the agreed checkpoint at position 7: audit: line 4: lines 1 to 4 differ from the agreed checkpoint: the audit was written again
compared with the agreed checkpoint at position 7: audit: line 3: missing: the agreed checkpoint covers 3 lines, only 2 are here
```

## The entry

An ordinary entry of type `audit_checkpoint`, already in the shared contract,
decided by `internal/network/rules` like every other. No rule was added.

| Part | Value |
|---|---|
| `hospital` | the hospital whose audit it is. It must be the one that signed: a signature by any other hospital is rejected `bad_signature` |
| `entry_id` | `audit-` and 40 hex digits of SHA-256 over the hospital, the line count and the fingerprint. The same checkpoint sealed again is rejected `id_reused`, and changes nothing |
| `file_id` | new and random for each checkpoint, so no other hospital can open it first |
| `author` | `gateway` |
| content | CBOR `{lines, fingerprint}`, locked for the hospital itself |

Only an **accepted** checkpoint counts, and only one that is agreed and saved
here. The hospital's last one is read from the end of the agreed list. If it
cannot be read, the check fails: an older one is never used instead.

A checkpoint is not proposed over a chain that does not hold, or that differs
from the last one: a new checkpoint would hide the difference. The same
checkpoint as the last is not proposed again.

## Which audit

The gateway's own `audit.db`. The gateway holds the hospital's signing key and
takes part in the agreement. In hospitals B and C it is the only node, so this
is the whole hospital's audit. In hospital A each department keeps its own
audit, which this does not cover yet.

## Limits

- Lines written after the last checkpoint can still be cut by someone who
  controls the machine (the specification says so too). At most 10 minutes of
  lines, while the agreement works.
- The check reads this hospital's own copy of the agreed list. Someone who
  controls the machine can change that copy too. The other two hospitals keep
  the signed checkpoint, but cannot read its fingerprint: it is locked for its
  hospital. Comparing there needs this hospital's audit and key.
- A hospital whose software is changed can propose a checkpoint of a rewritten
  audit. It then matches the last checkpoint. The earlier checkpoints are still
  agreed, but the check only compares with the last.
- Department audits in hospital A are not covered.
- Each checkpoint opens one file in the rules' tables.
