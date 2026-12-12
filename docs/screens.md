# Screens: plan

Status: **approved**, updated on 2026-12-11 for the round 6 screens and the backend on `main`. Issue #37 builds the shell. Every screen after that has its own issue.
The product is Wasl / وصل. Invented data only.

The screens follow the backend's model: **requests between departments** (`spec.md`, `docs/requests.md`), and a shared file between hospitals. They do not follow the PRD v0.1 referrals between hospitals; that model is dropped.

Figma file `UTsfeyhKOYt67AGeUFMHIT` starts with "Lisez-moi · guide développeurs" (194:59): page contents, decisions, common rules, error codes, the screen-to-route table (real or simulated) and open questions. Pages: 1 · Fondations, 2 · Composants, 3 · Écrans par parcours, 4 · Fiche d'évacuation imprimée. Foundations section 01 is the request-state table (§8).

## 1. Where it lives and how it ships

- The Vite project sits in `web/`, next to `web.go`.
- `vite build` writes `web/dist/`. `web.go` embeds it with `//go:embed dist`. It serves `GET /` → `dist/index.html` and `GET /web/` → `dist/`. Vite `base: '/web/'`.
- **`web/dist/` is committed.** `make build` and CI keep working with no Node and no internet. Building the screens is a separate step: `make web` (`npm ci`, `npm test`, `npm run build` in `web/`). A check in CI that `dist` matches the sources can come later.
- Routes use the hash (`/#/...`). Reloading any screen needs no change on the Go side.
- CSP stays `default-src 'self'`:
  - Fonts are self-hosted from `@fontsource`.
  - There is no inline script and no `<style>` element.
  - Vite never inlines assets: `data:` images would be blocked.

## 2. Stack (versions checked on 2026-12-11)

| Package | Version | Why |
|---|---|---|
| vite | 8.4 | Build and dev server. Needs Node ≥ 20.19 |
| react, react-dom | 19.3 | |
| typescript | from the Vite react-ts template | |
| @tanstack/react-query | 5.108 | Polling and cache. `networkMode: 'always'`: the node is on the LAN, so the browser's online/offline events mean nothing here |
| react-router | 8.5 | Hash router, one route per screen |
| @fontsource/schibsted-grotesk, @fontsource/vazirmatn | 5.3 | The Figma fonts: Schibsted Grotesk for French and for data, Vazirmatn for Arabic |
| vitest | 5.1 | Unit tests for state mapping, the API client and dates |

There is no UI kit and no CSS framework: plain CSS modules on tokens. There is no i18n library: the texts live in two typed files.

**Dev:**
- `npm run dev` in `web/` proxies `/api` to a running node: `WASL_NODE`, by default `http://127.0.0.1:8080`.
- `VITE_MOCK=all` runs every screen with no backend.

## 3. French first, Arabic right to left

- **Direction:** the language switch sets `<html lang dir>`. Layout uses logical properties, so Arabic mirrors with no second stylesheet.
- **Fonts and data:**
  - The Arabic UI font is Vazirmatn.
  - Numbers, times, NIN, doses and staff numbers stay in Schibsted Grotesk, left to right (`.data`, `<bdi>`), with Western digits 0–9.
  - Overlines lose their caps and tracking in Arabic, as the Figma AR mode does.
- **Dates:** in Africa/Algiers time. Arabic uses `ar-DZ` with Western digits and the Maghreb month names.
- **v1 in Arabic:** the work list (S2d) and the sign-in. The other screens are in French, and their components already take both.

## 4. Design tokens, from the Figma variables

`src/styles/tokens.css` comes from the Figma collections Primitives, Color, Space and Language.

- **Semantic:**
  - Page `#FAFAF7`. Surface `#FFF`. Hover `#F2F1EC`. Selected `#E8E6DF`.
  - Text `#141414` / `#2F2E2B` / `#4D4C47`. Border `#DAD8D0`, control border `#8F8C82`.
  - Action primary `#141414`. Danger `#D52B1E`.
  - Waiting icon `#2440B8`. Success `#13803F`. Warning signal `#F5B800`.
