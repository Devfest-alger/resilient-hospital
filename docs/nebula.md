# Nebula in Podman (issue #3)

**Result:** it works, in rootless Podman, on Linux and macOS. Two containers, each with its
own certificate authority, ping each other by their Nebula addresses.

```mermaid
flowchart LR
    subgraph net["Podman network 10.89.42.0/24"]
        A["spike-a<br/>Nebula 10.42.1.1/16<br/>signed by authority A"]
        B["spike-b<br/>Nebula 10.42.2.1/16<br/>signed by authority B"]
    end
    A <-->|"encrypted tunnel, UDP 4242"| B
```

## Reproduce

You need Podman, `/dev/net/tun`, and internet access for the first build.

```sh
./spike/nebula/ping.sh
```

It builds an image with Nebula 1.12.0 (checksum verified), creates throwaway
keys in a temporary directory, pings both ways, then removes everything.

Success ends with:

```
3 packets transmitted, 3 packets received, 0% packet loss
PASS: rootless=true
```

## Who has run it

| Who | System | Podman | Result |
|---|---|---|---|
| walidozich | Fedora 44, x86_64, SELinux enforcing | 5.8.9 rootless | Pass |
| 01amine | macOS 27.2.1, Apple Silicon (arm64) | 6.2.1 rootless and rootful | Pass, after adding the `ping_group_range` option |

## What each container needs

| Option | Why |
|---|---|
| `--device /dev/net/tun` | Nebula creates a network interface |
| `--cap-add NET_ADMIN` | To configure that interface |
| `--security-opt label=disable` | SELinux otherwise denies access to `/dev/net/tun` |
| `--sysctl 'net.ipv4.ping_group_range=0 0'` | Lets the container use `ping`. Only the test needs it, not Nebula |

Without `label=disable`, Nebula stops with
`Failed to get a tun/tap device: permission denied`, and the audit log shows
`avc: denied { read write } ... tcontext=...:tun_tap_device_t`.

`label=disable` removes SELinux separation for that container only. It is
acceptable for the demo. List it in the security audit.

The log line `Failed to set tun tx queue length: operation not permitted`
appears in rootless mode and does not stop traffic.

## Important: authorities cannot be limited to their own range

We planned to limit each hospital's authority to its own addresses, so that A
could not issue a certificate for one of B's. **That does not work** (Nebula
1.12.0):

| Tried | Result |
|---|---|
| Authority limited to `10.42.1.0/24` signs a host as `10.42.1.1/16` | Refused: outside the limitations of the signing ca |
| Authority limited to `10.42.1.0/24` signs a host in `10.42.2.0/24` | Refused |
| Each authority limited to its `/24`, hosts on their own `/24` | No ping: `static_host_map key is not within our networks` |

A host reaches only the addresses inside its own certificate's network. To
reach every hospital it needs the shared `/16`, which a `/24` authority cannot
sign. The restriction was not tried together with `unsafe_routes`.

**Consequence:** with unlimited authorities, any one of the three can issue a
certificate carrying another hospital's address. A Nebula address alone does not
prove which hospital is calling.

**Decided:** a caller is identified by its keys in the signed list, with mutual
TLS inside Nebula (#7). Nebula only admits machines and carries the traffic.
See [enrolment.md](enrolment.md).

## Linux and macOS

| | Linux | macOS |
|---|---|---|
| Where containers run | On the host | Inside the Linux VM of `podman machine` |
| `/dev/net/tun` | The host's | The VM's |
| Tested | Fedora, rootless | Apple Silicon, rootless and rootful |

On macOS, run `podman machine init` and `podman machine start` first. The first
one downloads a Linux VM: do it before the event.

On macOS in rootless mode, without `ping_group_range`, even `ping 127.0.0.1`
fails with `permission denied (are you root?)`. Nebula itself works.

## If it fails on your machine

1. Run it rootful. Linux: `sudo ./spike/nebula/ping.sh` (not tested). macOS:
   `CONTAINER_CONNECTION=podman-machine-default-root ./spike/nebula/ping.sh`.
2. If the interface still cannot be created, write the error on #3. Replacing
   Nebula with pinned mutual TLS is then a team decision.

## For #5

On the test machine, `podman compose` hands over to Docker's compose plugin.
Check which compose tool each teammate gets before relying on it.
