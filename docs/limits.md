# Limits on what one hospital can ask (#21)

A hacked or broken hospital must not be able to flood the others or read them
out. Every request to the peer port goes through the same checks.

## Requests per hour

- **3600 an hour per hospital**, to each hospital it calls. That is one a second,
  the fastest loop a working hospital has (the agreement catching up, the queue
  trying again). In the demo a hospital made at most 3 an hour, also while
  another one was stopped and started.
- **Counted by the name the signed list gives to the caller's key.** Not by
  address, and not by the name the caller announces. A hospital cannot get a new
  hour by changing its address, and cannot spend another hospital's hour by
  announcing its name: that is refused before it is counted.
- **Above the limit** the answer is `429 Too Many Requests`, with `Retry-After`
  in seconds. The hour is a rolling one: a request is forgotten an hour after it
  was let in. A refused request is not counted, so asking again does not make
  the wait longer.
- **Logged**, with the hospital's name, the limit, how long to wait and how many
  were refused. A hospital that keeps asking is logged once a minute, so a flood
  cannot fill the disk with log lines.
- **Nothing is lost.** The sender's queue tries a message again after a `429`
  (`docs/messages.md`).

## Size

- A message is at most 64 KB. The receiver reads at most that much plus a little
  for the envelope, then answers `413` and stops reading. In the test a body of
  256 MB made the receiver take 864 KB, which is what the network buffers held.
- An entry for the agreement is limited the same way (`docs/agreement.md`).

## Text

- A received note is kept exactly as it came, as bytes. It may hold `<script>`,
  which is only text.
- Control characters (an escape code that would move or clear a terminal) are
  refused when the note arrives.
- The program prints a note quoted (`hospital peer messages`). A screen that
  shows a message must show it as text too.

## What it does not cover

- **Raft connections** are not requests on the routes above. They are not
  counted, so a hacked hospital can still open many of them.
- The counts are in memory. They start again when the gateway restarts.
- The limit is the same for every route. A hospital that can read cannot be told
  from one that reads too much until the shared file exists (#41).

## Tests

`internal/network/peer/quota_test.go` and `internal/network/queue/limits_test.go`.
