# Core 1 demo report

Run 2026-12-12 00:51, on Darwin. Made by `make demo-core` (#10).

## What was cut

- Hospital B whole: its Nebula and its program (`make stop-b`), then back (`make start-b`).
- Lighthouse A's Nebula, which also cut A off. C reached B through lighthouse B alone.

## Measured times

| What | Time |
|---|---|
| three hospitals see each other | 0.3 s |
| A to B, delivered | 0.7 s |
| A sees B unreachable | 3.5 s |
| A keeps 5 messages for B, Waiting | 0.1 s |
| meanwhile A to C, delivered | 1.0 s |
| B reachable again | 6.9 s |
| then the 5 waiting messages delivered | 0.1 s |
| **B's recovery: from make start-b to all 5 delivered** | **9.0 s** |
| C to B over a new tunnel, with lighthouse A down, delivered | 0.6 s |
| C keeps a message for A, Waiting | 7.2 s |
| A's Nebula back: the message delivered | 0.6 s |

## Every step

| Result | Step |
|---|---|
| | **Start the three hospitals (make up)** |
| ok | make up: 80.9 s |
| | **Everyone reaches everyone** |
| ok | three hospitals see each other: 0.3 s |
| | **Exchange a message** |
| ok | A to B, delivered: 0.7 s |
| | **Stop B (make stop-b): Nebula and the program** |
| ok | A sees B unreachable: 3.5 s |
| ok | A keeps 5 messages for B, Waiting: 0.1 s |
| ok | meanwhile A to C, delivered: 1.0 s |
| ok | A's own screens still answer |
| | **Restart B (make start-b)** |
| ok | B reachable again: 6.9 s |
| ok | then the 5 waiting messages delivered: 0.1 s |
| ok | B received each once: 0 lost, 0 duplicates |
| | **Stop a lighthouse: A's Nebula** |
| ok | C to B over a new tunnel, with lighthouse A down, delivered: 0.6 s |
| ok | C keeps a message for A, Waiting: 7.2 s |
| ok | A's Nebula back: the message delivered: 0.6 s |
| ok | A received it once |

## What still worked, what waited

- B down: A and C kept talking; A's own screens answered; A's messages for B waited, then arrived once each.
- Lighthouse A down: C still opened a new connection to B; C's message for A waited, then arrived once.
- Each time starts when the command that cut or restored returned (`make stop-b` itself takes a few seconds),
  and includes how often hospitals check each other (every few seconds) and Nebula's own reconnection.
