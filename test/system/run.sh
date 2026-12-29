#!/usr/bin/env bash
# Installs Nodekeep with the real installer on a new Debian 13, and tests it there.
#
#   run.sh vm         in a virtual machine, with a kernel and a boot of its own
#   run.sh container  in a container with systemd, for computers without KVM
#
# The machine has 2 GB of RAM, like a small Raspberry Pi. Nothing on this computer
# changes, and the machine is deleted at the end. NODEKEEP_TEST_KEEP=1 keeps it. Behind a
# proxy that inspects TLS, NODEKEEP_TEST_CA names the file with its certificates.
set -euo pipefail

directory=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
repository=$(cd "$directory/../.." && pwd)
readonly directory repository version=0.0.0-test name=nodekeep-system-test

# https://cloud.debian.org/images/cloud/trixie/. Old builds disappear after some months.
readonly image_build=20261217-2695
readonly image=debian-13-genericcloud-amd64-$image_build.qcow2
readonly image_sha512=95353a3ba8480eb3560ccbb6cff82738d9d0fb066cc30fff9ce8d6978468f8cb82d5b935b8f150d3f481f33dba62be6b2236e7a79111e33569762269867a2e42

die() {
  echo "$*" >&2
  exit 1
}
step() { printf '\n==> %s\n' "$*"; }

mode=${1:-}
[[ $mode == vm || $mode == container ]] || die "Usage: $0 vm|container"

work=$(mktemp -d)
cleanup() {
  local status=$?
  if ((status != 0)); then
    step "The machine after the failure"
    on_machine 'journalctl --no-pager --lines 60 --unit nodekeep-agent; docker ps --all' 2>&1 | tail -n 100 || true
    if [[ -f $work/console.log ]]; then tail -n 20 "$work/console.log"; fi
  fi
  if [[ ${NODEKEEP_TEST_KEEP:-} == 1 ]]; then
    echo "The machine still runs. Its files are in $work."
    exit "$status"
  fi
  if [[ $mode == container ]]; then
    docker rm --force --volumes "$name" >/dev/null 2>&1 || true
  elif [[ -f $work/pid ]]; then
    kill "$(cat "$work/pid")" 2>/dev/null || true
  fi
  rm -rf -- "$work"
  exit "$status"
}

# Packs the programs and deploy/ like a release, for the architecture of the machine.
build_archive() {
  step "Build Nodekeep $version for linux/$architecture"
  local release=$work/release files=$work/files
  mkdir -p "$release" "$files"
  (cd "$repository" && CGO_ENABLED=0 GOOS=linux GOARCH=$architecture go build -trimpath \
    -ldflags "-s -w -X github.com/mbrosenberg/nodekeep/internal/version.Version=$version" -o "$release/" ./cmd/...)
  cp -R "$repository/deploy" "$release/"
  archive=nodekeep_${version}_linux_$architecture.tar.gz
  tar --create --gzip --file "$files/$archive" --directory "$release" .
  (cd "$files" && sha256sum "$archive" >checksums.txt)
  cp "$repository/deploy/install.sh" "$directory/guest.sh" "$files/"
  if [[ -n ${NODEKEEP_TEST_CA:-} ]]; then cp "$NODEKEEP_TEST_CA" "$files/proxy.crt"; fi
}

ssh_options=(-i "$work/key" -p "${NODEKEEP_TEST_SSH_PORT:-22022}" -o StrictHostKeyChecking=no
  -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR -o ConnectTimeout=5 -o ServerAliveInterval=15)

# Runs a command on the machine, as root.
on_machine() {
  if [[ $mode == container ]]; then
    docker exec "$name" bash -c "$1"
  else
    # shellcheck disable=SC2029 # The command is quoted for the shell of the machine.
    ssh "${ssh_options[@]}" debian@127.0.0.1 "sudo bash -c $(printf '%q' "$1")"
  fi
}

