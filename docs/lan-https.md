# HTTPS inside the hospital (issue #16)

Passwords and records must not cross the ward network readable. Every screen
is served over HTTPS, with a certificate authority that belongs to the hospital.

## Set up a hospital (issue #68)

A hospital has **one** authority, whatever its number of nodes. A PC trusts
its `ca.pem` once, and then every node of the hospital opens without a
warning.

```mermaid
flowchart LR
    CA["https ca<br/>ca.pem + ca-key.pem<br/>(USB key, off every node)"] -->|https issue| N1["maternity node<br/>server.pem + server-key.pem"]
    CA -->|https issue| N2["surgery node<br/>its own key"]
    CA -->|ca.pem only| PC["Ward PCs trust ca.pem"]
```

**1. Once, on a machine that is not a node** (an administrator's laptop, then
kept on a USB key):

```sh
hospital https ca -hospital A -dir ./ca
```

| File | What it is | Where it goes |
|---|---|---|
| `ca.pem` | The hospital's authority certificate (public) | Every PC in the hospital |
| `ca-key.pem` | The authority's private key (mode 0600) | **On no node.** It can sign a certificate for any node |

**2. For each node**, with the authority at hand:

```sh
hospital https issue -ca ./ca -names a-maternity,10.0.0.5 -dir ./pki
```

This writes only `server.pem` and `server-key.pem` (mode 0600): the node's
own key, never shared with another node, and nothing of the authority's key.
Copy the folder to the node and set it in `tls:`.

- `-names` lists every DNS name and IP address a browser will type. A name
  that is not listed gives a browser warning.
- Commands never overwrite existing files.
- An authority whose key does not match its certificate, or that has
  expired, issues nothing. A node certificate never outlives its authority.

```yaml
listen: "10.0.0.5:8443"
redirect_listen: "10.0.0.5:8080"   # optional: plain HTTP that only redirects
tls:
  cert: ./pki/server.pem
  key: ./pki/server-key.pem
```

Without `tls`, the program refuses any `listen` address that is not loopback.

**A hospital with one node** (B and C in the demo) can do both at once:
`hospital https init -hospital B -names node-b.local,10.0.0.5 -dir ./pki`
writes all four files. Move `ca-key.pem` off the node afterwards.

### In the demo

`demo/hospital-a/setup.sh` keeps hospital A's authority in the volume
`hospital-a-ca`, which no node mounts, and issues each of the seven nodes its
own certificate inside that node's volume. `make up` checks that all seven
answer through the one `generated/ca.pem`, with seven different keys, and that
no node volume holds `ca-key.pem`.

## Install the authority on a PC

Do this once per PC, with `ca.pem` from a USB key. Never download it over the
network you are protecting.

- **Windows:** double-click `ca.pem` > Install Certificate > Local Machine >
  Trusted Root Certification Authorities.
- **macOS:** open `ca.pem` in Keychain Access, add to System, set Always Trust.
- **Linux (Firefox/Chrome):** Settings > Certificates > Authorities > Import.

## What is enforced

- Plain HTTP `GET` and `HEAD` are redirected to HTTPS. Any other method is
  refused with 403, so a login form is never accepted over plain HTTP.
- Session cookies are `Secure`, `HttpOnly` and `SameSite=Strict`.
- Replies carry HSTS, a content security policy, and no-store caching.
- The camera is allowed for the site only. Browsers allow the camera only on
  HTTPS, which is why the QR scan works from another machine.

## How it is tested

`go test ./internal/lanhttps ./cmd/hospital` runs: two nodes issued from one
authority, with different keys, are both trusted through its `ca.pem` and
refused through another hospital's, and their folders hold no authority key;
an authority with the wrong key or expired issues nothing; a client that
trusts the hospital authority connects; another authority and an unprepared PC are
refused; a tap on the connection sees no password (and, as a control, does see
one over plain HTTP); plain POST is refused.

**Not tested by a command:** "no browser warning on a prepared PC" and "the
camera works from another machine". Check both by hand on a real PC before the
demo, and write the result here.
