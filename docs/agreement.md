# How hospitals agree (issue #39)

Three hospitals keep one list of entries, the same and in the same order, with
no central server. An entry is agreed once two of the three stored it. We use
Raft, through `hashicorp/raft`.

| What happens | Result |
|---|---|
| One hospital stops | The other two go on. It receives what it missed |
| The leader stops | Another takes over, in about 2 seconds |
| Two stop, or a network cut leaves one alone | Nothing new is agreed. Local work goes on |
| A hospital loses its disk | It starts empty and receives everything again |

Raft uses the peer port (8443, TLS 1.3, keys from the signed list), so no other
port is open.

## Look

On a gateway:

```sh
hospital agree status -config config.yaml
hospital agree list -config config.yaml                          # position, fingerprint, size
hospital agree test -config config.yaml -text "invented text"    # adds an entry
```

`make check` runs every case on the three demo hospitals.

## Use it in code

`Propose(ctx, entry)` answers once the entry is agreed **and saved here**. On
`ErrNotAgreed`, keep the entry and propose it again later: the same bytes are
never added twice. `Entries(ctx, after, limit)` reads the list.

## Starting

The first time, all three hospitals must be reachable once. After that, two are
enough. Data is in the `agreement` folder of the data folder. Keep it or delete
it as a whole, never in part.

A hospital that started but agreed nothing yet (its disk holds only the first
list of voters) has nothing to lose. It does not count as having taken part,
so if it restarts before the others start, they still start with it (#102).

## A lost disk

A hospital that lost its disk has also forgotten what it had stored. If it voted
at once, this could happen:

1. A and B agree on an entry while C is off.
2. B loses its disk, and A stops.
3. B and C are two of three. Plain Raft lets them choose a leader, and the
   agreed entry is erased.

So such a hospital **does not vote until it has caught up** with a leader that
proved it still leads. In the case above, B and C wait for A.

"Caught up" means **saved in its own entries database**, up to what the
leader has saved. Raft's own counter moves when an entry is handed over, before
it is saved, so it is not used (#102).

If two hospitals lose their disks together, agreement stops until people decide
what to do: the third may hold entries that only it has.

## Deciding on each entry (issue #40)

Each hospital decides on every agreed entry, in order, with
`internal/network/rules`. The answer is kept with the entry, so the same list
gives the same answers everywhere. It never reads the clock or a random number.

| Check, in this order | Answer |
|---|---|
| Signature wrong, or the hospital is not listed | rejected `bad_signature` |
| Not an entry / too large | rejected `malformed` / `too_large` |
| Entry ID already decided | the same answer. Other bytes with that ID: rejected `id_reused` |
| `access_request` for a file nobody opened | rejected `unknown_file` |
| File unknown | it is opened: the author's hospital has access |
| `access_revoke` | rejected `not_supported` (not designed yet) |
| The hospital has no access (except `access_request`) | rejected `no_access` |
| Locked for a hospital without access (except `access_grant`) | rejected `no_access` |
| Replaces something unknown, rejected or of another file | rejected `outdated` |
| Replaces another hospital's entry (except `summary`) | rejected `not_owner` |
| `summary` that does not replace the current summary | **disputed** |
| Other type, replacing something not current, or of another type | rejected `outdated` |
| Otherwise | **accepted**. An `access_grant` gives access to its receivers |

A dispute ends with a summary that replaces the current one and the disputed
ones. The hospital that **signed** counts, not the one that submitted: B can
submit A's paper record.

## Limits

- It handles hospitals that stop, not one that cheats. That needs four voters.
- Signatures are checked against each hospital's own signed list. Until
  changes to the list are agreed too, all three must hold the same version, or
  they could answer differently.
- An entry that lists a hospital without access is refused. The shared
  contracts did not say this: it was proposed in #59.
- A hospital that joins the list later does not vote, and does not receive the
  agreed list, yet.
- One removed from the list is cut off, but still counts as one of the three.
