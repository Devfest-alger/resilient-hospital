# HTTPS inside the hospital (issue #16)

Passwords and records must not cross the ward network readable. Every screen
is served over HTTPS, with a certificate authority that belongs to the hospital.

## Set up a node

```sh
hospital https init -hospital B -names node-b.local,10.0.0.5 -dir ./pki
```

This writes four files and never overwrites existing ones:

| File | What it is | Where it goes |
|---|---|---|
| `ca.pem` | The hospital's authority certificate (public) | Every PC in the hospital |
| `ca-key.pem` | The authority's private key | **Off the node**, in a safe place. It can sign a certificate for any node |
| `server.pem`, `server-key.pem` | This node's certificate and key (mode 0600) | The node, set in `tls:` |

`-names` lists every DNS name and IP address a browser will type. A name that
is not listed gives a browser warning.

```yaml
listen: "10.0.0.5:8443"
redirect_listen: "10.0.0.5:8080"   # optional: plain HTTP that only redirects
tls:
  cert: ./pki/server.pem
  key: ./pki/server-key.pem
```

Without `tls`, the program refuses any `listen` address that is not loopback.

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

`go test ./internal/lanhttps ./cmd/hospital` runs: a client that trusts the
hospital authority connects; another authority and an unprepared PC are
refused; a tap on the connection sees no password (and, as a control, does see
one over plain HTTP); plain POST is refused.

**Not tested by a command:** "no browser warning on a prepared PC" and "the
camera works from another machine". Check both by hand on a real PC before the
demo, and write the result here.