- **Space:** 4, 8, 12, 16, 24, 32, 48. Radius: none (0).
- **Size:** control 40, row 48, row tall 64.
- **Type:**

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
| Overline, Table head | 11/14, tracking 0.9, caps (AR 13/18, no caps) | 600 |

- **Texts:** `src/i18n/fr.ts` and `ar.ts`, with the same keys. A missing key in either language fails the build.

## 5. Components (Figma frame "Composants" 103:810)

Each set's description is readable in Dev mode.

| Code | Figma set | Variants | Built in |
|---|---|---|---|
| `TopBar` | Top bar (49:502, used at 117:108) | Logo, hospital · department · post, date, clock, person | #37 |
| `ConnectionBanner` | 104:909 | Department down, Gateway down, Hospitals unreachable (amber), Cannot save (red), Back online (green, stays until "Compris") × FR/AR | #37 |
| `Button`, `Field` | 47:533, 47:593 | Primary, Secondary, Danger, Ghost | #37 |
| `Logo` | 108:192 | The SVG from `design-rounds/logo/` | #37 |
| `RequestStatus` | Request status 156:1199 | See §8 | #85 |
| `FileStatus` | File status 155:1268 | Shared-file labels | S6 |
| `BedStatus` | Bed status 166:4064 | Free, Used, To clean, Closed | S5 |
| `LastHeard` | 107:869 | Fresh, Stale (> 15 min), Unreachable | #87 |
| `Allergy` | 112:952 | Known (+ who and when), None known, Not recorded | #85 |
| `PatientStrip` | 112:1085 | NIN, Temporary | #85 |
| `WorkListHeader`, `WorkListRow` | 117:1327, 115:1045 | Default, Hover, Selected × FR/AR | #85 |
| `SectionLabel`, icons | 46:536, 25:* | | as needed |

The sets built on referrals are not used. State glyph 103:833 is used only for its Declined cross, in the field error.

## 6. Screen order

The screens sit on page 3 · Écrans par parcours (1:4), one section per flow, numbered left to right. Each section has a "Note dev" with its routes and what is simulated. Frame IDs below stay valid.

| Section | Flow | Screens |
|---|---|---|
| 190:3947 | 01 Connexion | S1, S1b |
| 190:3952 | 02 Arrivée et identité | S3, S18 |
| 190:3957 | 03 Maternité | S4, S14, S12, S2a, S15a, S2d |
| 190:3966 | 04 Laboratoire | S15b, S2b |
| 190:3971 | 05 Pharmacie | S2c, S11 |
| 190:3976 | 06 Radiologie | S16 |
| 190:3980 | 07 Chirurgie et relève | S17, S13b |
| 190:3985 | 08 Lits et sortie | S5, S13 |
| 190:3990 | 09 Transfert | S6, S7a, S7b, S8 |
| 190:3997 | 10 Réseau et administration | S9, S10a, S10b |

Each screen is shown in the browser pane at 1366×768 next to its Figma frame, and needs a yes before the next one starts. One issue, one branch, one pull request each.

| # | Issue | Screen | Figma | Data |
|---|---|---|---|---|
| 0 | #37 | Shell: tokens, fonts, top bar, banner, language, S1 sign-in, S1b lock | S1 156:2533, S1b 159:2784 | real, `/api/node` mocked |
| 1 | #85 | S2a Work list, maternity | 156:2448 | real requests |
| 2 | #86 | S2c Pharmacy and S2b Laboratory: a department receives requests and decides | 156:2652, 156:2612 | real |
| 3 | #87 | S9 Network view and agreement queue | 156:2488 | departments real; other hospitals, held entries and the queue mocked |
| 4 | #88 | S2d Work list in Arabic | 156:2516 | as S2a |
| 5 | #38 | S3 Find, urgent arrival · S4 Patient · S5 Beds · S10b Staff · S11 Stock | 156:2558, 156:2587, 167:3372, 156:2723, 168:3122 | real, with the mocks in §7 |
| 6 | #38 | S10a Audit | 156:2694 | mocked until a read route exists |
| 7 | #41, #45, #46 | S6 Shared file · S7a Transfer, ask and confirm · S7b Transfer, agree at B · printed form · S8 Receive at B | 169:4305, 163:2928, 156:2468, 165:59 / 165:154, 166:2826 | mocked until their routes exist |

