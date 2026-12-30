#!/usr/bin/env bash
# Installs a release archive on a new Debian 13 with the real installer, and tests it there.
# "make test-system" builds the archive before.
#
#   run.sh vm         in a virtual machine, with a kernel and a boot of its own
#   run.sh container  in a container with systemd, for computers without KVM
#
# The machine has 2 GB of RAM, like a small Raspberry Pi. Nothing on this computer
# changes, and the machine is deleted at the end. NODEKEEP_TEST_KEEP=1 keeps it. Behind a
# proxy that inspects TLS, NODEKEEP_TEST_CA names the file with its certificates.
set -euo pipefail

directory=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
readonly directory dist=$directory/../../dist name=nodekeep-system-test
readonly images=https://cloud.debian.org/images/cloud/trixie/latest
# The CIS Benchmark for OpenSCAP. The version in Debian 13 does not know Debian 13 yet.
readonly cis=https://snapshot.debian.org/archive/debian/20261229T000000Z/pool/main/s/scap-security-guide/ssg-debian_0.1.83-1_all.deb
readonly cis_checksum=44c578047f5f7af4b099420c26545fb661772f98ea751ac975a686b343f655bb
readonly image=debian-13-genericcloud-amd64.qcow2 ssh_port=22022 web_port=22443

die() {
  echo "$*" >&2
  exit 1
}
step() { printf '\n==> %s\n' "$*"; }

mode=${1:-}
[[ $mode == vm || $mode == container ]] || die "Usage: $0 vm|container"
work=$(mktemp -d)

# Each mode has the functions start, run, address, restart, and stop. run executes a
# command as root on the machine, with the standard input of the caller. address prints
# where this computer reaches port 443 of the machine.

start_container() {
  docker build --quiet --tag "$name" - <<'EOF' >/dev/null
FROM debian:13
RUN apt-get update -qq && apt-get install -y -qq systemd systemd-sysv dbus procps ca-certificates >/dev/null
# This file of the image keeps packages from starting their services.
RUN rm -f /usr/sbin/policy-rc.d
# systemd shuts down on this signal, and ignores SIGTERM.
STOPSIGNAL SIGRTMIN+3
CMD ["/sbin/init"]
EOF
  stop_container
  # Docker inside needs its own file system, because it cannot use an overlay on an overlay.
  docker run --detach --name "$name" --privileged --cgroupns private --memory 2g --memory-swap 3g \
    --tmpfs /run --tmpfs /tmp:exec --volume /var/lib/docker --volume /var/lib/containerd "$name" >/dev/null
}
run_container() { docker exec --interactive "$name" bash -c "$1"; }
address_container() { docker inspect --format '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}:443' "$name"; }
restart_container() { docker restart --time 60 "$name" >/dev/null; }
stop_container() { docker rm --force --volumes "$name" >/dev/null 2>&1 || true; }

