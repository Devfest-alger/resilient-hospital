# The test page (issue #24)

A small page to watch and test three hospitals talking, without the terminal.
**A test tool, not the hospital's screens.** Invented data only.

After `make up`:

| Page | Address |
|---|---|
| A, B, C side by side | http://127.0.0.1:8081/side.html |
| Hospital A / B / C | http://127.0.0.1:8081, :8082, :8083 |

Each page shows the other hospitals (reachable, or last seen), lets you send a
short text, lists sent messages (Waiting, Delivered) and received ones, and
refreshes itself every 2 seconds. The messages are those of #8, the
reachability that of #9.

## The switch

"Cut this hospital's network" makes the program drop all traffic with the
other hospitals: no call out, every connection from them refused, and open
ones (Raft's) closed at their next exchange. Its own command still reaches it.
It only simulates a cut: `make stop-b` / `make start-b` is the real proof. The
page never controls Podman, which would give it the whole computer.

## Configuration (the gateway's network file)

```yaml
test_page: 0.0.0.0:8090          # unset: no page
test_page_side: [http://127.0.0.1:8081, http://127.0.0.1:8082, http://127.0.0.1:8083]
demo: true                       # the switch. Off by default
```

With `demo: false` the switch is absent, and `POST /api/cut` is refused.

## Safety

- **Received text is shown as text.** The page sets it with `textContent`
  only, and its Content-Security-Policy runs no inline script.
- **Only from this computer.** Compose publishes the page on `127.0.0.1`.
  Inside the container it listens on every interface, but the perimeter
  (`perimeter.sh`) closes everything except Nebula on the side of the other
  hospitals: `check_testpage.sh` checks port 8090 is closed there.
- **No other site acts through your browser:** cross-origin requests are
  refused, and actions take JSON only, never a form.
- Plain HTTP, no sign-in: it is a local test tool. Never set `test_page` on a
  real hospital.

## Checks

`./demo/network/check_testpage.sh` after `make up`. Unit tests:
`internal/testpage`, and `TestTheCutSwitch` in `internal/network/peer`.
