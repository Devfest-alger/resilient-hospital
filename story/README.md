# The story (#164)

A scroll story for the judges: how three hospitals stay connected, with the
internet and without it. Scroll, and the map follows the scene. Invented data
only. It needs no backend and no internet: the built page is static files.

```sh
cd story
npm install
npm run dev        # http://127.0.0.1:5174
npm run build      # dist/, open from any web server
```

`?lang=ar` opens it in Arabic; the choice is shared with the screens
(`wasl.language`).

## Where things are

| File | What |
|---|---|
| `src/text.ts` | Every word, French and Arabic. The Arabic is a draft to check |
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
