# The signed list of hospitals (issue #12)

The list says who takes part: name, type, Nebula address and range, Nebula
authority certificate and public keys. It is the only source of a member's keys
and type. It gives no access to records by itself.

```mermaid
flowchart TD
    F[New list file arrives] --> H{Node already has a list?}
    H -->|No| P{Fingerprint checked by a person<br/>and 2 founder signatures?}
    P -->|Yes| S[Stored]
    P -->|No| R[Refused]
    H -->|Yes| K{2 founders signed,<br/>checked with the keys already trusted?}
    K -->|No| W[Refused. Warns if keys would change]
    K -->|Yes| V{Newer version,<br/>same founders?}
    V -->|No| R
    V -->|Yes| S
```

## Rules

- Three founding hospitals. Any change needs two of their signatures.
- The version only goes up. Importing the same list again changes nothing.
- The founders cannot change.
- **To replace a founder's keys, the other two sign.** The founder concerned
  does not, or the file is refused.
- One unexpected or invalid signature refuses the whole file.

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

Edit the draft, raise `version`, then `create`, `sign` twice, and `import`
without `-fingerprint`. To hand the current list to another hospital, copy
`data/directory.signed`.

## Not done yet

- A gateway reads the list to know who may call it (#7). Its peer port uses the
  hospital's signing key for TLS.
- Removing a founding hospital is not possible.
- Whoever can write to a node's data folder can replace its stored list.
