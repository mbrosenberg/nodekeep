#!/usr/bin/env bash
# Upgrades a host on which install.sh has installed Nodekeep.
# Guide: docs/guides/upgrade.md
set -euo pipefail

usage() {
  cat <<'EOF'
Upgrade Nodekeep on this host.

Usage:
  upgrade.sh [options]

This replaces the agent, nodekeepctl, the systemd units, and the server. Before that, it
copies the database, the programs, and the settings to /var/backups/nodekeep. If the new
version does not become healthy, it restores them. Traefik, CoreDNS, Pocket ID, and
OpenBao keep running, and their configuration stays as it is.

Options:
  --version VERSION   version to install (default: latest release)
  --archive FILE      install from this file instead of downloading it
  --checksums FILE    checksums.txt that belongs to --archive
  --dry-run           show what would happen, and change nothing
  --help              show this text
EOF
}

# --- begin shared: install.sh and upgrade.sh contain the same lines, because each of
# them must work alone. "make lint-deploy" compares them.
readonly repository=https://github.com/mbrosenberg/nodekeep
readonly share=/usr/local/share/nodekeep
readonly settings=/etc/nodekeep
readonly platform=/srv/nodekeep/platform
readonly units=/etc/systemd/system
readonly socket=/run/nodekeep/agent.sock

version='' archive='' checksums='' dry_run=false work='' release=''

say() { printf '%s\n' "$*"; }
step() { printf '\n==> %s\n' "$*"; }
warn() { printf 'Warning: %s\n' "$*" >&2; }
die() {
  printf 'Error: %s\n' "$*" >&2
  exit 1
}

# Runs a command that changes the host. A dry run only shows it.
run() {
  if ! $dry_run; then
    "$@"
    return
  fi
  printf '  would run:'
  printf ' %q' "$@"
  printf '\n'
}

# Replaces a file at once with the standard input: write_file MODE PATH.
write_file() {
  if $dry_run; then
    cat >/dev/null
    say "  would write: $2"
    return
  fi
  local temporary
  temporary=$(mktemp "$2.XXXXXX")
  cat >"$temporary"
  chmod "$1" "$temporary"
  mv -f "$temporary" "$2"
}

# Prints the value of a setting: setting NAME FILE.
setting() {
  if [[ -r $2 ]]; then sed -n "s/^$1=//p" "$2" | tail -n 1; fi
}

# Prints the installed version, or nothing. install.sh writes VERSION at its end, so after
# an incomplete installation only the settings of the stacks name the version.
installed_version() {
  if [[ -s $share/VERSION ]]; then cat "$share/VERSION"; else setting NODEKEEP_VERSION "$platform/platform.env"; fi
}

# Runs Docker Compose for a platform stack: compose STACK ARGUMENT...
compose() {
  local stack=$1
  shift
  if $dry_run; then
    say "  would run: cd $platform/$stack && docker compose $*"
    return
  fi
  (cd "$platform/$stack" && docker compose "$@")
}

check_host() {
  [[ $EUID -eq 0 ]] || $dry_run || die "Run this as root. --dry-run works without."
  [[ -r /etc/os-release ]] || die "This is not a Linux distribution that Nodekeep supports."
  # shellcheck source=/dev/null
  distribution=$(. /etc/os-release && echo "$ID")
  case $distribution in
    debian | ubuntu) ;;
    *) die "Only Debian and Ubuntu are supported, not $distribution." ;;
  esac
  architecture=$(dpkg --print-architecture)
  case $architecture in
    amd64 | arm64) ;;
    *) die "Only amd64 and arm64 are supported, not $architecture." ;;
  esac
  local tool
  for tool in curl tar sha256sum systemctl; do
    command -v "$tool" >/dev/null || die "$tool is missing. Install it first."
  done
}

download() {
  curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' \
    --tlsv1.2 --retry 3 --output "$2" "$1"
}