**Drafts, not reviewed: do not build yet.** S12–S18 (round 6b) give a screen to the backend features that had none. They wait for the user's review, then get their own issues. All use a list column of 806 px and a detail column of 560 px, built from existing components only (Section label, Field, Button, Request status, Inbox row 133:1125, State glyph, Bed status).

| Screen | Figma | Who | Routes and rules |
|---|---|---|---|
| S12 New request | 184:3323 | doctor | `POST /api/requests`. The kind picks the department; only a handover asks for `to`. Allergies shown as "Part avec la demande". Without `request.create` the button is disabled: "Votre rôle ne permet pas de créer une demande : réservé aux médecins." |
| S13 Discharge | 184:4543 | doctor of the responsible team | `POST /api/stays/{id}/discharge {decisions}`. On 409 `decide`, each open request in `data` is a row with Garder / Annuler; "Confirmer la sortie" stays disabled until every row is decided. The bed then becomes `to_clean` |
| S13b Handover | 184:4728 | nurse (`handover.accept`) | `box=in`, kind handover. Note: done, watch, medicines, next_check. `POST …/accept`, or decline with a reason |
| S14 Birth and cupboard | 184:4861 | nurse | `care {kind: birth, children[{born_at, sex, weight_grams}]}` with "+ Ajouter un enfant"; `care {kind: medicine}` (needs `medicine.give`); `GET /api/stock?location=maternity` |
| S15a Specimen | 185:3551 | nurse (`specimen.collect`) | `POST …/specimen {number, collected_at, collector}` |
| S15b Result entry | 185:3680 | lab_technician | `…/step {received}`, `…/result {values[{test, value, unit}]}` (one row of three fields per value), `…/decline {reason}` ("Tube refusé…") |
| S16 Radiology | 186:3733 | radiology_staff | Inbox and a slot list per room from `/schedule {room, start, end}`; steps arrived, performed; `/report {conclusion}`, `PUT /report/image` (one PNG or JPEG, 2 MB), `/report/release` |
| S17 Surgery | 186:3934 | doctor (surgery) | `/api/rooms` (free, reserved, in_use, to_clean), `/api/rooms/{label}/clean`; `/readiness {checked}`: identity_checked, consent, allergies_read, blood_available, team_present, room_ready; `/start {reason}` is required when an item is missing, as a Danger button |
| S18 Identity | 187:3863 | admission_clerk | Provisional patients (`identity_confirmed: false`); `/confirm` with name_fr, name_ar (right aligned, Vazirmatn), sex, birth_date, nin, hospital_number; `possible_duplicates` with "Lier les dossiers" (`/link`) and "Ne pas lier" (screen only); 409 `exists` opens the existing record |

S6 (169:4305) changed too: shorter share item texts, and the column hugs its content.

## 7. API client

`src/api/` has one typed function per route. Every call goes through `call()`.

**Rules for every call:**
- **Origin:** same origin, with the session cookie. Cross-origin calls are refused.
- **Answers:** every answer is `{data, error: {code, message} | null}`. The screen writes its own French and Arabic text from `code`, never from `message`.
- **Activity:** only `POST`, `PUT` and `DELETE` count as activity.
- **Session end:**
  - After 10 idle minutes, the next call answers `locked` → S1b.
  - Any call can answer `signed_out`: after 12 h, a restart, a password change or a disabled account → S1.
- **No answer:** when the node does not answer at all, `call()` throws `offline` and the red banner shows.
- **Permissions:** every permission is checked on the server. The screen hides what the role cannot do, and still explains a `no_access` answer.

