# Staff accounts (issue #28)

## Start

On the gateway, once, create the administrator. The password is read from the
input, so it is never in the list of running commands:

```sh
hospital staff init -config gateway.yaml -id admin-001 -name "Invented Admin"
```

Type the password, at least 10 characters, then Enter. **It shows on the
screen while typed.** The administrator then signs in on the gateway's screen
and creates everyone else.

## How it works

- The gateway creates accounts. Each one reaches the departments where the
  person works, through the hospital's feed, with the password's Argon2id hash.
- Each department checks passwords by itself, with every other machine off.
- Only the gateway's events about staff count. A department's are ignored.
- Five wrong passwords: wait 5 minutes on that machine.
- 10 idle minutes lock the screen. What was typed stays. A screen that refreshes
  by itself does not count as activity: only `POST`, `PUT` and `DELETE` do.
- A session ends after 12 hours, a restart, a new password or a disabled account.
- Sign-ins, refusals and account changes go to `audit.db`, in the data folder.

## Protect a new route

Every route that does something goes through `Require`. It refuses by default
and records the refusal:

```go
mux.Handle("GET /api/patients/{id}/results", n.Staff.Require(staff.ReadClinical, handler))
```

Inside, `staff.Signed(r.Context())` says who is asking. Roles and what they may
do are in `internal/staff/roles.go`.

In a screen, use `call(...)` from `web/src/api/client.ts` in place of `fetch`:
it locks the screen when the session has ended.

## Limits

- An account disabled while a department is cut off still works there until it
  reconnects.
- People cannot change their own password: the administrator does it.
- An old password's hash stays in the feed, which never deletes anything.
- A lost administrator password, with no other administrator, needs a restored
  backup (#47).
