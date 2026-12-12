# The courier outbox and receipts (issue #112)

When a hospital stays cut off, the messages waiting for it (#8) are also
copied into [courier bundles](courier.md) that a device can carry. The
destination signs a receipt, which travels back the same way. The receipt
removes the bundle from the outbox. Invented data only.

The code is `internal/courier` (`outbox.go`, `receipt.go`, `messages.go`,
`seen.go`, `copies.go`) and `hospital courier` in `cmd/hospital/courier.go`. It writes no
cryptography of its own: entries are sealed with `envelope.Seal`, bundles
signed with `envelope.SignBundle`, and receipts signed with
`envelope.SignReceipt`. A receipt has its own label,
`resilient-hospital/courier-receipt/v1/sign`, so it never passes for a
bundle, an entry or a key announcement, and none of them passes for a receipt.

```mermaid
sequenceDiagram
    participant A as A's gateway
    participant D as Device
    participant B as B's gateway
    Note over A: B unreachable (#9) for a round:<br/>waiting messages copied into a bundle
    A->>D: hospital courier export (in transit)
    D->>B: hospital courier receive
    Note over B: bundle checks (#111), then each message<br/>stored once in the inbox, by sender and ID
    B->>D: receipt signed by B
    D->>A: hospital courier confirm
    Note over A: receipt checked, audit line,<br/>bundle bytes deleted, messages delivered
```

## Decisions

- **What goes in a bundle.** The messages of the outbox of #8 that wait for
  the cut-off hospital. Each one is sealed as an entry of type `message`,
  locked for the destination only, with the message's ID as the entry's ID.
  The courier cannot read it. Nothing else is bundled yet: shared file
  entries go through agreement (#39), and #42 decides how they wait.
- **When.** Every 30 seconds the gateway asks the network status (#9) which
  hospitals are unreachable, and bundles what waits for each. It waits one
  round after starting, so the status has checked everyone first. A message
  is in at most one live bundle (neither delivered nor expired) at a time.
  A short cut of 30 seconds is enough to make a bundle. That costs little:
  the bundle simply expires if nobody carries it.
- **The message also stays in the outbox of #8.** Whichever way arrives first,
  the receiver stores it once. Both ways go through the same code
  (`queue.Accept`), keyed by sender and message ID. So delivery by Nebula and
  by courier gives no duplicate, and the audit says "received" once.
- **The sender of a carried message** is the hospital that signed its entry,
  checked against the signed list. A name written in a field is never used.
- **Lifetime.** A bundle expires after 7 days. Each entry inside expires at
  the same time. An expired bundle is never handed to a device and is refused
  on arrival (#111). The messages it carried, if still waiting, go into a new
  bundle.
- **Copies.** A bundle says it may go on 2 devices, the default #114 plans.
- **Receipt.** The destination signs a receipt once it took the bundle in. It
  holds the bundle ID, the sender, the destination, the SHA-256 of the signed
  bundle exactly as it arrived, and when. It is CBOR written one way only, at
  most 4 KiB.
- **A receipt is taken only when, in this order:** its size is within 4 KiB;
  it is signed by a hospital in the signed list as it is now (a removed
  hospital is refused); the signer is the destination it names; the sender it
  names is this hospital; the bundle is in this outbox; the bundle was made
  for the signer; the fingerprint is the bundle's. A hospital can never
  confirm a bundle that was not made for it.
- **What a receipt does.** The audit line is written first (`Action:
  courier_receipt`). If it cannot be written, nothing changes. Then, in one
  transaction, the bundle's bytes are deleted, its state becomes
  `delivered`, and the messages it carried become `delivered` in the outbox
  of #8, so they are not sent again over Nebula. A short line stays, so the
  status can show "delivered". The database refuses to remove a bundle's
  bytes in any other state.
- **A receipt twice** changes nothing: no new line, no new time. A changed or
  wrong receipt is refused with `courier: rejected`, and the reason goes to
  the local audit.
- **A lost receipt.** The destination keeps the receipt it signed beside
  the bundle's Seen row (`courier_seen`), with the SHA-256 of the exact
  bytes. A device that brings the same bytes again, before they expire and
  while their sender is still in the signed list, gets the same receipt back.
  Nothing is taken in again and no audit line is written. Other bytes under
  the same bundle ID are refused as a replay.
- **Taking in cut short.** If taking in fails after the Seen row was written
  (a message could not be stored, the receipt could not be kept), the exact
  same bytes may try again until a receipt is kept. Messages are stored once
  by sender and ID, so the second try stores nothing twice. A bundle taken in
  by `Receive` (#111, no receipt) is a replay for `Accept`.
- **Seen is kept in the database** (`courier_seen`), so a bundle replayed
  after a restart is still refused. Rows go once their bundle expires.
- **Deleting from couriers.** `hospital courier export` writes each bundle as
  `<id>.bundle` on the device, never over an existing file, and records the
  path first (`courier_copies`). A valid receipt removes every recorded copy
  that is still a regular file with the bundle's exact bytes. A copy that was
  changed is left alone and the command says so; a device not plugged in is
  checked again the next time the receipt is given.
- **One migration (13), additive.** Five new tables: `courier_bundles`,
  `courier_messages`, `courier_copies`, `courier_parts` (the two halves of a
  64 KB message, too large for one entry), `courier_seen`. Nothing existing
  changes. The way back is to drop the five tables and set `user_version` to
  12; `TestCourierMigrationReverseAndReapply` does it and opens the database
  again.

## Status

| State | Meaning |
|---|---|
| `waiting` | made, no device took it yet |
| `in_transit` | a device took a copy (`hospital courier export`) |
| `delivered` | the destination's receipt was taken; the bundle's bytes are gone |
| `expired` | past its expiry with no receipt. Not stored: worked out when shown |

## Try it

On the gateways, beside the running programs (invented text only):

```sh
# on A, while B is cut off and a message waits for it
hospital courier list    -config a.yaml
hospital courier export  -config a.yaml -to B -dir /media/usb
# on B
hospital courier receive -config b.yaml -in /media/usb/<id>.bundle -out /media/usb/<id>.receipt
# back on A
hospital courier confirm -config a.yaml -in /media/usb/<id>.receipt
hospital courier list    -config a.yaml   # delivered
```

## Threats

| Attacker | Tries to | Stopped by | Test |
|---|---|---|---|
| A listed hospital | confirm a bundle made for another | bundle's destination must be the signer | `TestReceiptNotAddressedToSignerIsRefused` |
| A listed hospital | sign a receipt naming another destination | destination must be the signer | `TestReceiptNotAddressedToSignerIsRefused` |
| Anyone | confirm other bytes under a real bundle ID | SHA-256 of the exact bundle | `TestReceiptNotAddressedToSignerIsRefused` |
| A stranger, or a removed hospital | sign a receipt | key from the signed list as it is now | `TestReceiptFromUnknownOrRemovedHospitalIsRefused` |
| The courier | change a receipt, or play it again | signature over the exact bytes; one encoding; a second receipt changes nothing | `TestReceiptReplayedOrAlteredChangesNothing`, `TestReceiptInAnotherEncodingIsRefused` |
| The courier | pass a bundle off as a receipt, or the reverse | a label for each | `TestReceiptSignature` |
| The courier | deliver an old bundle | expiry; an expired bundle is never handed out | `TestExpiredBundleIsNeverDelivered` |
| The courier | replay a bundle after a restart | Seen in the database | `TestOutboxSurvivesRestart` |
| The courier | take a bundle in twice, once each way (`Receive`, then `Accept`) | a Seen row without the SHA-256 is a replay | `TestBundleTakenInByReceiveIsAReplayForAccept` |
| The courier | get a receipt for changed bytes under a real bundle ID | the stored SHA-256 of the exact bytes | `TestIncompleteAcceptRefusesChangedBundleBytes` |
| A removed hospital | get a stored receipt for its bundle | the bundle is checked against the signed list first | `TestCachedReceiptStillRequiresCurrentSourceMembership` |
| The courier | have a receipt delete a file it put in place of the bundle | only the exact bundle bytes are removed | `TestReceiptDoesNotDeleteReplacedCourierCopy` |
| The courier | read the messages | each is locked for the destination only | `TestBundledMessageIsLockedForTheDestinationOnly` |
| A listed hospital | pass a message off as another's, or for another hospital | sender from the entry's signature; `to` checked | `TestMessagesHolderRefuses` |
| Anyone | remove a bundle unseen | audit first; the database keeps the bytes unless delivered | `TestNothingDeletedWithoutValidReceipt` |

Each control was broken in the code on purpose, and a test went red, except
where noted under "Limits".

## Limits

- **Only messages are taken in from a bundle on the command line.** The
  waiting area (#14) is not open in the program yet, so a bundle with any
  other entry is refused there.
- **Deleting from couriers** only reaches the copies this gateway wrote and
  can see. A copy made by hand, or a device that never comes back, is not
  reached; it expires. Enrolling devices is #114.
- The `message` entry type is allowed by `internal/envelope` for every
  reader. Only the courier holder takes it in; checking what an agreed entry
  may contain is #40.
- If the audit line of a receipt is written but the database then fails, the
  audit says delivered while the bundle stays. The same receipt can be given
  again.
- Two checks are second layers, behind another check that already stops the
  attack, so breaking them alone turned no test red: the size limit on a
  receipt (`envelope.VerifyReceipt` has its own), and the check that an
  entry's signer matches the name handed to the holder (the sender is taken
  from the signature anyway).
- A sealing key is read from the signed list. Weekly sealing keys (#20) are
  not used yet.