| `code` | HTTP | Screen text (FR) | Where |
|---|---|---|---|
| `wrong` | 401 | Identifiant ou mot de passe incorrect. | Sign in, unlock |
| `wait` | 429 | Trop d'essais : ce poste attend 5 minutes. | Sign in, unlock (after 5 wrong passwords) |
| `locked` | 401 | Écran verrouillé → S1b | All |
| `signed_out` | 401 | Session terminée → S1 | All |
| `no_access` | 403 | Votre rôle ne permet pas cela ici. | All actions |
| `invalid` / `bad_request` | 400 | `message` next to the field, until each case has its own text | Forms |
| `not_found` | 404 | Introuvable sur ce poste. | Detail pages |
| `exists` | 409 | Ce NIN existe déjà. `data` = the patient, with an "Ouvrir" button | Register patient |
| `decide` | 409 | Décidez pour chaque demande ouverte. `data` = the open requests | Discharge |
| `conflict` | 409 | Déjà modifié par quelqu'un d'autre, rechargez. | Staff |
| `too_large` | 413 | Image trop lourde (2 Mo, 4096 px au plus). | Imaging report |
| `error` | 500 | Le poste n'a pas pu enregistrer. → red banner | All |

**Real routes, by screen:**
- **S1, S1b:**
  - `POST /api/session {id, password}` and `GET /api/session` → `{id, name, roles[{role, department}]}`.
  - Keep-alive: `POST /api/session/active` every 30 s while active.
  - `POST /api/session/lock`. Unlocking is `POST /api/session` with the same `id`; `DELETE /api/session` changes the person.
- **S2a, S2d:** `GET /api/requests?box=out` (and `box=in` for handovers), `GET /api/requests/{id}`, `POST /api/requests/{id}/cancel`.
- **S2b:** `box=in`, then `POST …/accept`, `…/specimen`, `…/step {received}`, `…/result`, `…/release` and `…/decline {reason}`.
- **S2c:** `box=in` (medicine, quantity and allergies on the request), `POST …/accept`, `…/dispense`, and `GET /api/stock?location=pharmacy`.
- **S3:**
  - `GET /api/patients?q=` (at most 50 results, never picks one).
  - `POST /api/patients {provisional: true, sex, approx_age}`.
  - `POST /api/patients/{id}/care {kind: arrival, …}` and `POST /api/stays`.
- **S4:**
  - `GET /api/patients/{id}`, `GET /api/patients/{id}/care`.
  - `GET /api/stays`, `GET /api/beds`, `POST /api/requests`.
- **S5:** `GET /api/beds`, `POST /api/beds/{id}/assign {stay}`, `…/state {state}`.
- **S9:** `GET /api/departments/status` → `[{name, reachable, unreachable_since, last_heard}]`.
- **S10b:** `GET /api/staff`, `POST /api/staff`, `POST /api/staff/{id}/disable`.
- **S11:** `GET /api/stock?location=pharmacy`, `POST /api/stock/corrections` (a delivery in is a correction), `POST /api/stock/moves` (refill a cupboard).

**Polling:**
- `departments/status`: every 1 s, backing off to 15 s while nothing changes.
- Work lists: every 5 s while the screen is visible. Polling does not count as activity.

**Mocked, in `src/api/mock/`:**
- Each mock has the same signature as the real function and names the issue it waits for.
- A page using any mock shows a "Données simulées" tag. `?mock=off` hides it for screenshots.

**`VITE_MOCK=all` keeps its data as `node.db` rows**, so screens see exactly what a node sends:

| File | Holds |
|---|---|
| `mock/tables.ts` | One row type per SQLite table of `internal/store/store.go`, with exactly its columns: 0/1 flags, empty strings for "not set", JSON text columns |
| `mock/seed.ts` | The invented rows: staff, patients (`P` + ULID), requests with their `request_events`, stays, beds, care entries, stock moves, rooms. National numbers start with 000000 |
| `mock/read.ts` | Builds every answer from the rows as `internal/hospital` does: the patient join, `details`, `received` from `acks`, `call_them`, duplicates, stock counted from its moves, room states |
| `mock/hospital.ts` | The routes: each writes rows (an event, then the row it changes) and answers through `read.ts` |

