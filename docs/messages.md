# Messages between hospitals (issue #8)

A message to a hospital that is down waits, then arrives exactly once.
Invented data only.

```mermaid
sequenceDiagram
    participant A as A's gateway
    participant B as B's gateway
    Note over A: the message is saved in the outbox,<br/>with the change that caused it
    A-xB: POST /peer/messages (B is down)
    Note over A: tries again after 1, 2, 4… s, at most 30 s
    A->>B: POST /peer/messages
    Note over B: sender from its key, not from the message.<br/>Already stored? Then nothing changes
    B-->>A: receipt {"id": …, "stored": true}
    Note over A: delivered
```

## Rules

- **Saved first.** A message is written in the outbox of the gateway's
  database, in the same transaction as the change that caused it. A restart
  goes on where it stopped.
- **In order.** Each hospital's messages leave in the order they were written.
  A later one never passes one that waits.
- **Once.** The receiver keeps each message by sender and ID, and answers a
  receipt for a repeat too, so the sender stops. The same message twice is
  stored once.
- **Who sent it** comes from the key that the peer port checked against the
  signed list. A name written in the message is never read.
- **Refused for good:** a message for another hospital, over 64 KB, of an
  unknown kind, or with a bad ID. It becomes `failed`, with the reason, and
  the next ones go on. Anything else (down, unreachable, a key the other side
  does not know yet) is tried again.
- **A hospital removed from the signed list:** its waiting messages become
  `failed`.
- Received messages are never changed or deleted. Sending and receiving are
  written in the audit.

## Try it

On a gateway, beside the running program (invented text only):

```sh
hospital peer send -config config.yaml -to B -text "invented text"
hospital peer messages -config config.yaml
```

In the demo:

```sh
make stop-b
podman exec hospitals-a-gateway /hospital peer send -config /etc/hospital/config.yaml -to B -text "test while B is down"
podman exec hospitals-a-gateway /hospital peer messages -config /etc/hospital/config.yaml   # waiting
make start-b
podman exec hospitals-b-gateway /hospital peer messages -config /etc/hospital/config.yaml   # received once
```

Received text is printed quoted, so nothing it holds acts on the terminal.

## In code

```go
id, err := queue.Enqueue(ctx, tx, "A", "B", queue.KindNote, []byte("invented"), time.Now())
```

A new kind of message is accepted once the receiver lists it in `Queue.Kinds`,
with a handler that runs in the same transaction as storing it.

## Limits

- Receipts are plain, not signed yet.
- No screen yet: the test page (#24) and the network status (#9) will show the
  outbox.
- Shared record entries are agreed through Raft (#39), not sent here.
