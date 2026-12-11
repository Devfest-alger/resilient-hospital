# Core 1 demo report

Run 2026-12-12 00:31, on Darwin. Made by `make demo-core` (#10).

## What was cut

- Hospital B whole: its Nebula and its program (`make stop-b`), then back (`make start-b`).
- Lighthouse A's Nebula, which also cut A off. C reached B through lighthouse B alone.

## Measured times

| What | Time |
|---|---|
| three hospitals see each other | 0.5 s |
| A to B, delivered | 0.4 s |
| A sees B unreachable | 13.0 s |
| A keeps 5 messages for B, Waiting | 0.1 s |
| meanwhile A to C, delivered | 0.4 s |
| B reachable again | 5.8 s |
| then the 5 waiting messages delivered | 0.1 s |
| **B's recovery: from make start-b to all 5 delivered** | **9.3 s** |
| C to B over a new tunnel, with lighthouse A down, delivered | 0.6 s |
| C keeps a message for A, Waiting | 5.3 s |
| A's Nebula back: the message delivered | 2.2 s |

## Every step

| Result | Step |
|---|---|
| | **Everyone reaches everyone** |
| ok | three hospitals see each other: 0.5 s |
| | **Exchange a message** |
| ok | A to B, delivered: 0.4 s |
| | **Stop B (make stop-b): Nebula and the program** |
| ok | A sees B unreachable: 13.0 s |
| ok | A keeps 5 messages for B, Waiting: 0.1 s |
| ok | meanwhile A to C, delivered: 0.4 s |
| ok | A's own screens still answer |
| | **Restart B (make start-b)** |
| ok | B reachable again: 5.8 s |
| ok | then the 5 waiting messages delivered: 0.1 s |
| ok | B received each once: 0 lost, 0 duplicates |
| | **Stop a lighthouse: A's Nebula** |
| ok | C to B over a new tunnel, with lighthouse A down, delivered: 0.6 s |
| ok | C keeps a message for A, Waiting: 5.3 s |
| ok | A's Nebula back: the message delivered: 2.2 s |
| ok | A received it once |

## What still worked, what waited

- B down: A and C kept talking; A's own screens answered; A's messages for B waited, then arrived once each.
- Lighthouse A down: C still opened a new connection to B; C's message for A waited, then arrived once.
- Each time starts when the command that cut or restored returned (`make stop-b` itself takes a few seconds),
  and includes how often hospitals check each other (every few seconds) and Nebula's own reconnection.
