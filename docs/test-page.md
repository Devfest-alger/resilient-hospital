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
- **Only from this computer.** Compose publishes the page on `127.0.0.1`. A
  real hospital may set `test_page` on `127.0.0.1` only: any other address is
  refused at start, unless `demo: true`.
- **Known names only.** The page answers only to `127.0.0.1` and `localhost` on
  its own port and those of `test_page_side`. A website that points its own
  name at 127.0.0.1 (DNS rebinding) gets 421, so it cannot read or act.
- **The demo's opt-in, `0.0.0.0`.** Inside the containers the page listens on
  every interface. The perimeter (`perimeter.sh`) closes it on the other
  hospitals' side, and `check_testpage.sh` checks that. **On A's department
  network it stays open:** a browser there gets 421, but a program that forges
  the Host header can read invented notes and send some. Demo only.
- **No other site acts through your browser:** cross-origin requests are
  refused, and actions take JSON only, never a form.
- Plain HTTP, no sign-in: it is a local test tool. Never set `test_page` on a
  real hospital.

## Checks

`./demo/network/check_testpage.sh` after `make up`. Unit tests:
`internal/testpage`, and `TestTheCutSwitch` in `internal/network/peer`.
