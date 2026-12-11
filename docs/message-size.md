# Hiding the size of messages (issue #23)

Records travel locked, but their size shows on the network. A 200-byte
"allergy: none" and a 40 KB imaging report would tell a watcher what kind of
record went by. So every record is filled to one of three sizes.

| Content, compressed | Locked content filled to |
|---|---|
| up to 4 KB | 4 KB |
| up to 16 KB | 16 KB |
| up to 64 KB (the largest allowed) | 64 KB, plus 64 bytes for zlib's overhead |

The filling is zeros, added after compression and inside the lock, so it is
hidden and checked like the content. Anything but zeros is refused: a locked
record has one way to be written. Records written before #23 have no filling
and still open.

## File numbers

Headers are readable by every hospital and by a watcher. A counter would tell
how many files a hospital opens and in which order, so file numbers come from
`envelope.NewFileID()`: 128 random bits, like `f-3k9q...`.

## What still shows

- Which hospital sends to which, and when: Nebula addresses.
- How many hospitals a record is locked for: each lock has a fixed size.
- Which of the three sizes a record falls in.

No dummy traffic is sent: it costs bandwidth, and stays out unless it is
measured to be affordable.

## How it is tested

`go test ./internal/envelope` runs: records of 0, 100 and 3,000 bytes that do
not compress give entries of the same length, and so do 5,000 and 12,000,
and 20,000 and the largest allowed; 3,000 and 5,000 differ (three sizes,
not one). Filling that is not zeros, or that hides a second compressed stream,
is refused. A thousand file numbers are all different and never share a
prefix the way counted ones would. Each rule was checked by breaking it in the
code and watching a test fail.
