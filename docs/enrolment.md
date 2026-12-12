# Enrol a hospital (issue #4)

Two things admit a member:

| What | Answers | Made by |
|---|---|---|
| A Nebula certificate | May this machine join the network? | The hospital's own authority |
| The [signed list](directory.md) | Who is it, and with which keys? | Two of the three founders |

**Never decide who is calling from the Nebula address alone.** Any hospital's
authority can issue any address. The keys in the signed list identify a caller
(#7). A machine with a valid Nebula certificate but a key outside the list is
refused, and `make up` checks it on the running demo (#22).

```mermaid
sequenceDiagram
    participant D as New hospital D
    participant F as Two founders
    participant N as Every node
    D->>D: its own authority, node key, list keys
    D->>F: ca.crt and two public keys
    F->>F: add D to the list, both sign
    F->>N: new list file
    N->>N: import, then rebuild pki.ca from it
    F->>D: the list file, fingerprint by phone
```

## You need

- Podman. The first run downloads Nebula 1.12.0, so do it once with internet.
- The program: `make build`.
- A folder for keys that only you can read, outside the repository. Not on an
  NTFS or FAT drive: those ignore permissions, and the script warns you.

Only `.crt`, `.pub` and list files ever travel. A `.key` file is never sent.

## Addresses

Everyone is on `10.42.0.0/16`. Each hospital takes a third number: A is
`10.42.1.x`, B `10.42.2.x`, C `10.42.3.x`, the next one `10.42.4.x`.

## A new hospital, here D

**1. D makes its authority, its node key and its list keys**, on D's machine:

```sh
K=~/hospital-keys/D
./scripts/enrol.sh authority D $K/authority
./scripts/enrol.sh key $K/node
./scripts/enrol.sh sign $K/authority $K/node/host.pub D 10.42.4.1 hospital $K/node/host.crt
./bin/hospital directory keygen -name D -out $K
```

D sends the founders `$K/authority/ca.crt` and the two lines `keygen` printed.
Then move `$K/authority/ca.key` off the machine: it is only needed to sign.

**2. A founder adds D to `draft.yaml`**, with D's `ca.crt` next to it as
`ca-d.crt`, and raises `version`:

```yaml
  - name: D
    type: hospital
    address: 10.42.4.1
    range: 10.42.4.0/24
    nebula_ca_file: ca-d.crt
    signing_key: "..."
    sealing_key: "..."
```

```sh
./bin/hospital directory create -draft draft.yaml -out network.signed
./bin/hospital directory sign -file network.signed -key <first founder>.key
./bin/hospital directory sign -file network.signed -key <second founder>.key
```

**3. Every node imports the new list and rebuilds its trusted authorities:**

```sh
./bin/hospital directory import -data ./data -file network.signed
./bin/hospital directory nebula-ca -data ./data > trusted.crt
```

D has no list yet, so it adds `-fingerprint <hex>`, read to it by phone from
`hospital directory show`.

**4. Nebula's configuration** on each node points at those files, then restarts:

```yaml
pki:
  ca: trusted.crt     # every hospital's authority, from the list
  cert: host.crt
  key: host.key
```

## Inviting a new hospital, before it is admitted (#180)

Before D is in the list, it can reach nobody. To let it ask to join (#181),
an administrator of one hospital, here A, invites it:

**1. On A's gateway**, a code for D only, valid 30 minutes, usable once:

```sh
./bin/hospital directory invite -config hospital-a.yaml -name D
# invitation for D, valid until 10:42, once:
# <code>
# Give it to D in person or by phone, never by email.
```

The gateway keeps only a hash of the code's secret and marks it used the
first time. Each invitation writes an audit line (`invite`), never the code.
An expired code, a used one, or one for another name is refused.

**2. On A's authority machine** (never the gateway), a guest certificate for
the key D sent:

```sh
./scripts/enrol.sh guest ~/hospital-keys/A/authority host-d.pub D 10.42.4.1 guest-d.crt
```

Group `guest`, 48 hours at most (`GUEST_LIFE`, 1h to 48h). `sign` cannot give
that group. A's Nebula firewall (`scripts/firewall.sh`) lets a guest reach
**the join door, port 7443, and nothing else**: not 8443, not the screens, not
ping. Hospitals do not reach the join door.

The invitation alone admits nobody: adding D still needs a majority of the
hospitals (#178, #179). After admission D gets a member certificate.

**Authorities made before #180 cannot sign guests:** an authority lists the
groups it may sign, and `guest` was not one of them. In the demo, `make reset`
makes new ones.

## A partner laboratory, pharmacy or clinic

It has no authority of its own. The hospital that sponsors it signs it, with an
address in the sponsor's numbers and its type as the group:

```sh
# on the partner's machine
./scripts/enrol.sh key ~/hospital-keys/labX
./bin/hospital directory keygen -name labX -out ~/hospital-keys
# on the sponsor's machine, with the partner's host.pub
./scripts/enrol.sh sign ~/hospital-keys/A/authority host.pub labX 10.42.1.9 lab labX.crt
```

Then add it to the list as in step 2, with `type: lab`, no `nebula_ca_file` and
`range: 10.42.1.0/24`.

The group is what the firewall reads (#6). The type in the signed list is what
the program trusts. A sponsor could sign any group, so the program never takes
a member's type from its certificate.

## The three founders

Each does step 1 for itself. One person writes `draft.yaml` with all three and
`version: 1` and `rule: majority`, two of the three sign, and every node
imports with `-fingerprint`. Later hospitals: see "Admit a new hospital" in
[directory.md](directory.md).

## How long certificates last

An authority lasts 2 years, a node certificate 1 year. **When one expires, that
member drops off the network.** Check with `nebula-cert print` and sign again
before then.

## Check it

```sh
./scripts/enrol_test.sh    # needs Podman and /dev/net/tun
./scripts/guest_test.sh    # #180: a guest reaches the join door only
```
