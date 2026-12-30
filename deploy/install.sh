#!/usr/bin/env bash
# Installs Nodekeep on Debian 13, on arm64 or amd64. This script only brings the programs
# and their service. Everything else is done by "nodekeepctl setup", which it starts.
set -euo pipefail

usage() {
  cat <<'EOF'
Install Nodekeep on this host.

Usage:
  install.sh [--version VERSION] [--archive FILE --checksums FILE] [--restore] [-- OPTION...]

Options:
  --version VERSION   version to install (default: latest release)
  --archive FILE      install from this file instead of downloading it
  --checksums FILE    checksums.txt that belongs to --archive
  --restore           bring back another node from its backups instead of setting up a new one
  --help              show this text

The options after -- go to the setup or to the restoration, which ask for everything that
they leave out. See: nodekeepctl setup --help, nodekeepctl restore --help
EOF
}

readonly repository=https://github.com/mbrosenberg/nodekeep
readonly unit=/etc/systemd/system/nodekeep-agent.service

die() {
  printf 'Error: %s\n' "$*" >&2
  exit 1
}
download() {
  curl --fail --silent --show-error --location --proto '=https' --tlsv1.2 --retry 3 --output "$2" "$1" ||
    die "Cannot download $1."
}

version='' archive='' checksums='' begin=setup
while (($#)); do
  case $1 in
    --version | --archive | --checksums)
      [[ $# -ge 2 ]] || die "$1 needs a value."
      declare "${1#--}=$2"
      shift 2
      ;;
    --restore)
      begin=restore
      shift
      ;;
    -h | --help)
      usage
      exit 0
      ;;
    --)
      shift
      break
      ;;
    *) die "Unknown option \"$1\". See --help." ;;
  esac
done

[[ $EUID -eq 0 ]] || die "Run this as root."
[[ -d /run/systemd/system ]] || die "Nodekeep needs systemd."
command -v curl >/dev/null || die "curl is missing. Install it first."
# shellcheck source=/dev/null
distribution=$(. /etc/os-release && echo "$ID $VERSION_ID")
[[ $distribution == "debian 13" ]] || echo "Nodekeep is made for Debian 13, and this is $distribution. It may not work." >&2
architecture=$(dpkg --print-architecture)
[[ $architecture == arm64 || $architecture == amd64 ]] || die "Nodekeep needs a 64-bit system, not $architecture."

work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT

if [[ -n $archive ]]; then
  [[ -r $archive && -r $checksums ]] || die "--archive needs a file, and --checksums the checksums.txt of the same release."
else
  if [[ -z $version ]]; then
    latest=$(curl --fail --silent --show-error --head --proto '=https' --tlsv1.2 --output /dev/null \
      --write-out '%{redirect_url}' "$repository/releases/latest") || die "Cannot reach $repository."
    [[ $latest == */tag/v* ]] || die "There is no release yet."
    version=${latest##*/}
  fi
  version=${version#v}
  archive=$work/nodekeep_${version}_linux_$architecture.tar.gz checksums=$work/checksums.txt
  download "$repository/releases/download/v$version/${archive##*/}" "$archive"
  download "$repository/releases/download/v$version/checksums.txt" "$checksums"
fi
expected=$(awk -v name="${archive##*/}" '$2 == name { print $1 }' "$checksums")
actual=$(sha256sum <"$archive")
[[ -n $expected && ${actual%% *} == "$expected" ]] || die "The checksum of ${archive##*/} is wrong. Nothing was installed."

mkdir "$work/release"
tar --extract --gzip --no-same-owner --file "$archive" --directory "$work/release"
install -m 0755 "$work/release/nodekeep-agent" "$work/release/nodekeep-server" "$work/release/nodekeepctl" /usr/local/bin/
install -m 0644 "$work/release/deploy/nodekeep-agent.service" "$unit"
systemctl daemon-reload
systemctl enable --quiet nodekeep-agent.service
systemctl restart nodekeep-agent.service
echo "Installed $(nodekeepctl version)."

for _ in {1..30}; do
  if [[ -S /run/nodekeep/agent.sock ]]; then break; fi
  sleep 0.5
done
# With "curl | bash", the standard input is this script, so the questions come on the terminal.
if [[ ! -t 0 && -t 1 && -r /dev/tty ]]; then
  nodekeepctl "$begin" "$@" </dev/tty
else
  nodekeepctl "$begin" "$@"
fi
