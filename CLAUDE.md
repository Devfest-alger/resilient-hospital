# Resilient Hospital: code repository

DevFest Algiers 2026, Challenge 01. One Go program, run as one node per department (hospital A) or one per hospital (B and C), each with its own SQLite database. Hospitals talk over a Nebula mesh, with one certificate authority per hospital, and agree on the shared patient file with Raft. The demo runs in Podman.
What to build lives in `Devfest-alger/hospital-specifications`, summarised in [`spec.md`](spec.md). Where they differ, the decisions of #1 win until #25 updates the specifications. This repository holds the code.

## Workflow: no exceptions

1. **Every change starts from an issue.** No issue, no code. Create one first if needed.
2. **One issue, one branch**, from an up-to-date `main`: `<track>/<issue>-<slug>`.
   Tracks: `network`, `security`, `hospital`, `experience`. Example: `network/4-nebula-ca`.
3. **Never commit or push to `main`.**
4. **One pull request per branch**, with `Closes #<issue>` in its body. Do not mix issues.
5. **The author may review their own pull request.** Claude's own review does not count.
6. **Only a human merges**, after review and green checks. The author may merge it themselves. Squash merge, then delete the branch.

Claude must never push to `main`, merge or approve a pull request, or force-push a shared branch.

### Starting an issue

```sh
gh issue view <n>                    # read all of it, including "Depends on"
git switch main && git pull --ff-only
git switch -c <track>/<n>-<slug>
```

If a dependency is still open, stop and say so. Move the card to `In Progress`, then `In Review` when the pull request opens.

### Before opening a pull request

- Every "Done when" item is met and shown by a command or test.
- The tests ran. Paste the real result; never claim an unrun test.
- The branch contains only this issue's work.

## Security rules

- **Synthetic data only.** Never real patient data, in code, tests, issues or AI tools.
- **Never commit keys, certificates' private keys, tokens or `.env` files.** A leaked key is replaced, not just deleted.
- **Deny by default.** An error while checking access means "denied".
- **Trust nothing a peer says about itself.** Its type and rights come from our signed directory.
- **Never write our own cryptography.** Use standard libraries.
- **Verify the exact bytes received** before decoding them.
- Every security control has a test proving the attack fails.

## Rules of the system

- Local work never waits for another hospital.
- Receiving the same message twice changes nothing.
- Never show something as agreed before it is.
- Nothing medical is deleted. A correction is a new version.

## Language

Plain English. Screens are in French and Arabic. The submitted solution document is in Arabic or English, written by the team.
