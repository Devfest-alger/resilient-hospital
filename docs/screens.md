# Screens (issue #37): plan

Status: **plan, waiting for approval**. No app code until approved.
The product is Wasl / وصل. Invented data only.

## 1. Where it lives and how it ships

- The Vite project sits in `web/`, next to `web.go`. Branch `experience/37-screen-shell`, one pull request, `Closes #37`.
- `vite build` writes `web/dist/`. `web.go` embeds it with `//go:embed all:dist`. It serves `GET /` → `dist/index.html` and `GET /web/` → `dist/`, the same routes as today. Vite `base: '/web/'`.
- **`web/dist/` is committed.** `make build` and CI keep working with no Node and no internet. Building the screens is a separate step: `make web` (`npm ci && npm run build` in `web/`). A check in CI that `dist` matches the sources can come later.
- Routes use the hash (`/#/reseau`). Reloading any screen needs no change on the Go side.
- CSP stays `default-src 'self'`. Fonts are self-hosted from `@fontsource`. There is no inline script and no `<style>` element.
- The vanilla `index.html`, `page.js`, `session.js` and `style.css` go away once the React sign-in and lock screen replace them, in the same pull request.

## 2. Stack (versions checked on 2026-12-11)

| Package | Version | Why |
|---|---|---|
| vite | 8.4 | Build and dev server. Needs Node ≥ 20.19 (here 24.21) |
| react, react-dom | 19.3 | |
| typescript | from the Vite react-ts template | |
| @tanstack/react-query | 5.108 | Polling and cache. `networkMode: 'always'`: the node is on the LAN, so the browser's online/offline events mean nothing here |
| react-router | 8.5 | Hash router, one route per screen |
| @fontsource/schibsted-grotesk, @fontsource/vazirmatn | 5.3 | The Figma fonts: Schibsted Grotesk for French and for data, Vazirmatn for Arabic |
| vitest | 5.1 | Unit tests for state mapping, the API client and dates |

No UI kit and no CSS framework. The design is specific, so plain CSS modules on tokens are shorter than overriding a kit. No i18n library: the texts are the Figma `t/*` variables, typed, in two files.

Dev: `npm run dev` proxies `/api` to a running node, by default the maternity of `demo/hospital-a`: `https://127.0.0.1:18082`, `secure: false` for its local CA. `VITE_MOCK=all` runs every screen with no backend.

## 3. French first, Arabic right to left

- `<html lang dir>` is set by the language switch. Layout uses logical properties (`margin-inline-start`, `inset-inline-end`), so Arabic mirrors with no second stylesheet.
- Arabic UI font Vazirmatn. Numbers, times, NIN, doses and blood groups stay in Schibsted Grotesk, left to right, wrapped in `<bdi dir="ltr">`. Western digits 0–9. Overlines lose their caps tracking in Arabic (`track-caps` 0, caps size 13/18), as the Figma AR mode does.
- Arabic dates are written "11 ديسمبر 2026", with the time in its own node. That avoids the bidi reordering found in round 5c.
- v1 in Arabic: the work list (screen 04). The other screens are French, and their components already take both.

## 4. Design tokens, from the Figma variables

`src/styles/tokens.css` is generated once from Figma collections Primitives, Color, Space and Language, and checked by hand against `ramps-a.json`.

- **Ramps:** neutral, blue, green, amber, red, violet, each 000–1000, one job per step.
- **Semantic:**
  - Page `#FAFAF7`. Surface `#FFF`. Hover `#F2F1EC`. Selected `#E8E6DF`.
  - Text `#141414` / `#2F2E2B` / `#4D4C47`. Border `#DAD8D0`.
  - Action primary `#141414`. Danger `#D52B1E`.
  - Waiting icon `#2440B8`. Success `#13803F`. Warning signal `#F5B800`.
- **Space:** 4, 8, 12, 16, 24, 32, 48. Radius: none (0) on every approved screen.
- **Size:** control 40, row 48, row tall 64.
- **Type** (Figma text styles → CSS classes):

| Style | Size/line | Weight |
|---|---|---|
| Name | 30/36 | 700 |
| Display | 26/32 | 700 |
| Heading | 20/26 | 600 |
| Title | 16/22 | 600 |
| Body | 15/22 | 400 |
| Label, Label strong, Button | 15/20 | 500, 600 |
| Small, Caption, Label small | 13/18 | 400, 500 |
| Data, Data small | 16/20 and 13/18 | 500, 400 |
| Overline, Table head | 11/14, tracking 0.9, caps | 600 |

- **Texts:** `t/referral/*`, `t/banner/*`, `t/record/*`, `t/allergy/*` and `t/identity/temporary` become `src/i18n/fr.ts` and `ar.ts`, with the same keys and a type that fails the build if a key is missing in either language.

## 5. Components (the Figma library "round 5")

| Code | Figma set | Variants |
|---|---|---|
| `TopBar` | Top bar (r4 49:502) | Hospital · department · post, date, clock, person |
| `ConnectionBanner` | 104:909 | Offline (amber), Cannot save (red), Back online (green, stays until "Compris") × FR/AR |
| `StateGlyph`, `StatusLabel` | 103:833, 103:916 | Draft, Queued, Delivered, Accepted, Admitted, Failed, Declined |
| `LastHeard` | 107:869 | Fresh, Stale (> 15 min), Unreachable |
| `ReceivedData` | 107:909 | Fresh, Stale |
| `Receipt` | 107:977 | Delivered, Queued, Failed |
| `QueueItem` | 107:1057 | Queued, Failed, Delivered |
| `Allergy` | 112:952 | Known (+ source), None known, Not recorded, Unavailable |
| `PatientStrip` | 112:1085 | NIN, Temporary |
| `WorkListHeader`, `WorkListRow` | 117:1327, 115:1045 | Default, Hover, Selected × FR/AR |
| `ReferralCard` | 115:1268 | Sender queued/delivered, Receiver delivered/accepted |
| `PeerRow` | 125:1073 | Self, Reachable, Stale, Unreachable |
| `SectionLabel`, `Button`, `Field`, icons | r4 46:536, 47:533, 47:593, 25:* | |
| `Logo` | 108:192, small 109:71 | The SVGs from `design-rounds/logo/` |