start_vm() {
  local acceleration=tcg cpu=max
  # KVM runs only machines of the architecture of this computer.
  if [[ -w /dev/kvm && $(uname -m) == x86_64 ]]; then
    acceleration=kvm cpu=host
  else
    echo "There is no KVM for amd64 here, so this is slow."
  fi
  curl --fail --silent --show-error --location --retry 3 --output "$work/$image" "$images/$image"
  curl --fail --silent --show-error --location --retry 3 "$images/SHA512SUMS" |
    (cd "$work" && sha512sum --check --ignore-missing --quiet) || die "The checksum of $image is wrong."
  qemu-img resize -q "$work/$image" 20G
  ssh-keygen -q -t ed25519 -N '' -f "$work/key"
  cat >"$work/user-data" <<EOF
#cloud-config
hostname: node-01
ssh_authorized_keys: ["$(cat "$work/key.pub")"]
EOF
  echo 'instance-id: nodekeep' >"$work/meta-data"
  cloud-localds "$work/seed.img" "$work/user-data" "$work/meta-data"
  # The disk is deleted at the end, so nothing has to survive a crash of this computer.
  qemu-system-x86_64 -accel "$acceleration" -cpu "$cpu" -smp 2 -m 2048 -display none -daemonize \
    -pidfile "$work/pid" -serial "file:$work/console.log" \
    -drive "file=$work/$image,if=virtio,cache=unsafe" -drive "file=$work/seed.img,if=virtio,format=raw" \
    -nic "user,model=virtio-net-pci,hostfwd=tcp:127.0.0.1:$ssh_port-:22,hostfwd=tcp:127.0.0.1:$web_port-:443"
}
run_vm() {
  # shellcheck disable=SC2029 # The command is quoted for the shell of the machine.
  ssh -i "$work/key" -p "$ssh_port" -o IdentitiesOnly=yes -o IdentityAgent=none \
    -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null \
    -o LogLevel=ERROR -o ConnectTimeout=5 -o ServerAliveInterval=15 \
    debian@127.0.0.1 "sudo bash -c $(printf '%q' "$1")"
}
address_vm() { echo "127.0.0.1:$web_port"; }
# /run is empty after a boot, so the mark tells that the old system still runs.
restart_vm() { run_vm 'touch /run/nodekeep-test-old-boot; systemctl reboot' || true; }
stop_vm() { if [[ -f $work/pid ]]; then kill "$(cat "$work/pid")" 2>/dev/null || true; fi; }

wait_for_machine() {
  local state
  for _ in {1..150}; do
    state=$("run_$mode" 'test ! -e /run/nodekeep-test-old-boot && systemctl is-system-running' </dev/null 2>/dev/null || true)
    if [[ $state == running || $state == degraded ]]; then return; fi
    sleep 2
  done
  die "The machine did not start: ${state:-no answer}"
}

phase() {
  step "Phase: $*"
  "run_$mode" "bash /root/nodekeep/guest.sh $*" </dev/null
}

cleanup() {
  local status=$?
  if ((status != 0)); then
    phase diagnose 2>&1 || tail -n 30 "$work/console.log" 2>/dev/null || true
  fi
  if [[ ${NODEKEEP_TEST_KEEP:-} == 1 ]]; then
    echo "The machine still runs. Its files are in $work."
  else
    "stop_$mode"
    rm -rf -- "$work"
  fi
  exit "$status"
}

if [[ $mode == container ]]; then architecture=$(docker version --format '{{.Server.Arch}}'); else architecture=amd64; fi
archives=("$dist"/nodekeep_*_linux_"$architecture".tar.gz)
[[ ${#archives[@]} -eq 1 && -f ${archives[0]} && -f $dist/checksums.txt ]] ||
  die "dist/ needs one release archive for linux/$architecture. Run: make snapshot"

trap cleanup EXIT
step "Start Debian 13 ($mode, $architecture)"
"start_$mode"
wait_for_machine

mkdir "$work/files"
curl --fail --silent --show-error --location --retry 3 --output "$work/files/cis.deb" "$cis"
sha256sum --check --quiet <<<"$cis_checksum  $work/files/cis.deb" || die "The checksum of the CIS rules is wrong."
cp "$directory/guest.sh" "$directory/cis-exceptions.txt" "$directory/../../deploy/install.sh" "${archives[0]}" "$dist/checksums.txt" "$work/files/"
if [[ -n ${NODEKEEP_TEST_CA:-} ]]; then cp "$NODEKEEP_TEST_CA" "$work/files/proxy.crt"; fi
tar --create --directory "$work/files" . |
  "run_$mode" 'mkdir -p /root/nodekeep && tar --extract --no-same-owner --directory /root/nodekeep'

phase prepare
phase install
phase check
step "Add a passkey, sign in, confirm a change, open an app, patch a package, harden the node, and close its ports"
link=$(phase link | tail -n 1)
NODEKEEP_TEST_ADDRESS=$("address_$mode") NODEKEEP_TEST_LINK=$link pnpm --dir "$directory/../../web" e2e:system
phase patched
phase closed
phase hardened
step "Restart the machine"
"restart_$mode"
wait_for_machine
phase check
phase closed
