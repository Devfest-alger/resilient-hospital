# Carrying records by hand (issue #111)

When the network between two hospitals is down, records can travel on a
device: a USB stick, a phone, a person. The device carries a **bundle**. It
cannot read the records in it, and it cannot change anything in it without the
receiving hospital refusing the whole bundle.

The code is `internal/courier`. It writes no cryptography of its own: the
bundle is signed with the code that signs entries (`envelope.SignBundle`,
under its own label), and every record inside is an entry exactly as
`envelope.Seal` made it, locked for its receivers.

## The format

A bundle is a COSE_Sign1 message, signed by the sending hospital with its
signing key from the [signed list of hospitals](directory.md). The key ID is
the sending hospital's name. Its payload is CBOR, written one way only
(core deterministic encoding):

| Key | Holds |
|---|---|
| `h` | the header, below |
| `e` | 1 to 128 entries, each the exact bytes `envelope.Seal` returned |

| Header field | Meaning |
|---|---|
| `version` | 1 |
| `bundle_id` | chosen by the sender, unique per sender |
| `sender` | the hospital that signed the bundle |
| `destination` | the only hospital that takes it in |
| `created`, `expires` | Unix seconds. At most 30 days apart (`envelope.MaxWait`) |
| `copies` | how many devices the sender put the bundle on, 1 to 8 |

A signed bundle is at most 16 MiB. The label
`resilient-hospital/courier-bundle/v1/sign` keeps a bundle's signature from
passing for an entry or a key announcement, and the reverse.

`copies` lets a sender send the same bundle on two devices in case one is
lost. The first copy to arrive is taken in; every later one is refused as a
replay. The audit line names how many copies the sender made, so a person can
tell an expected spare copy from an attack.

## On arrival

```mermaid
flowchart TD
    raw[bytes from the device] --> size{1. size: 1 byte to 16 MiB}
    size -->|ok| sig{2. signed by a hospital in the list}
    sig -->|ok| head{sender is the signer, destination is us, header valid}
    head -->|ok| exp{3. not expired, not made in the future}
    exp -->|ok| seen{4. Seen: first time for this sender and ID}
    seen -->|ok| entries{5. every entry: envelope.Verify, not expired, locked for us, no repeated ID}
    entries -->|ok| audit[audit line: allowed]
    audit --> q[6. quarantine: held until a person decides]
    size -->|no| rej[sender hears: rejected]
    sig -->|no| rej
    head -->|no| rej
    exp -->|no| rej
    seen -->|no| rej
    entries -->|no| rej
    rej --> log[audit line: denied, with the reason]
```

The order matters:

- **Size first**, on the exact bytes, before anything is decoded.
- **Signature before reading any field.** Nothing in the header is trusted
  until the signature over the exact bytes received holds.
- **Expiry before Seen**, so an expired bundle never fills the replay memory,
  and an ID can be forgotten once its bundle has expired.
- **Seen after the signature**, so a stranger cannot use up a hospital's
  bundle ID by sending a forgery first. IDs are counted per sender, so one
  hospital cannot block another's ID.
- **Every entry before any is held.** One bad entry refuses the whole bundle.
  The bundle's ID is then used up: the sender makes a new bundle.

The sender hears `courier: rejected` and nothing else, whichever check failed.
The reason goes only to the local audit (`Action: courier_bundle`). The audit
line is written before any entry is held; if it cannot be written, nothing is
held.

A good bundle's entries go to the waiting area (#14) with the sending
hospital, entry ID and type from each entry's signed header. Nothing reaches a
patient's file until a person links or creates the patient.

## Threats

| Attacker | Tries to | Stopped by | Test |
|---|---|---|---|
| The courier | change the header (ID, copies, destination) | signature over the exact bytes | `TestChangedHeaderIsRejected` |
| The courier | put another bundle's signature on this one | signature over the exact bytes | `TestSwappedSignatureIsRejected` |
| The courier | change, drop in or repeat an entry | bundle signature; each entry's own signature (`envelope.Verify`); repeated IDs refused | `TestBadEntryRejectsTheWholeBundle` |
| The courier | read the records | each entry is locked for its receivers; the courier holds no key | `internal/envelope` tests |
| The courier | deliver the bundle to another hospital | `destination` is signed and checked | `TestWrongDestinationIsRejected` |
| A replaying courier | deliver the same bundle again, or a second copy | Seen, per sender and bundle ID | `TestReplayedBundleIsRejected` |
| A replaying courier | deliver an old bundle | `expires`, at most 30 days after `created`; entries past their own expiry | `TestExpiredBundleIsRejected`, `TestExpiredEntryRejectsTheBundle` |
| A stranger | sign a bundle with their own key | only keys from the signed list are trusted | `TestUnknownSignerIsRejected` |
| A stranger | sign with a listed key but name another sender | sender must be the signer | `TestUnknownSignerIsRejected` |
| A stranger | send a forgery first to use up a real bundle's ID | Seen runs after the signature | `TestChecksRunInOrder/signature_before_seen` |
| A stranger | crash or slow the reader | size limit before decoding; strict CBOR (no duplicate keys, no unknown fields, no indefinite lengths, no tags, bounded arrays and depth); one encoding only | `TestOversizedBundleIsRejected`, `TestMalformedCBORIsRejected` |
| A stranger | learn which check failed | one generic answer; reasons in the local audit only | every rejection test |
| A hospital removed from the list | keep sending bundles | its key is no longer in the list | `TestRemovedHospitalIsRejected` |
| A listed hospital | push records past a person | entries only reach quarantine | `TestGoodBundleWaitsForAPerson` |

Each check was broken in the code on purpose, and a test went red each time.

## What is not done yet

- **Seen is in memory only.** `MemorySeen` is lost on restart, so a bundle
  replayed after a restart, before it expires, passes Seen. What it carries
  changes nothing: the waiting area keeps one copy per sender and entry ID,
  a record a person already decided stays decided, and an entry ID reused
  with other content is refused. Keeping Seen across restarts needs a table in
  the store; `Seen` is an interface so that table can replace `MemorySeen`
  without changing the receiver.
- **Held records carry no claimed identity yet.** The patient's identity is
  inside the locked content, whose format waits for the shared patient file
  (#41). Until then a person linking a held record must confirm the
  difference (`AcceptDiff`).
- **No transport, no device enrolment.** Writing bundles to a device and
  enrolling devices are #112 and #114.

## How it is tested

`go test ./internal/courier ./internal/envelope` runs the tests in the table,
with invented keys made from public labels, the real signed list, the real
waiting area and the real audit log. Each rejection test checks that the
sender hears exactly `courier: rejected`, that nothing new is held, and that
the audit's last line is denied with the real reason.
`TestChecksRunInOrder` sends bundles that fail two checks and checks the
audit names the earlier one.
