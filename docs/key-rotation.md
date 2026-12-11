# Changing sealing keys every week (issue #20)

A record shared with another hospital is locked for that hospital's
**sealing key**. If one key opened every record ever sent, one stolen key would
open all of them. So each hospital makes a new key every week, and destroys an
old key once no waiting message can still need it.

## The rules

| Rule | Value | Why |
|---|---|---|
| A new key | every 7 days (`KeyLifetime`) | One stolen key opens about one week of records |
| Senders may lock for a key | 14 days after it is made (`KeyAnnounced`) | A hospital cut off for a week can still send to the last key it heard of |
| A message may wait | 30 days (`MaxWait`) | The longest a message may stay unread |
| A key is destroyed | 14 + 30 = 44 days after it is made | Nothing can still be locked for it and unread |

The key in use is never destroyed, however old.

```mermaid
timeline
    title One key's life
    Day 0 : made and announced
    Day 7 : the next key takes over
    Day 14 : senders stop locking for it
    Day 44 : destroyed
```

## Who says which key is current

The hospital signs an **announcement**: its name, its public key, from when and
until when senders may lock for it. The signature uses the hospital's own
signing key from the [signed list of hospitals](directory.md), so:

- nobody else can announce a key in a hospital's name;
- an announcement is never valid for more than 14 days;
- a sender locks only for a key whose announcement holds now;
- an entry signature cannot pass for an announcement, or the reverse: each
  kind of signed message has its own label.

The list itself is not signed again each week: the two-of-three vote is for
who takes part, not for weekly keys.

## Waiting messages are sealed again, not lost

Before a key is destroyed, every message still waiting to be read that needs
it is **resealed**: the hospital opens the message's own key with the old
sealing key and locks it again under the current one. The message, signed by
its author, is never changed (nobody but the author could sign it again). The
new lock is kept next to it, and is tied to that message and that receiver:
moved to another message, it opens nothing.

A message already read is not resealed: what it said is in the hospital's own
database, and its network copy is meant to become unreadable with its key.
That is what limits a stolen key to a few weeks of records.

## Keep the keys apart from the data

The private keys live in their own keyring file, mode 0600, never in the
database. A keyring that others can read is refused.

- Back up the keyring **apart from** the database backups: a stolen database
  backup then opens nothing shared.
- Changes replace the file in one step, so a crash leaves the old keyring or
  the new one, never half of one.
- A destroyed key is wiped from the file. Copies of the file in old backups
  still hold it: delete keyring backups older than 44 days. Blocks left on the
  disk are covered by the operating system's disk encryption (spec section 11).

## What is not done yet

The keyring and announcements are in `internal/envelope`, with tests. Nothing
in the program sends sealed records yet: the shared patient file (#41) and the
queue (#42) will call them. Until then:

- the sealing key in the signed list stays each hospital's first key;
- sending announcements to the other hospitals waits for #42, which will carry
  them like any other message;
- a sender's own queue must not keep a message more than `MaxWait`: past that,
  #42 seals it again for the receiver's current key, with a new entry ID that
  replaces the old one.

## How it is tested

`go test ./internal/envelope` runs:

- **A destroyed key cannot open an old record:** a record is locked for week
  1's key; after destruction, neither the keyring nor the keyring file read
  again can open it, and the file no longer contains the key. This week's key
  never opens last week's records.
- **A message older than the limit is sealed again, not lost:** a waiting
  message is resealed, the old key is destroyed, and the message still opens.
  The new lock opens no other message and no other receiver, and a changed
  byte opens nothing.
- Keys are kept exactly as long as a waiting message may need them, a clock set
  back never brings an old key back, and the keyring file refuses being
  replaced, read by others, or holding bad keys.
- Forged announcements: another hospital's signature, an unknown hospital, any
  changed byte, an entry's signature, a key that is not X25519, more than 14
  days, written the long way.

Each of these was checked by breaking the rule in the code and watching a test
fail.