Nothing a node works out is typed in by hand: change a row in `seed.ts`, and every answer follows. `mock.test.ts` reads the `CREATE TABLE` statements of `store.go` and fails if a seeded row has a column more or less, so a backend change shows here.

| Mocked | Waits for |
|---|---|
| This node's hospital, department and post (`/api/node`) | #84 |
| Patient blood group | #84, #45 |
| Entries from other hospitals (S4), shared file (S6) | #41, #42, Raft #39 |
| Other hospitals' reachability (S9, banner) | #9 |
| Held incoming entries, "À décider" (S9) | #14 |
| Audit read (S10a) | #38 |
| Transfer, printed form, receiving at B (S7, S8) | #45, #46, QR test #44 |

## 8. States and labels

**Banner** (104:909, from `departments/status` and `call()`):

| Banner | When |
|---|---|
| none | everything answers |
| Department down, amber: "{Service} injoignable depuis 14:05" | one sibling department is unreachable; several give a count |
| Gateway down, amber | the gateway department is unreachable: other hospitals cannot be reached |
| Hospitals unreachable, amber | no other hospital answers (mocked until #9) |
| Cannot save, red: "Enregistrement impossible sur ce poste" | the page cannot reach its own node |
| Back online, green, stays until "Compris" | from any of the above back to none |

**Request status** (156:1199), worked out from `state`, `received`, `call_them`, `cancel_asked` and `step`:

| Backend | Label |
|---|---|
| `requested`, `received: false` | Demandée |
| `requested`, `received: true` | Reçue |
| `call_them: true` (urgent, not received after 1 min) | Non reçue · appelez |
| `accepted` | Acceptée |
| `in_progress` | En cours · {step} |
| `done` | Terminée |
| `declined` | Refusée + `decline_reason` |
| `cancelled` | Annulée |
| `cancel_asked: true` on a started request | adds "· annulation demandée" |

**Steps:**

| Kind | Steps |
|---|---|
| lab | prélevé, reçu au labo, saisi, libéré |
| medicine | préparé, délivré, with "{dispensed} sur {quantity}" |
| imaging | programmé, arrivé, réalisé, compte rendu libéré |
| surgery | programmée, prête, commencée, terminée |
| handover | none: accepted means the responsibility moved |

**Other values:**

| Field | Labels |
|---|---|
| Kind | Analyse, Médicament, Imagerie, Opération, Relève |
| Priority | Urgent, Normal |
| Urgency at arrival | Normal, Urgent, Très urgent |
| Allergies | `unknown` Allergies non connues · `none` Aucune allergie · `known` + items, with who recorded them and when |
| Bed | Libre, Occupé, À nettoyer, Fermé |
| Surgery room | Libre, Réservée, En cours, À nettoyer |
| Stock line | `expired: true` → Périmé, cannot leave; otherwise Disponible |
| Patient | `identity_confirmed: false` → "Identité non confirmée"; `possible_duplicate` → "Doublon possible" |
| Department heard | À l'instant, a time (stale after 15 min), or Jamais entendu |

**Medicines** travel as IDs (for example `oxytocin-5iu`). The screens need an FR/AR name table, which does not exist yet.

## 9. Facts from `main` the screens rely on

- Staff are identified by staff numbers: `staff-NNN`.
- Five wrong passwords give `wait` (429) for 5 minutes.
- A session ends after 12 hours.
- Lab values have no reference ranges: they are recorded, never interpreted.
- Beds have no room.
- Stock has no low level and no movement history.
- There is no `blood_group`, no `/api/node` and no audit read route.

## 10. Gaps raised in #84

Listed on #84 (https://github.com/Devfest-alger/resilient-hospital/issues/84#issuecomment-7628411996):

1. `GET /api/node` → `{hospital, department, post}`.
2. Patient blood group.
3. Network status of other hospitals (#9).
4. Audit read and chain check (#38).
5. Held incoming entries (#14).
6. Shared file and queue (#41, #42), transfer (#45), paper record (#46).
7. Medicine names in French and Arabic.
8. Phone numbers of departments and hospitals, for "appelez".
9. Vital signs and notes after arrival: no care entry kind holds them.

From the S12–S18 drafts, not yet raised on #84:

10. No route to dismiss a possible duplicate, so "Ne pas lier" only hides it on the screen.
11. Surgery room states have no component of their own: S17 reuses Bed status with other words.

From S9 (#87), mocked in `api/network.ts` until the node answers them:

12. Agreement status (#39): who votes, the leader, the last agreed entry and its time, whether this post is up to date.
13. Requests still waiting for each department, as "n en attente" on S9: the node knows from its acks but has no route for it.

## 11. Tests

- **Vitest:** request status mapping, banner state, `call()` error handling, dates in both languages.
- **Visual:** each screen at 1366×768 against its Figma frame, in the browser pane. Arabic at the same size.
- **By hand:** keyboard through the work list, focus visible, `prefers-reduced-motion`, both languages switched on the sign-in screen.

## 12. Building a screen

**Start:** once #96 is merged, branch from `main` as the issue says, then:

```sh
cd web && npm ci
VITE_MOCK=all npm run dev    # every route mocked, no node needed: http://localhost:5173/web/
npm run dev                  # proxies /api to a node at WASL_NODE, by default http://127.0.0.1:8080
```

In mock mode, any id with a password of 10 characters or more signs in; a shorter one answers `wrong`. Add `?mock=off` to the URL to hide the "Données simulées" tag for screenshots.

**Where things go** (`web/src/`):

| Folder | Holds | Already there |
|---|---|---|
| `api/` | One typed function per route, all through `call()`. Types in `types.ts` | `session.ts`, `node.ts` (`departments/status`, `/api/node` mocked) |
| `api/mock/` | `server.ts` answers every route when `VITE_MOCK=all`, from the `node.db` rows of `tables.ts` and `seed.ts` through `read.ts`; `node.ts` for mocks that stay on with a real node | session, departments, node info, every hospital route |
| `app/` | `App.tsx` (router, React Query), `Shell.tsx` (top bar, banner, lock) | |
| `components/<Name>/` | One component per Figma set: `Name.tsx`, `Name.module.css`, tests next to it | Button, Field, TopBar, ConnectionBanner, MockTag |
| `screens/<screen>/` | One folder per screen: the page, its parts, its CSS module | `sign-in/` (S1, S1b) |
| `i18n/` | `fr.ts` and `ar.ts` (same keys, the build fails if one is missing), `dates.ts`, `errors.ts` | |
| `session/` | Sign-in state, idle lock, keep-alive | |
| `styles/` | `tokens.css` from the Figma variables, `base.css` | |

**Steps for a screen:**

1. Read the issue, the Figma frame and its flow section's "Note dev". Use Dev mode for exact sizes; each component set's description says how it is used.
2. Add the API functions and types the screen needs to `api/`. For a route the node has, add rows to `api/mock/seed.ts` and the route to `api/mock/hospital.ts`, built through `read.ts` as the Go code builds it. A value with no route yet goes through `markMock()`, so the tag shows.
3. Add a route to `app/App.tsx` under `Shell` (hash routes, for example `#/requests`).
4. Build the screen in `screens/<screen>/` from tokens (`var(--…)`), never raw colours or sizes. Reuse `components/`; a new Figma set becomes a new folder there.
5. Put every word in `fr.ts` and `ar.ts`. Backend values get their labels from §8, never from the API's `message`.
6. Read data with React Query (`useQuery`, polling as in §7). Change data with `useMutation`, and show nothing as done before the answer comes back.
7. Unit-test any mapping (for example request status, §8) with Vitest.

**Before the pull request:**

```sh
cd web && npm run lint && npm test && npm run build   # build also type-checks
cd .. && make build && make test
```

- Commit `web/dist` with the sources: the Go binary embeds it.
- Screenshot the screen at 1366×768 next to its Figma frame and put both in the pull request. Arabic too where the issue asks.
- Synthetic data only, in mocks, tests and screenshots.