# Determines the version to install, from the options or the latest release.
resolve_version() {
  if [[ -n $archive ]]; then
    [[ -n $checksums ]] || die "--archive needs --checksums, the checksums.txt of the same release."
    [[ -r $archive ]] || die "Cannot read $archive."
    [[ -r $checksums ]] || die "Cannot read $checksums."
    local name=${archive##*/}
    [[ $name =~ ^nodekeep_(.+)_linux_"$architecture"\.tar\.gz$ ]] ||
      die "$name is not a release of Nodekeep for linux_$architecture."
    [[ -z $version || ${version#v} == "${BASH_REMATCH[1]}" ]] || die "$name is not version $version."
    version=${BASH_REMATCH[1]}
  elif [[ -n $checksums ]]; then
    die "--checksums needs --archive."
  elif [[ -z $version ]]; then
    local latest
    latest=$(curl --fail --silent --show-error --head --proto '=https' --tlsv1.2 --output /dev/null \
      --write-out '%{redirect_url}' "$repository/releases/latest") || die "Cannot reach $repository."
    [[ $latest == */tag/v* ]] || die "$repository has no release yet. Name one with --version, or use --archive."
    version=${latest##*/}
  fi
  version=${version#v}
  [[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]] || die "\"$version\" is not a version such as 1.0.0."
}

# Unpacks the release into $release after comparing its checksum.
fetch_release() {
  step "Fetch and verify Nodekeep $version"
  local name="nodekeep_${version}_linux_${architecture}.tar.gz" expected actual
  if [[ -z $archive ]]; then
    if $dry_run; then
      say "  would download: $repository/releases/download/v$version/$name"
      say "  would compare its SHA-256 checksum with checksums.txt"
      release='RELEASE'
      return
    fi
    archive=$work/$name checksums=$work/checksums.txt
    download "$repository/releases/download/v$version/$name" "$archive"
    download "$repository/releases/download/v$version/checksums.txt" "$checksums"
  fi
  expected=$(awk -v name="$name" '$2 == name || $2 == "*" name { print $1 }' "$checksums")
  [[ $expected =~ ^[0-9a-f]{64}$ ]] || die "$checksums has no SHA-256 checksum for $name."
  actual=$(sha256sum <"$archive")
  actual=${actual%% *}
  [[ $actual == "$expected" ]] || die "The checksum of $name is wrong. Nothing was installed.
  expected $expected
  actual   $actual"
  say "SHA-256 $actual"
  release=$work/release
  mkdir "$release"
  tar --extract --gzip --no-same-owner --no-same-permissions --file "$archive" --directory "$release"
  local file
  for file in nodekeep-agent nodekeep-server nodekeepctl deploy/systemd/nodekeep-agent.service; do
    [[ -f $release/$file ]] || die "$name does not contain $file."
  done
}

# Installs programs, reference files, and units. It keeps drop-ins with local changes, and
# VERSION, which names the old version until the new one works.
install_files() {
  local name installed source previous=''
  local -a drop_ins=()
  # The prefix zz- makes systemd read a drop-in last.
  for name in network backups updates zz-baseline zz-firewall; do
    installed=$units/nodekeep-agent.service.d/$name.conf
    source=$share/systemd/nodekeep-agent-${name#zz-}.conf
    [[ -f $installed ]] || continue
    if cmp --silent "$installed" "$source"; then
      drop_ins+=("$name")
    else
      warn "$installed has local changes and stays as it is. Compare it with $source."
    fi
  done
  if [[ -s $share/VERSION ]]; then previous=$(cat "$share/VERSION"); fi
  run install -d -m 0755 /usr/local/bin /usr/local/share "$units"
  run install -m 0755 "$release/nodekeep-agent" "$release/nodekeepctl" /usr/local/bin/
  run rm -rf -- "$share"
  run cp -R "$release/deploy" "$share"
  run chmod -R u=rwX,go=rX "$share"
  if [[ -n $previous ]]; then write_file 0644 "$share/VERSION" <<<"$previous"; fi
  for name in nodekeep-agent.service nodekeep-agent.socket nodekeep-backup.service nodekeep-backup.timer; do
    run install -m 0644 "$share/systemd/$name" "$units/$name"
  done
  for name in "${drop_ins[@]}"; do
    run install -m 0644 "$share/systemd/nodekeep-agent-${name#zz-}.conf" "$units/nodekeep-agent.service.d/$name.conf"
  done
  run install -D -m 0644 "$share/systemd/nodekeep.tmpfiles.conf" /etc/tmpfiles.d/nodekeep.conf
}

# Copies the playbook, but keeps the settings of the host.
install_playbook() {
  run install -d -m 0755 "$settings/baseline"
  run rm -rf -- "$settings/baseline/roles"
  run cp -R "$share/ansible/." "$settings/baseline/"
}

# Packs the server into a local image, because releases contain programs only.
build_image() {
  step "Build the image nodekeep-server:$version"
  run mkdir "$work/image"
  run cp "$release/nodekeep-server" "$release/nodekeepctl" "$share/platform/nodekeep/Dockerfile" "$work/image/"
  run docker build --quiet --tag "nodekeep-server:$version" "$work/image"
}

wait_for_agent() {
  if $dry_run; then
    say "  would wait until the agent answers"
    return
  fi
  local attempt
  for attempt in {1..15}; do
    if nodekeepctl health --socket "$socket" >/dev/null 2>&1; then return; fi
    sleep 1
  done
  nodekeepctl health --socket "$socket" || true
  warn "The agent did not answer $attempt times. See: journalctl -u nodekeep-agent"
  return 1
}

# Warns if the backups contain the key that unseals OpenBao. Whoever gets such a backup
# can read every secret in it.
check_backup_paths() {
  local key=$platform/openbao/secrets/unseal.key paths path
  paths=$(setting NODEKEEP_AGENT_BACKUP_PATHS "$settings/agent.env")
  [[ -n $paths && -e $key ]] || return 0
  local IFS=,
  for path in $paths; do
    path=${path#"${path%%[![:space:]]*}"}
    path=${path%"${path##*[![:space:]]}"}
    path=${path%/}
    if [[ $key == "$path"/* ]]; then
      warn "NODEKEEP_AGENT_BACKUP_PATHS in $settings/agent.env contains ${path:-/}, and so the key
that unseals OpenBao, next to the data that it protects. Name the directories to back up one by one,
without $platform/openbao/secrets, and keep a copy of the key offline."
      return 0
    fi
  done
}
# --- end shared

readonly programs=/usr/local/bin
installed='' data='' backup='' server=false state=unchanged

parse_options() {
  while (($#)); do
    case $1 in
      --dry-run) dry_run=true ;;
      -h | --help)
        usage
        exit 0
        ;;
      --version | --archive | --checksums)
        [[ $# -ge 2 && -n $2 && $2 != --* ]] || die "$1 needs a value."
        case $1 in
          --version) version=$2 ;;
          --archive) archive=$2 ;;
          --checksums) checksums=$2 ;;
        esac
        shift
        ;;
      *) die "Unknown option \"$1\". See --help." ;;
    esac
    shift
  done
}

check_installation() {
  installed=$(installed_version)
  [[ -n $installed ]] ||
    die "Found no installation by install.sh. For a manual installation, see docs/guides/adopt-existing-host.md."
  [[ -s $share/VERSION ]] || die "The installation of Nodekeep $installed is incomplete. Run install.sh again first."
  data=$(setting DATA_DIR "$platform/platform.env")
  [[ $data == /* ]] || die "$platform/platform.env has no DATA_DIR."
  grep -q '^NODEKEEP_VERSION=' "$platform/platform.env" || die "$platform/platform.env has no NODEKEEP_VERSION."
  if [[ $version == "$installed" ]]; then
    say "Nodekeep $installed is installed already."
    exit 0
  fi
  # Debian sorts 1.0.0~rc.1 before 1.0.0. An older version could not read the database.
  dpkg --compare-versions "${version/-/\~}" gt "${installed/-/\~}" ||
    die "Nodekeep $installed is newer than $version. docs/guides/upgrade.md tells how to return to an older version."
  # Without a client ID, the server was never started.
  if docker container inspect nodekeep-server >/dev/null 2>&1; then server=true; fi
}

# Stops the server, so that the copy of the database is complete.
back_up() {
  step "Back up Nodekeep $installed"
  backup=/var/backups/nodekeep/$(date -u +%Y%m%dT%H%M%SZ)-$installed
  run install -d -m 0700 /var/backups/nodekeep "$backup" "$backup/programs" "$backup/units"
  state=stopped
  if $server; then compose nodekeep stop; fi
  run cp -a "$data/nodekeep" "$backup/data"
  run cp -a "$programs/nodekeep-agent" "$programs/nodekeepctl" "$backup/programs/"
  run cp -a "$units"/nodekeep-* "$backup/units/"
  run cp -a "$share" "$backup/share"
  run cp -a "$settings" "$backup/settings"
  run cp -a "$platform/platform.env" "$backup/platform.env"
  say "Backup: $backup"
}

set_version() {
  if $dry_run; then
    say "  would set in $platform/platform.env: NODEKEEP_VERSION=$version"
    return
  fi
  sed "s/^NODEKEEP_VERSION=.*/NODEKEEP_VERSION=$version/" "$platform/platform.env" >"$work/platform.env"
  write_file 0644 "$platform/platform.env" <"$work/platform.env"
}

restart_agent() {
  run systemctl daemon-reload
  run systemctl restart nodekeep-agent.socket nodekeep-agent.service
  wait_for_agent
}

start_server() {
  # --wait returns an error if the server does not become healthy.
  if $server; then compose nodekeep up --detach --wait --wait-timeout 120; fi
}

# Restores what back_up has copied. The database of the new version stays in the backup.
restore() {
  set -e
  if [[ -d $data/nodekeep ]]; then
    if $server; then compose nodekeep stop; fi
    mv "$data/nodekeep" "$backup/data-$version"
  fi
  cp -a "$backup/data" "$data/nodekeep"
  install -m 0755 "$backup/programs/"* "$programs/"
  # Units that only the new version has are harmless.
  cp -a "$backup/units/." "$units/"
  rm -rf -- "$share"
  cp -a "$backup/share" "$share"
  cp -a "$backup/settings/." "$settings/"
  cp -a "$backup/platform.env" "$platform/platform.env"
  # The old agent may fail for the same reason as the new one. The server ran before the
  # upgrade, so it has to start in any case.
  local agent=true
  restart_agent || agent=false
  start_server
  $agent || die "Nodekeep $installed is restored, but its agent does not answer. See: journalctl -u nodekeep-agent"
}

# Upgrades leave the stacks as they are, so an older installation keeps its only network.
check_networks() {
  local file=$platform/nodekeep/compose.yaml
  if [[ -f $file ]] && ! grep -q CONTROL_NETWORK "$file"; then
    say "Nodekeep still shares a Docker network with the applications, which can reach it without the
reverse proxy. The section \"Separate the networks\" in docs/guides/upgrade.md tells how to change that."
  fi
}

# Runs at every end of the script, also after an error or Ctrl+C.
finish() {
  local status=$?
  trap - EXIT
  trap '' INT TERM HUP
  if [[ $status -ne 0 && $state == stopped ]]; then
    warn "The upgrade failed before anything was changed."
    if $server; then compose nodekeep start || warn "Start the server: cd $platform/nodekeep && docker compose up -d"; fi
  elif [[ $status -ne 0 && $state == changed ]]; then
    step "The upgrade failed, so restore Nodekeep $installed"
    # Not in a condition, where "set -e" has no effect.
    set +e
    (restore)
    # shellcheck disable=SC2181
    if [[ $? -eq 0 ]]; then
      say "Nodekeep $installed is running again."
    else
      warn "Could not restore everything. docs/guides/upgrade.md describes the manual steps. The backup is in $backup."
    fi
  fi
  rm -rf -- "$work"
  exit "$status"
}

main() {
  parse_options "$@"
  check_host
  command -v docker >/dev/null || die "Docker is missing."
  resolve_version
  check_installation
  step "Upgrade Nodekeep $installed to $version"
  work=$(mktemp -d)
  trap finish EXIT
  trap 'exit 130' INT TERM HUP
  # Everything that can fail without an interruption comes first.
  fetch_release
  back_up
  if ! $dry_run; then state=changed; fi
  step "Install Nodekeep $version"
  install_files
  if [[ -d $settings/baseline ]]; then install_playbook; fi
  build_image
  set_version
  step "Restart Nodekeep"
  restart_agent
  start_server
  write_file 0644 "$share/VERSION" <<<"$version"
  state=finished
  step "Nodekeep $version is running"
  say "The backup in $backup contains secrets. Delete it when you no longer need it."
  say "Changes to the other stacks are not applied. Compare them:"
  say "  diff -r $share/platform $platform"
  check_networks
  check_backup_paths
  if $dry_run; then printf '\nThis was a dry run. Nothing was changed.\n'; fi
}

main "$@"
