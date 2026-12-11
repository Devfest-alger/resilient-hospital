# How we work

Issue → branch → pull request → review by the author or a teammate → squash merge to `main`.

| Step | Rule |
|---|---|
| Pick | Take a `Todo` issue whose dependencies are closed. Assign yourself. Move it to `In Progress`. |
| Branch | From fresh `main`: `<track>/<issue>-<slug>`, such as `network/4-nebula-ca` |
| Pull request | Body contains `Closes #<issue>`. Move the card to `In Review`. |
| Review | The author or a teammate reads and runs it. Changes to keys, access or encryption: the security owner too. |
| Merge | By a human, who may be the author. Squash, delete the branch |

- `main` must always start. Fixing a broken `main` comes first.
- A red `dependencies` check means the issue is still blocked: do not merge. After the blocker closes, re-run the check.
- Record a dependency as a "blocked by" link on the issue, not only in its text.
- Keep branches short: aim to merge within half a day.
- Stuck for 30 minutes? Say so in the chat.
- A review waits 30 minutes at most. Then ask in the chat.