The round 5g sets (patient result, record entry, request row, inbox, value, audit, staff) wait for their screens' review.

## 6. Screen order

Each screen is shown in the browser pane at 1366×768 next to the Figma frame, and needs your yes before the next one starts.

One issue, one branch, one pull request each. The API questions are in #84.

| # | Issue | Screen | Figma | Data |
|---|---|---|---|---|
| 0 | #37 | Shell: tokens, fonts, top bar, banner, language, sign-in, lock | 05 Sign in, 128:2032 (not reviewed) | real |
| 1 | #85 | 01 Maternité, outage | 117:107 ✅ | mostly mock, see §7 |
| 2 | #86 | 02 Admission, incoming referrals, network back | 121:219 ✅ | mock |
| 3 | #87 | 03 Network, outbox | 126:735 ✅ | mock |
| 4 | #88 | 04 Work list in Arabic | 128:1723 (not reviewed) | as 01 |
| 5 | #38 | 06–11 | after their review | patients, requests and staff are real |

## 7. API client

`src/api/` has one typed function per route. Every call goes through `call()`: JSON `{data, error:{code, message}}`, an error code turned into FR/AR text, and the screen locked on `locked` / `signed_out`. This is the behaviour the old `session.js` had.

**Real routes:**
- **Session:** sign in, check, keep-alive every 30 s while active, lock, sign out.
- **Patients:** search, detail, register, provisional, confirm, link.
- **Requests:** `box=in|out`, accept / decline / step / done / cancel, with `received` and `call_them`.
- **Stays and beds.**
- **`GET /api/departments/status`:** polled every 1 s, backing off to 15 s while nothing changes.

**Mocked, in `src/api/mock/`:**
- Each mock function has the same signature as the real one it stands for, and a comment naming the issue that will provide the route.
- A page using any mock shows a small "Données simulées" tag in the bottom-left corner, which is not in Figma. `?mock=off` hides it for screenshots.

| Mocked | Proposed contract (to agree with the team) | Issue |
|---|---|---|
| Referrals between facilities (screens 01, 02, 03) | `GET /api/referrals?box=in\|out`, `POST …/{id}/accept\|decline\|retry`; states `draft queued delivered accepted declined admitted failed`, `attempts`, `next_try`, `received_at` | #45 |
| Network status (banner, screen 03) | `GET /api/network/status` → `[{facility, kind, self, reachable, last_heard, queued, failed}]` | #9 |
| Blood group, allergies | patient `blood_group`, `allergies: {state: known\|none\|not_recorded\|unavailable, items[], source}` | #32, #41 |
| This node's facility and post | `GET /api/node` → `{hospital, department, post}` | none yet |

## 8. Connection states

The rule on every screen: local care always works, the shared file is always consistent, and the screen says which one you are looking at.

| Banner | When | Source |
|---|---|---|
| none | everything answers | |
| Offline, amber: "Mode hors ligne depuis 14:05" + "Envois en attente (n)" | no other facility reachable (network status) or a sibling department unreachable (`departments/status`) | real for departments, mock for facilities |
| Cannot save, red: "Enregistrement impossible sur ce poste" | the page cannot reach its own node (`call` fails with `offline`) | real |
| Back online, green, stays until "Compris" | change from offline to reachable | real for departments |

- **"Last heard":** fresh, stale after 15 min, or unreachable, from `last_heard` / `unreachable_since`.
- **Referral states:** Brouillon, En attente d'envoi, Délivré, Accepté, Refusé, Admis, Échec d'envoi.
  - When the screen shows a backend **request** (between departments) rather than a referral, it maps this way: `received=false` → Queued; `received=true, requested` → Delivered; `accepted / in_progress / done` → Accepted; `declined` → Declined; `call_them` → Failed, with "Non reçu. Appelez le service."
- **Shared-file labels:** "Dans cet hôpital seulement", "En attente d'accord", "Confirmé par les hôpitaux", "À vérifier", "Refusé" (Screens.md, M3-08). The r5 library has no set for them yet (only the hidden r4 `label/*`). Raft is not built yet either (#39). They come with the shared-file screen, from a Figma set that is still to be made.

## 9. Gaps to raise with the team

1. **Two product bases.** The approved screens 01–03 follow PRD v0.1: referrals between facilities, an outbox, 7 states. The backend follows `spec.md`: requests between departments, a shared file through Raft. Screens 01–03 run on mocks until #45 and #9 exist, or until the team picks one model.
2. Contracts in §7: referrals, network status, allergies and blood group, `/api/node`.
3. The quarantine route (#14, "À décider") and an audit read route (#38).
4. Error codes stay stable. The UI writes its own FR/AR text from them.
5. `web/dist` committed, plus `make web`. This pull request changes `web.go` and the `Makefile` only.

## 10. Tests

- **Vitest:** request → referral state mapping, banner state from status, `call()` error handling, Arabic dates.
- **Visual:** each screen at 1366×768 against its Figma frame, in the browser pane. Arabic at the same size.
- **By hand:** keyboard through the work list, focus visible, `prefers-reduced-motion`, both languages switched on the sign-in screen (the "Done when" of #37).
