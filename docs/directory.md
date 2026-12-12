# The signed list of hospitals (issues #12, #178)

The list says who takes part: name, type, Nebula address and range, Nebula
authority certificate and public keys. It is the only source of a member's keys
and type. It gives no access to records by itself.

```mermaid
flowchart TD
    F[New list file arrives] --> H{Node already has a list?}
    H -->|No| P{Fingerprint checked by a person<br/>and enough signatures, by its own rule?}
    P -->|Yes| S[Stored]
    P -->|No| R[Refused]
    H -->|Yes| K{Enough signatures by the trusted list's rule,<br/>checked with the keys already trusted?}
    K -->|No| W[Refused. Warns if keys would change]
    K -->|Yes| V{Newer version,<br/>same founders?}
    V -->|No| R
    V -->|Yes| S
```

## Rules

- **Who signs the next list is the trusted list's rule:**
  - `rule: majority`: more than half of its **hospitals** (2 of 3, 3 of 4, 3 of
    5). Laboratories, pharmacies and clinics neither sign nor count. A newcomer
    never signs its own admission: it is not in the trusted list yet.
  - no rule (lists made before #178): two of the three founders.
- Changing the rule is a change like any other: signed under the trusted list's
  rule.
- The version only goes up. Importing the same list again changes nothing.
- The founders cannot change.
- **A hospital whose keys the new list changes, or that it removes, cannot
  sign it:** each signature must check against the signer's key in both lists.
  The others replace its key.
- One unexpected or invalid signature refuses the whole file.
- **A stored list, or a first list checked by its fingerprint, is checked
  alone:** at least two valid signatures by signers it allows. It cannot be
  checked against its own majority: the list that admits D was signed by 2 of
  the 3 hospitals before D, which is not a majority of 4 (#187). Trust came
  from the previous list or from the person who checked the fingerprint.

## Start a network

Run each command on the machine named. Only list files and public keys travel.

**1. Each hospital makes its keys** (here A):

```sh
./bin/hospital directory keygen -name A -out secrets
```

It writes `secrets/A.key`, which never leaves hospital A, and prints
`signing_key` and `sealing_key`. Send those two lines to whoever writes the
draft.

**2. One person writes `draft.yaml`:**

```yaml
version: 1
founders: [A, B, C]
rule: majority                # who signs the next list
members:
  - name: A
    type: hospital            # hospital, lab, pharmacy or clinic
    address: 10.42.1.1        # Nebula address
    range: 10.42.1.0/24
    nebula_ca_file: ca-a.crt  # next to the draft
    signing_key: "..."
    sealing_key: "..."
  # B and C the same way
```

```sh
./bin/hospital directory create -draft draft.yaml -out network.signed
```

**3. Two founders read it, then sign** (pass the file along):

```sh
./bin/hospital directory show -file network.signed
./bin/hospital directory sign -file network.signed -key secrets/A.key
```

`signatures claimed by` only lists names. `import` is what checks them.

**4. Every hospital compares the fingerprint by phone or in person, then
imports:**

```sh
./bin/hospital directory import -data ./data -file network.signed -fingerprint <hex>
```

## The trusted Nebula authorities

A node's `pki.ca` is built from the accepted list, never collected by hand:

```sh
./bin/hospital directory nebula-ca -data ./data > trusted.crt
```

It holds the authority of every listed hospital. See
[enrolment.md](enrolment.md).

## Change the list

Edit the draft, raise `version`, then `create`, `sign` by enough hospitals, and
`import` without `-fingerprint`. To hand the current list to another hospital,
copy `data/directory.signed`.

## Admit a new hospital (D)

Before this, one hospital may invite D and give it a guest certificate, so D
can reach the join door (#180, see [enrolment.md](enrolment.md)). The steps
below work without it, by hand.

**1. On D's own PC**, D makes its keys and its Nebula authority. Nothing private
leaves that PC:

```sh
./bin/hospital directory keygen -name D -out secrets   # prints the public half
```

D writes `member.yaml` with what it prints, and sends it with its `ca.crt`:

```yaml
name: D
type: hospital
address: 10.42.4.1
range: 10.42.4.0/24
nebula_ca_file: ca.crt
signing_key: "..."
sealing_key: "..."
```

**2. One hospital drafts the next list** from the list it trusts:

```sh
./bin/hospital directory add-member -file data/directory.signed -member member.yaml -out next.signed
# draft of version 2 with D; it needs 2 signatures of: A, B, C
```

**3. Each hospital reads it and signs**, one after the other. `check` says how
many signatures are there and who may still sign:

```sh
./bin/hospital directory show  -file next.signed
./bin/hospital directory sign  -file next.signed -key secrets/A.key
./bin/hospital directory check -trusted data/directory.signed -file next.signed
# signed by 1 of the 2 needed: A ... may still sign: B, C
```

**4. Once `check` says accepted, one gateway proposes it to the agreement**
(#179):

```sh
./bin/hospital directory propose -config hospital-a.yaml -file next.signed
# signed list version 2: agreed at position 41, accepted
```

Every hospital decides on it at the same position, with the same answer:

| Answer | When |
|---|---|
| accepted | It follows the last agreed list: enough signatures by that list's rule, a newer version |
| rejected, `bad_signature` | Too few signatures, or one that is not allowed (a newcomer signing its own admission) |
| rejected, `outdated` | The same list or an older version |
| rejected, `malformed` | Not a signed list |

The first list entry follows the list each hospital trusted then; after that,
each follows the last agreed one. The same list twice changes nothing. Each
proposal writes a line to the gateway's audit (`directory_propose`, with the
answer).

Agreed is not applied yet: each node still uses its imported list for keys,
Nebula and Raft until #172. Until then, also `import` the list on each node.

## Not done yet

- A gateway reads the list to know who may call it (#7). Its peer port uses the
  hospital's signing key for TLS.
- Removing a founding hospital is not possible: the founders stay in every list.
- Whoever can write to a node's data folder can replace its stored list.
