# The demo on the team VPS (#133)

After the `checks` workflow passes on `main`, `.github/workflows/deploy.yml`
sends the code to the VPS, which runs `demo/up.sh` unchanged.

| Hospital | Address |
|---|---|
| A | https://a.hospital.158-220-96-3.sslip.io |
| B | https://b.hospital.158-220-96-3.sslip.io |
| C | https://c.hospital.158-220-96-3.sslip.io |

The app's own sign-in protects each site (invented staff accounts). The
accounts are on the VPS in
`/opt/apps/resilient-hospital/src/demo/network/generated/credentials.md`.

## How it works
- The VPS runs Docker, not Podman. `podman` is a small shim that turns
  the few Podman-only commands into Docker's and gives new volumes and
  copied files to the program's user (65532), as rootless Podman does.
- `compose.vps.yaml` adds each gateway to the VPS's `web` network, so the
  shared Caddy reaches it. Caddy checks each hospital's own authority.
  Edit the shared Caddyfile in place (`tee`, not `sed -i`): Caddy mounts the
  file itself, so a replaced file is not seen until Caddy restarts.
- `deploy-remote` is the only thing the deploy key can run (a forced SSH
  command). It keeps `generated/` (keys, accounts) between deploys. It is
  installed by hand at `/opt/apps/resilient-hospital/bin/`.
- The VPS's other apps and the Caddy setup are shared: never restart them
  from here.

## Start again from nothing
On the VPS: `cd /opt/apps/resilient-hospital/src && sudo env PATH=/opt/apps/resilient-hospital/bin:$PATH VPS_COMPOSE=/opt/apps/resilient-hospital/bin/compose.vps.yaml ./demo/reset.sh`,
then run the deploy workflow by hand (Actions, deploy, Run workflow).
