# How we work

Issue → branch → pull request → review by a teammate → squash merge to `main`.

| Step | Rule |
|---|---|
| Pick | Take a `Todo` issue whose dependencies are closed. Assign yourself. Move it to `In Progress`. |
| Branch | From fresh `main`: `<track>/<issue>-<slug>`, such as `network/4-nebula-ca` |
| Pull request | Body contains `Closes #<issue>`. Move the card to `In Review`. |
| Review | Someone else reads and runs it. Changes to keys, access or encryption: the security owner too. |
| Merge | By a human, squash, delete the branch |

- `main` must always start. Fixing a broken `main` comes first.
- Keep branches short: aim to merge within half a day.
- Stuck for 30 minutes? Say so in the chat.
- A review waits 30 minutes at most. Then ask in the chat.
