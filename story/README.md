# The simulation (#164)

For the judges: how three hospitals stay connected, with the internet and
without it. Invented data only. It needs no backend and no internet: the built
page is static files.

- **Simulateur** (the default): a sandbox in the spirit of Packet Tracer.
  Start from a template, add departments, hospital networks and hospitals,
  draw links, stop machines, cut links, send requests and share entries, and
  watch what the real system does: queues beside the machine that is waited
  for, retries, "appelez" after a minute, agreement at a majority.
- **En direct** (`?view=live`, #121): the real demo through the simulator
  (`cmd/simulator`): the same map, fed by its setup and live events, with
  buttons that stop, start, cut and restore the real containers. The
  simulator serves the built page: see `docs/simulator.md`, "The screen".
- **Visite guidée** (`?view=tour`): the scroll story; the map follows the
  scene.

```sh
cd story
npm install
npm run dev        # http://127.0.0.1:5174
npm test           # the rules of the sandbox
npm run build      # dist/, open from any web server
```

`?lang=ar` opens it in Arabic; the choice is shared with the screens
(`wasl.language`).

## Where things are

| File | What |
|---|---|
| `src/sim/model.ts` | The sandbox's network: machines, links, packets, routing, what a link may join |
| `src/sim/engine.ts` | The rules over time: hops, queues, retries, delivery once, answers, agreement |
| `src/sim/engine.test.ts` | The rules, tested: queue and drain, "appelez" at one minute, A cut off, no relaying |
| `src/sim/templates.ts` | Three hospitals, pharmacy down, internet cut, one hospital, empty |
| `src/sim/Canvas.tsx`, `Sandbox.tsx` | The canvas and the panels around it |
| `src/sim/text.ts` | The sandbox's words, French and Arabic |
| `src/live/model.ts` | The Live tab: the simulator's setup and events, turned into the map |
| `src/live/Live.tsx`, `src/live/text.ts` | The Live tab's screen and words |
| `src/text.ts` | The tour's words, French and Arabic. The Arabic is a draft to check |
| `src/scenes.ts` | What the map shows in each scene: machines down, links cut, messages, labels |
| `src/Map.tsx` | The map: hospitals are circles, departments squares (Figma identity) |
| `src/Stage.tsx` | What stays on screen: scene numbers, banner, map, agreement, outbox |
| `src/App.tsx` | The page and the scroll: the scene in the middle of the window drives the map |

The design system comes from the screens: `../web/src/styles/tokens.css`, the
state shapes and the logo in `../web/src/assets`, imported, not copied.

## Rules

- Every behaviour and timing comes from the code and `spec.md` §5. Times
  such as 14:05 are illustrative.
- "Reduce motion": the moving dots become still arrows; every scene still
  reads.
- A scene is plain data, the same shape the live simulation (#121) can feed
  from the simulator's event stream.
