#!/usr/bin/env bash
# Gives a hospital, or a partner it sponsors, an identity on the Nebula network.
# A private key is made where it is used and is never sent. Only .pub and .crt
# files travel. See docs/enrolment.md.
#
#   enrol.sh authority <name> <folder>      this hospital's own authority
#   enrol.sh key <folder>                   this machine's key
#   enrol.sh sign <authority folder> <host.pub> <name> <address> <group> <out.crt>
#                  group "-": no group, so no firewall rule lets it in (a relay)
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
image=localhost/nebula:1.12.0
network=10.42.0.0/16                   # the one network every member is on
groups=hospital,lab,pharmacy,clinic
authority_life=17520h                  # 2 years. After that its members drop off
host_life=${HOST_LIFE:-8760h}          # 1 year, unless HOST_LIFE says less

usage() {
  sed -n '6,8s/^# *//p' "$0" >&2
  exit 2
}
fail() {
  echo "enrol: $*" >&2
  exit 1
}
folder() { # makes it if needed, private, and prints its full path
  [ -d "$1" ] || mkdir -p -m 700 "$1"
  (cd "$1" && pwd)
}
private() { # warns when others on this machine can read the key
  case $(ls -ln "$1") in
  -???------*) ;;
  *) echo "enrol: WARNING: others can read $1. Some drives (NTFS, FAT) ignore permissions: use another folder." >&2 ;;
  esac
}
nebula_cert() { # podman options, then --, then nebula-cert arguments
  local opts=()
  while [ "$1" != -- ]; do
    opts+=("$1")
    shift
  done
  shift
  podman image exists "$image" || podman build -q -t "$image" "$here/../spike/nebula" >&2
  # No network: signing needs none. label=disable: read the folders under
  # SELinux without relabelling them.
  podman run --rm --network none --security-opt label=disable "${opts[@]}" "$image" nebula-cert "$@"
}

case "${1:-}" in
authority)
  [ $# -eq 3 ] || usage
  out=$(folder "$3")
  nebula_cert -v "$out:/out" -- ca -name "$2" -duration "$authority_life" \
    -networks "$network" -groups "$groups" -out-crt /out/ca.crt -out-key /out/ca.key
  private "$out/ca.key"
  echo "authority: $out/ca.crt (send this). $out/ca.key stays here, and offline once you have signed."
  ;;
key)
  [ $# -eq 2 ] || usage
  out=$(folder "$2")
  [ ! -e "$out/host.key" ] || fail "$out/host.key already exists"
  nebula_cert -v "$out:/out" -- keygen -out-key /out/host.key -out-pub /out/host.pub
  private "$out/host.key"
  echo "key: $out/host.pub (send this). $out/host.key stays here."
  ;;
sign)
  [ $# -eq 7 ] || usage
  ca=$(cd "$2" && pwd)
  pub=$3 name=$4 address=$5 group=$6 crt=$7
  case ",$groups,-," in *",$group,"*) ;; *) fail "group must be one of $groups, or -" ;; esac
  case "$group" in *,*) fail "one group only" ;; esac
  case "$address" in */*) fail "address without a /, for example 10.42.4.1" ;; esac
  [ -f "$pub" ] || fail "no public key at $pub"
  in=$(cd "$(dirname "$pub")" && pwd)
  out=$(folder "$(dirname "$crt")")
  group_opt=(-groups "$group")
  [ "$group" = - ] && group_opt=()
  nebula_cert -v "$ca:/ca:ro" -v "$in:/in:ro" -v "$out:/out" -- sign \
    -ca-crt /ca/ca.crt -ca-key /ca/ca.key -in-pub "/in/$(basename "$pub")" \
    -name "$name" -networks "$address/16" "${group_opt[@]}" -duration "$host_life" \
    -out-crt "/out/$(basename "$crt")"
  echo "certificate: $out/$(basename "$crt") (send this back)"
  ;;
*) usage ;;
esac
