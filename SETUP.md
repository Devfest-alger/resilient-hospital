# Set up and run

## You need

| For | Tools |
|---|---|
| Running the demos | Podman, `podman compose`, `make`, `bash`, `curl`, `/dev/net/tun` |
| Building and testing outside containers | Go, the version in `go.mod` |

The first run downloads the base images and Nebula 1.12.0, so do it once with
internet. No `.env` file, database server or external account is needed.

### `podman compose` on Linux

`podman compose` may hand over to Docker's compose plugin. If it says
`Cannot connect to the Docker daemon at .../podman.sock`, start Podman's socket:

```sh
systemctl --user start podman.socket     # "enable --now" to keep it after a reboot
```

### macOS

Run `podman machine init` and `podman machine start` once. Not tried yet for
`make up`.

## Run the three hospitals

```sh
make up
make down
```

`make up` is safe to run again. To start from nothing, run `make down`, delete
the `generated` folders under `demo/`, and remove the volumes whose names start
with `hospital-` (`podman volume ls`). This destroys the demo's data.

Hospital A alone, without Nebula: see the README.

## Test

```sh
make test                    # Go tests
make check                   # the running three hospitals
./scripts/enrol_test.sh      # certificates and who may join
./demo/network/check_test.sh # one demo check, with a fake podman
```

Keys made by the demo are throwaway. For real keys see
[docs/enrolment.md](docs/enrolment.md).