# Waits until systemd has started everything: wait_for_machine PREVIOUS_BOOT.
wait_for_machine() {
  local attempt state
  for attempt in {1..150}; do
    state=$(on_machine 'cat /run/nodekeep-test-boot 2>/dev/null; systemctl is-system-running' 2>/dev/null || true)
    # /run is empty after a boot, so the mark tells that the old system still runs.
    if [[ $state != *marked* && $state =~ (running|degraded)$ ]]; then return; fi
    sleep 2
  done
  die "The machine did not start: ${state:-no answer} ($attempt attempts)"
}

start_container() {
  docker build --quiet --tag "$name" - <<'EOF' >/dev/null
FROM debian:13
RUN apt-get update -qq && apt-get install -y -qq systemd systemd-sysv dbus procps ca-certificates >/dev/null
CMD ["/sbin/init"]
EOF
  docker rm --force --volumes "$name" >/dev/null 2>&1 || true
  # Docker inside needs its own file system, because it cannot use an overlay on an overlay.
  docker run --detach --name "$name" --privileged --cgroupns private --memory 2g --memory-swap 3g \
    --tmpfs /run --tmpfs /tmp:exec --volume /var/lib/docker --volume /var/lib/containerd "$name" >/dev/null
}

start_vm() {
  local cache=${XDG_CACHE_HOME:-$HOME/.cache}/nodekeep-system-test acceleration=tcg cpu=max
  if [[ -w /dev/kvm ]]; then acceleration=kvm cpu=host; else echo "/dev/kvm is missing, so this is slow."; fi
  mkdir -p "$cache"
  if ! sha512sum --check --status <<<"$image_sha512  $cache/$image" 2>/dev/null; then
    curl --fail --silent --show-error --location --retry 3 --output "$cache/$image" \
      "https://cloud.debian.org/images/cloud/trixie/$image_build/$image"
    sha512sum --check --status <<<"$image_sha512  $cache/$image" || die "The checksum of $image is wrong."
  fi
  qemu-img create -q -f qcow2 -b "$cache/$image" -F qcow2 "$work/disk.qcow2" 20G
  ssh-keygen -q -t ed25519 -N '' -f "$work/key"
  cat >"$work/user-data" <<EOF
#cloud-config
hostname: node-01
ssh_authorized_keys: ["$(cat "$work/key.pub")"]
EOF
  echo 'instance-id: nodekeep' >"$work/meta-data"
  cloud-localds "$work/seed.img" "$work/user-data" "$work/meta-data"
  qemu-system-x86_64 -accel "$acceleration" -cpu "$cpu" -smp 2 -m 2048 -display none -daemonize \
    -pidfile "$work/pid" -serial "file:$work/console.log" \
    -drive "file=$work/disk.qcow2,if=virtio" -drive "file=$work/seed.img,if=virtio,format=raw" \
    -nic "user,model=virtio-net-pci,hostfwd=tcp:127.0.0.1:${NODEKEEP_TEST_SSH_PORT:-22022}-:22"
}

copy_files() {
  if [[ $mode == container ]]; then
    docker exec "$name" mkdir -p /root/nodekeep
    tar --create --directory "$work/files" . | docker exec -i "$name" tar --extract --no-same-owner --directory /root/nodekeep
  else
    tar --create --directory "$work/files" . | ssh "${ssh_options[@]}" debian@127.0.0.1 \
      'sudo mkdir -p /root/nodekeep && sudo tar --extract --no-same-owner --directory /root/nodekeep'
  fi
}

restart_machine() {
  on_machine 'echo marked >/run/nodekeep-test-boot'
  if [[ $mode == container ]]; then
    docker restart --time 60 "$name" >/dev/null
  else
    on_machine 'systemctl reboot' || true
  fi
  wait_for_machine
}

trap cleanup EXIT
if [[ $mode == container ]]; then architecture=$(docker version --format '{{.Server.Arch}}'); else architecture=amd64; fi
build_archive

step "Start Debian 13 ($mode, $architecture)"
"start_$mode"
wait_for_machine
if [[ $mode == vm ]]; then on_machine 'cloud-init status --wait' >/dev/null; fi
copy_files

on_machine "bash /root/nodekeep/guest.sh install $archive"
step "Restart the machine"
restart_machine
on_machine "bash /root/nodekeep/guest.sh check"
