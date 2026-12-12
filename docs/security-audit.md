# Privacy and security audit (#49)

Mandatory for the submission (specs M5-07, M5-08). For every component and
exchange it gives the six points the brief asks for: the information
touched, who reaches it and why, the risks, the controls, how they were
tested, and the risk that remains. It starts from the specs' table, updated
for what was built: Nebula between hospitals, Podman for the demo, Raft for
the shared file, one sealing key per record.

**Status of each control:**
- **built:** in the running program, tested;
- **library:** written and tested, but not called by the running program yet;
- **not built.**

**Results, dated:**
- unit tests per line: [audit-results.md](audit-results.md), by `./demo/audit/tests.sh`;
- attacks on the three running hospitals: [attacks-results.md](attacks-results.md), by `make attacks`;
- the network checks (`check.sh`, `check_firewall.sh`, `check_testpage.sh`) passed on 2026-12-12, on the demo started by `make reset`.

Invented data only, everywhere. Nobody pastes patient data into an AI tool.

## The table

| # | Component | Information | Who reaches it, and why | Risks | Controls | Tests | Remaining risk |
|---|---|---|---|---|---|---|---|
| 1 | Department node (one per department in A) | Patients of that department | Its staff, to give care; the clerk sees no results; the administrator sees nothing medical | Someone uses another's session; password guessing; a role sees too much | **built:** own account per person, role and department checked on every request (deny by default), lock after inactivity, slow-down after five wrong passwords, a new password ends every session | line 1 | Colleagues sharing a password; a screen left open before it locks |
| 2 | Local database (SQLite, one per node) | Same, on disk | The machine's administrator | Stolen PC or disk | **not built:** disk encryption is an installation requirement (checklist), our program does not check it. Backups are encrypted (line 16) | checklist only | A stolen unencrypted disk is readable |
| 3 | Between departments (hospital network) | Requests, results, events each department needs | The departments named in each event | Listening; a foreign machine joining | **built:** mutual TLS between known machines, each with its own key, pinned by the gateway; plain HTTP refused | line 3; `check.sh`: seven nodes, own keys, no authority key | A machine that is taken over sees what it may already see |
| 4 | Screens (browsers on the hospital network) | Everything a person may see | Staff, signed in | A password read on the network; a page run by another site | **built:** HTTPS from the hospital's own authority, secure cookie, security headers | line 4 | A PC whose browser is controlled by an attacker |
| 5 | Gateway | All the hospital's agreed entries; its signing and sealing keys | The administrator, with no medical screens | Theft of the keys | **built:** key files readable by the program only, refused otherwise; sealing keys turn every week and old ones are destroyed; the key is split in parts held by different people (any two rebuild it) | line 5 | Whoever controls the gateway can act as the hospital until it is removed from the list |
| 6 | Between hospitals (Nebula + peer port) | Sealed entries, messages, reachability | Hospitals in the signed list | A false hospital; a pharmacy acting as a hospital; floods | **built:** Nebula with one authority per hospital; firewall opens port 8443 to the `hospital` group only; on top, the peer port accepts only keys in the signed list (TLS 1.3), with limits per hour and per connection | line 6; attack 2; `check.sh`, `check_firewall.sh` | Peers see which hospitals talk, and when |
| 7 | Signed list of hospitals | Who is a hospital, its keys, its Nebula authority | Every hospital reads it; a majority of the hospitals must sign a change | A forged or old list; a stolen key vouching for itself; one hospital admitting another alone | **built:** a majority of the trusted list's hospitals sign (2 of 3, 3 of 4), a newcomer never signs its own admission, version only goes up, a hospital whose key changes cannot sign; a new list is an agreed entry, so every hospital takes the same list at the same position, and every proposal is audited | line 7; attack 6; "Agreed list" | A majority acting together can change the list |
| 7b | Invitation and guest certificate (#180) | A new hospital's name; a single-use secret | An administrator on the gateway makes it; the newcomer redeems it once | A stolen, replayed or forged code; a guest reaching patient data | **built:** signed by the inviting hospital, 30 minutes, for one name, used once (atomic), only a hash stored, audited without the code; guest certificate 48 h at most, group `guest`, Nebula lets it reach the join port only | "Invitation"; `scripts/guest_test.sh` | Someone holding a valid code in its 30 minutes can ask to join under that name; admission still needs a majority |
| 7c | Join door and approvals (#181) | A newcomer's public keys and Nebula authority; the draft list | A guest (the door); each hospital's administrator (approval) | A flood of requests; a private key sent by mistake; a door that slips another change into the draft; a forged approval | **built:** guest-only port, 16 KiB and 6 a minute, code checked first and used once, public fields only; an approver checks the fingerprint it received and that the draft is its list plus one hospital; a signature counts only for its caller's own key; proposed only with a majority | "Join"; `demo/network/check_join.sh` | The door's rate limit is shared by all guests: one guest can delay others for a minute |
| 8 | Shared entries (Raft agreement) | Sealed records: the content is hidden, the header shows file, type, author's hospital, time | All hospitals store them; only receivers open them | A changed entry; a replay; a record read by a hospital without access | **built:** each record signed and checked on its exact bytes; its own key, locked (HPKE) for each receiver; same bytes keep one position; entries padded to hide their size | line 8; attacks 3, 4, 5; `check_agree.sh`, `check_shared.sh` | Headers show who writes to which file, and when |
| 9 | Access to a shared file | Who may open a patient's shared file | A doctor of a hospital with access gives it; the creating hospital's backup always has it | Access given too widely; a read without access | **built:** only a doctor shares or grants, each grant is an agreed and recorded entry; a refused read is written to the audit | line 9; attack 1 | What was read cannot be unread; a removed hospital keeps older records |
| 10 | Finding a patient by NIN | A code computed from the NIN, in headers | Hospitals, to find the same patient | A dishonest hospital tries many numbers | **built:** the code is an HMAC with a key shared only by hospitals, so outsiders cannot compute it | line 10; review | A hospital inside the network can still try numbers |
| 11 | Paper record (printed code) | Transfer information | The receiving hospital | Lost or copied paper | **not built:** the printed code's text is open work (#46, PR #110) | none | The printed text is readable, as today |
| 12 | Courier bundles (files carried while cut off) | Sealed messages for one hospital | The destination; the carrier sees only ciphertext | A changed, replayed or misaddressed bundle; a crash by bad input | **built:** signed bundle, each message locked for the destination, strict decoding and size limits before reading, receipts, nothing deleted without a valid receipt | line 12 | A lost device delays messages, it does not reveal them |
| 13 | Incoming records (waiting area) | Partner results and courier records before they reach a file | A person decides | A wrong national number merging two patients | **built** for partner results and courier bundles: nothing reaches a file until a person links it; a mismatch stays held; an audit failure leaves it held | line 13; attack 8 (package test: no clinic-referral route yet) | A person may link the wrong patient |
| 14 | Emergency access | A short summary, when the patient's hospital cannot be asked | A doctor, with a reason | Abuse of emergency access | **library:** reason required, summary only, limits, alert and log, rules that fail closed. Not yet called by the running program | line 14 | Not usable in the demo yet |
| 15 | Audit | Who did what, each read of a patient included, refusals included | The administrator; every hospital holds the others' checkpoints | Deleted or changed lines | **built:** each read of a patient's data is written, with its reason, before the data is sent (no line, no read); each line holds the previous line's fingerprint, the program cannot edit or delete, checkpoints are agreed between hospitals and compared | line 15; attack 7 | Lines written after the last checkpoint, on a disk the attacker controls |
| 16 | Backup | Everything on one node | The administrator | A stolen copy; a forged archive | **built:** encrypted with a key apart from the data; tampered, forged or wrong-key archives refused; never restored over data | line 16 | Loss of the backup key loses the backup |
| 17 | Partner access (laboratory, pharmacy) | Requests addressed to that partner | That partner, for one kind of work | Looking at other patients; forged results | **built:** grant per kind of work and patient, signed results that wait for a person, every action audited | line 17 | The partner's own security |
| 18 | Test page (demo only) | Invented notes between hospitals | Whoever uses the demo computer | Another site acting through the browser; the page left on in a real hospital | **built:** text only, CSP, cross-site refused, known host names only, refuses to start outside 127.0.0.1 unless `demo: true` | line 18; `check_testpage.sh` | On A's department network, a program that forges the host name can use it (demo only) |
| 19 | Demo on the team VPS | Invented data; invented accounts | Anyone on the internet reaches the sign-in page | A public sign-in page; the deploy key | **built:** the app's own sign-in; the deploy key runs one forced command only. Public Nebula lighthouse and relay: they see encrypted traffic only | review (deploy/vps) | Invented accounts' passwords are on the VPS; never real data there |
| 20 | AI tools used for coding | Our code and invented data | The tool's company | Real data pasted by mistake | **built (rule):** forbidden by our rules, invented data only | review | Human error |
| 21 | Open-source libraries | All data passing through them | None directly | A faulty library | **built:** few libraries, fixed versions, known-vulnerability scan in CI and here | line 21 | Unknown faults |

**Safe from the maker:** our program sends nothing to us. There is no remote
access and no usage tracking.

## What failed or is missing, said plainly

- **2, disk encryption:** not checked by the program.
- **11, paper record:** not built.
- **14, emergency access:** tested library, not in the running program.
- **13, attack 8:** the waiting area runs in the program, but no route
  receives a clinic referral, so the attack runs as a package test.
- **8 and 9:** a hospital that was allowed to read keeps what it read; headers
  show who writes to which file, and when.

## Law 25-11 and the crypto order

Each article of law 25-11, and the crypto equipment order of 13 October 2024,
mapped to these lines, tests and limits: [law-25-11.md](law-25-11.md). Two
findings:
- **41 bis 3:** each read of a patient's data is logged with its reason (#169).
- **The crypto order:** may require each hospital to deposit its encryption
  keys with the authority.

## How to repeat the tests

```sh
./demo/audit/tests.sh   # unit tests per line, dated: docs/audit-results.md
make up && make attacks # the eight attacks: docs/attacks-results.md
```
