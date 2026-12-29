#!/usr/bin/env bash
# Installs Nodekeep on Debian 12/13 or Ubuntu, on amd64 or arm64.
# Guides: docs/guides/install.md and docs/guides/adopt-existing-host.md
set -euo pipefail

usage() {
  cat <<'EOF'
Install Nodekeep on this host.

Usage:
  install.sh --domain DOMAIN --acme-email ADDRESS [options]
  install.sh --adopt --domain DOMAIN [options]

By default, this installs Docker, the agent, and all platform stacks: Traefik,
CoreDNS, Pocket ID, OpenBao, and Nodekeep. It stops if the host has one of them.

With --adopt, it installs only the agent and Nodekeep. Existing containers, their
configuration, and their data stay as they are.

Running it again is safe. It replaces programs and units, but no settings, keys, or data.

Settings (needed once, then read from /srv/nodekeep/platform/platform.env):
  --domain DOMAIN            Nodekeep is served at nodekeep.DOMAIN, Pocket ID at id.DOMAIN
  --acme-email ADDRESS       address for Let's Encrypt (not with --adopt)
  --acme-dns-provider NAME   use the DNS challenge, with this provider of Traefik
  --host-ip ADDRESS          IPv4 address that CoreDNS answers with (default: detected)
  --oidc-issuer URL          OIDC provider (default: https://id.DOMAIN)
  --oidc-client-id ID        client of Nodekeep at the OIDC provider
  --network NAME             Docker network that connects Traefik with the applications
                             (default: platform). With --adopt, it is the network in which
                             Nodekeep meets the reverse proxy (default: the network of the
                             running Traefik)

Options:
  --adopt                    keep existing platform containers and their data
  --skip-dns                 do not start CoreDNS
  --enable-baseline          let the agent run the Ansible playbook of the host baseline.
                             This removes the sandbox of the agent.
  --version VERSION          version to install (default: latest release)
  --archive FILE             install from this file instead of downloading it
  --checksums FILE           checksums.txt that belongs to --archive
  --dry-run                  show what would happen, and change nothing
  --help                     show this text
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

adopt=false skip_dns=false baseline=false
domain='' acme_email='' acme_provider='' host_ip='' issuer='' client_id='' network=''
# The network of Nodekeep and Pocket ID, and the user of the Pocket ID container.
control='' pocket_id_uid=''

parse_options() {
  while (($#)); do
    case $1 in
      --adopt) adopt=true ;;
      --skip-dns) skip_dns=true ;;
      --enable-baseline) baseline=true ;;
      --dry-run) dry_run=true ;;
      -h | --help)
        usage
        exit 0
        ;;
      --domain | --acme-email | --acme-dns-provider | --host-ip | --oidc-issuer | --oidc-client-id | \
        --network | --version | --archive | --checksums)
        [[ $# -ge 2 && -n $2 && $2 != --* ]] || die "$1 needs a value."
        case $1 in
          --domain) domain=$2 ;;
          --acme-email) acme_email=$2 ;;
          --acme-dns-provider) acme_provider=$2 ;;
          --host-ip) host_ip=$2 ;;
          --oidc-issuer) issuer=$2 ;;
          --oidc-client-id) client_id=$2 ;;
          --network) network=$2 ;;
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

# expect VALUE PATTERN OPTION: an empty value is fine. The values end up in files that
# Docker Compose reads, so they must not contain special characters.
expect() {
  [[ -z $1 || $1 =~ ^($2)$ ]] || die "\"$1\" is not a valid value for $3."
}

check_options() {
  local label='[a-z0-9]([a-z0-9-]*[a-z0-9])?' octet='(25[0-5]|2[0-4][0-9]|1?[0-9]?[0-9])'
  expect "$domain" "$label(\.$label)+" --domain
  expect "$acme_email" '[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+' --acme-email
  expect "$acme_provider" '[a-z0-9]+' --acme-dns-provider
  expect "$host_ip" "$octet(\.$octet){3}" --host-ip
  expect "$issuer" 'https://[A-Za-z0-9._:/-]+' --oidc-issuer
  expect "$client_id" '[A-Za-z0-9._-]+' --oidc-client-id
  expect "$network" '[A-Za-z0-9][A-Za-z0-9_.-]*' --network
}

# keep OPTION VALUE NAME [DEFAULT]: stops if the option differs from the setting in $file.
keep() {
  local current
  current=$(setting "$3" "$file")
  [[ -z $2 || $2 == "${current:-${4:-}}" ]] || die "$file has another value for $3. Change it there, not with $1."
}

# The settings of an earlier run take precedence, because the stacks already use them.
load_settings() {
  local file=$platform/platform.env
  if [[ -e $file ]]; then
    say "Using the settings in $file."
    keep --domain "$domain" DOMAIN
    domain=$(setting DOMAIN "$file")
    keep --acme-email "$acme_email" ACME_EMAIL
    keep --acme-dns-provider "${acme_provider:+dnschallenge.provider=$acme_provider}" ACME_CHALLENGE
    keep --host-ip "$host_ip" HOST_IP
    keep --oidc-issuer "$issuer" NODEKEEP_OIDC_ISSUER "https://id.$domain"
    keep --oidc-client-id "$client_id" NODEKEEP_OIDC_CLIENT_ID
    keep --network "$network" PLATFORM_NETWORK platform
    acme_provider=$(setting ACME_CHALLENGE "$file")
    if [[ $acme_provider == dnschallenge* ]]; then acme_provider=${acme_provider#dnschallenge.provider=}; else acme_provider=''; fi
    host_ip=$(setting HOST_IP "$file")
    client_id=$(setting NODEKEEP_OIDC_CLIENT_ID "$file")
    network=$(setting PLATFORM_NETWORK "$file")
    # Installations from before these settings have neither of them.
    control=$(setting CONTROL_NETWORK "$file")
    pocket_id_uid=$(setting POCKET_ID_UID "$file")
    pocket_id_uid=${pocket_id_uid:-65532}
    data=$(setting DATA_DIR "$file")
    [[ -n $domain && $data == /* ]] || die "$file is incomplete."
    expect "$control" '[A-Za-z0-9][A-Za-z0-9_.-]*' CONTROL_NETWORK
    expect "$pocket_id_uid" '[1-9][0-9]{0,8}' POCKET_ID_UID
    return
  fi
  data=/srv/nodekeep/data
  pocket_id_uid=65531
  [[ -n $domain ]] || die "--domain is missing. See --help."
  $adopt || [[ -n $acme_email ]] || die "--acme-email is missing. See --help."
  if [[ -z $host_ip ]]; then
    # Sends nothing. The kernel only tells which address it would use.
    host_ip=$(ip -4 route get 192.0.2.1 2>/dev/null | sed -n 's/.* src \([0-9.]*\).*/\1/p' | head -n 1) || true
    [[ -n $host_ip ]] || die "Cannot detect the address of this host. Name it with --host-ip."
  fi
}

# Prints the names of platform containers that this script did not create.
foreign_containers() {
  local name image directory
  docker ps --all --format '{{.Names}}|{{.Image}}|{{.Label "com.docker.compose.project.working_dir"}}' |
    while IFS='|' read -r name image directory; do
      if [[ $directory == "$platform"/* ]]; then continue; fi
      image=${image##*/}
      case ${image%%[:@]*}/$name in
        traefik/* | coredns/* | pocket-id/* | openbao/* | */traefik | */coredns | */pocket-id | */openbao | */nodekeep-server)
          say "$name"
          ;;
      esac
    done
}

# Prints the networks of the running Traefik containers.
traefik_networks() {
  local name image
  docker ps --format '{{.Names}}|{{.Image}}' |
    while IFS='|' read -r name image; do
      image=${image##*/}
      if [[ ${image%%[:@]*} == traefik ]]; then
        docker inspect --format '{{range $name, $_ := .NetworkSettings.Networks}}{{println $name}}{{end}}' "$name"
      fi
    done | sed '/^$/d; /^host$/d; /^bridge$/d; /^none$/d' | sort -u
}

listens() { [[ -n $(ss -H "$1" "sport = :$2" | awk -v ip="$host_ip" '$4 ~ "^(0\\.0\\.0\\.0|\\*|\\[::\\]|" ip "):"') ]]; }

check_existing() {
  local installed configured foreign=''
  installed=$(installed_version)
  configured=$(setting NODEKEEP_VERSION "$platform/platform.env")
  if [[ -n $installed && $installed != "$version" ]]; then
    [[ -s $share/VERSION ]] || die "The installation of Nodekeep $installed is incomplete. Complete it without --version first."
    die "Nodekeep $installed is installed. Use upgrade.sh to change to $version."
  fi
  # The stacks would start another version than the one that is installed here.
  [[ -z $configured || $configured == "$version" ]] ||
    die "$platform/platform.env has NODEKEEP_VERSION=$configured, not $version. Use upgrade.sh to change the version."
  if command -v docker >/dev/null; then
    foreign=$(foreign_containers) || die "Cannot list the containers. Is Docker running?"
    docker compose version >/dev/null 2>&1 ||
      die "Docker has no Compose plugin. Install docker-compose-plugin (Docker's packages) or docker-compose-v2 (Ubuntu)."
    # The health checks of the stacks use start_interval, which Compose refuses with an older Engine.
    dpkg --compare-versions "$(docker version --format '{{.Server.APIVersion}}')" ge 1.44 ||
      die "This version of Docker is too old. Nodekeep needs Docker Engine 25 or later."
  elif $adopt; then
    die "--adopt is for hosts with containers, but Docker is not installed."
  fi
  if grep -qx nodekeep-server <<<"$foreign"; then
    die "The container nodekeep-server was not created by this script. The section \"Replace a manual
installation\" in docs/guides/adopt-existing-host.md tells how to keep its data."
  fi
  if $adopt; then
    say "These containers stay as they are: $(paste -sd ' ' <<<"${foreign:-none}")"
    choose_network
    # The reverse proxy of the host is in this network, and has to reach Nodekeep.
    control=${control:-$network}
    return
  fi
  [[ -z $foreign ]] || die "This host has platform containers already: $(paste -sd ' ' <<<"$foreign")
Nothing was changed. Use --adopt to keep them."
  network=${network:-platform}
  control=${control:-nodekeep-control}
  [[ $control != "$network" ]] ||
    die "The applications need another network than Nodekeep and Pocket ID, which use $control. Choose one with --network."
  if [[ ! -e $platform/traefik ]]; then
    if listens -lnt 80 || listens -lnt 443; then
      die "Another program uses port 80 or 443. Stop it, or use --adopt to keep it."
    fi
  fi
  if ! $skip_dns && [[ ! -e $platform/coredns ]] && { listens -lnu 53 || listens -lnt 53; }; then
    die "Another program uses port 53 of $host_ip. Stop it, or use --skip-dns."
  fi
}

choose_network() {
  [[ -z $network ]] || return 0
  local -a networks
  mapfile -t networks < <(traefik_networks)
  case ${#networks[@]} in
    0)
      network=platform
      warn "Found no network of a running Traefik, so Nodekeep joins the network \"platform\"."
      ;;
    1) network=${networks[0]} ;;
    *) die "Traefik is in several networks: ${networks[*]}. Choose one with --network." ;;
  esac
}

show_plan() {
  local stacks='nodekeep'
  $adopt || stacks="traefik $($skip_dns || echo 'coredns ')pocket-id openbao nodekeep"
  step "Plan"
  say "Version:   $version for linux/$architecture"
  say "Agent:     systemd service, socket $socket for root and the group nodekeep"
  say "Stacks:    $stacks, in $platform"
  say "Data:      $data"
  say "Addresses: https://nodekeep.$domain, $host_ip"
  if $adopt; then
    say "Network:   $control, in which the reverse proxy reaches Nodekeep"
  else
    say "Networks:  $control for Nodekeep and Pocket ID, $network for applications"
  fi
  say "Baseline:  $($baseline && echo "enabled, which removes the sandbox of the agent" || echo "not changed")"
}

install_packages() {
  run apt-get update --quiet
  run env DEBIAN_FRONTEND=noninteractive apt-get install --quiet --yes "$@"
}

install_docker() {
  if command -v docker >/dev/null; then return; fi
  step "Install Docker from download.docker.com"
  # The key has the fingerprint 9DC8 5822 9FC7 DD38 854A E2D8 8D81 803C 0EBF CD88.
  local codename key=/etc/apt/keyrings/docker.asc sha256=1500c1f56fa9e26b9b8f42452a553675796ade0807cdce11975eb98170b3a570
  # shellcheck source=/dev/null
  codename=$(. /etc/os-release && echo "$VERSION_CODENAME")
  if ! $dry_run; then
    download "https://download.docker.com/linux/$distribution/gpg" "$work/docker.asc"
    sha256sum --check --status <<<"$sha256  $work/docker.asc" ||
      die "The signing key of Docker has changed. Install Docker yourself, and run this again."
  fi
  run install -D -m 0644 "$work/docker.asc" "$key"
  write_file 0644 /etc/apt/sources.list.d/docker.list \
    <<<"deb [arch=$architecture signed-by=$key] https://download.docker.com/linux/$distribution $codename stable"
  install_packages docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin
  run systemctl enable --now docker.service
}

install_agent() {
  step "Install the agent"
  getent group nodekeep >/dev/null || run groupadd --system nodekeep
  install_files
  run install -d -m 0700 "$settings"
  if [[ ! -e $settings/agent.env ]]; then
    agent_settings | write_file 0600 "$settings/agent.env"
  fi
  run systemd-tmpfiles --create /etc/tmpfiles.d/nodekeep.conf
}

# With --adopt, the settings are comments, because the paths are unknown.
agent_settings() {
  local off='' paths=$data,$platform/platform.env,$platform/nodekeep
  if $adopt; then off='#'; else paths+=,$platform/traefik; fi
  cat <<EOF
# Settings of nodekeep-agent. deploy/README.md describes all of them. Afterwards:
# systemctl restart nodekeep-agent

# The socket of OpenBao, and the credentials that openbao/setup.sh creates.
${off}NODEKEEP_AGENT_OPENBAO_ADDR=unix:///run/openbao/openbao.sock
${off}NODEKEEP_AGENT_OPENBAO_APPROLE_FILE=/etc/nodekeep/openbao-approle.json

# Shows when the certificate expires.
${off}NODEKEEP_AGENT_CERTIFICATE_FILE=$data/traefik/acme.json

# Clone of the configuration repository.
#NODEKEEP_AGENT_CONFIG_REPO=/var/lib/nodekeep-agent/config

# Directory outside the clone whose files stacks may name in env_file, by their
# absolute path. It should contain nothing else.
#NODEKEEP_ENV_FILE_DIR=/etc/nodekeep-env

# Docker network of Nodekeep and the identity provider. Nodekeep reports the container
# of an application in it as not isolated.
NODEKEEP_AGENT_CONTROL_NETWORK=${control:-nodekeep-control}

# Also scan the packages of the host when everything is scanned.
#NODEKEEP_AGENT_SCAN_HOST=true

# With network access, which a drop-in permits, the agent asks registries for newer
# images, and GitHub for newer releases of Nodekeep. It sends no credentials. These
# switch that off.
#NODEKEEP_AGENT_IMAGE_UPDATE_CHECK=false
#NODEKEEP_AGENT_RELEASE_CHECK=false

# Administrators can upgrade Nodekeep from its interface. This switches that off.
#NODEKEEP_AGENT_UPGRADE_SCRIPT=

# Backups with restic, for the agent and for nodekeep-backup.timer. The paths leave out
# the keys in $platform/openbao and $platform/pocket-id, and
# the credentials in $settings: they must not lie next to the data that they protect.
# Keep copies of the keys offline instead.
#NODEKEEP_AGENT_RESTIC_REPOSITORY=/mnt/backup/restic
#NODEKEEP_AGENT_RESTIC_PASSWORD_FILE=/etc/nodekeep/restic-password
#NODEKEEP_AGENT_BACKUP_PATHS=$paths
EOF
}

start_agent() {
  step "Start the agent"
  run systemctl daemon-reload
  run systemctl enable nodekeep-agent.socket
  run systemctl start nodekeep-agent.socket
  # The socket starts the agent. This restarts one that runs already.
  run systemctl try-restart nodekeep-agent.service
  wait_for_agent
}

# Prints the subnets of a Docker network, separated by commas, or nothing.
subnets() {
  local list
  list=$(docker network inspect --format '{{range .IPAM.Config}}{{println .Subnet}}{{end}}' "$1" 2>/dev/null |
    sed '/^$/d' | paste -sd, -) || return 0
  if [[ $list =~ ^[0-9A-Fa-f:.]+/[0-9]+(,[0-9A-Fa-f:.]+/[0-9]+)*$ ]]; then say "$list"; fi
}

platform_settings() {
  local challenge=tlschallenge=true proxies
  if [[ -n $acme_provider ]]; then challenge=dnschallenge.provider=$acme_provider; fi
  # Without the subnets, Pocket ID believes the headers of every peer.
  proxies=''
  if ! $adopt; then proxies=$(subnets "$control"); fi
  sed -e "s|^DOMAIN=.*|DOMAIN=$domain|" -e "s|^HOST_IP=.*|HOST_IP=$host_ip|" \
    -e "s|^PLATFORM_NETWORK=.*|PLATFORM_NETWORK=$network|" -e "s|^ACME_EMAIL=.*|ACME_EMAIL=$acme_email|" \
    -e "s|^CONTROL_NETWORK=.*|CONTROL_NETWORK=$control|" -e "s|^POCKET_ID_UID=.*|POCKET_ID_UID=$pocket_id_uid|" \
    -e "s|^POCKET_ID_TRUST_PROXY=.*|POCKET_ID_TRUST_PROXY=${proxies:-true}|" \
    -e "s|^ACME_CHALLENGE=.*|ACME_CHALLENGE=$challenge|" -e "s|^NODEKEEP_VERSION=.*|NODEKEEP_VERSION=$version|" \
    -e "s|^NODEKEEP_GID=.*|NODEKEEP_GID=$(getent group nodekeep | cut -d: -f3)|" \
    -e "s|^NODEKEEP_OIDC_CLIENT_ID=.*|NODEKEEP_OIDC_CLIENT_ID=$client_id|" "$share/platform/platform.env.example"
  if [[ -n $issuer ]]; then printf '# OIDC provider, if it is not Pocket ID at id.DOMAIN.\nNODEKEEP_OIDC_ISSUER=%s\n' "$issuer"; fi
}

# Copies the files of a stack. It never replaces one that exists.
install_stack() {
  local stack=$1 source file mode
  source=$share/platform/$stack
  if $dry_run; then
    say "  would copy: $source to $platform/$stack, without replacing files"
    return
  fi
  while IFS= read -r -d '' file; do
    file=${file#"$source"/}
    if [[ $file != Dockerfile && ! -e $platform/$stack/$file ]]; then
      # Releases do not keep the modes of scripts.
      mode=$(stat -c %a "$source/$file")
      if [[ $file == *.sh ]]; then mode=755; fi
      install -D --mode="$mode" "$source/$file" "$platform/$stack/$file"
    fi
  done < <(find "$source" -type f -print0)
  ln -sfn ../platform.env "$platform/$stack/.env"
}

# Creates a key for a stack: create_key STACK FILE DATA OWNER COMMAND... It never creates a
# new key for existing data, which would become unreadable.
create_key() {
  local file=$platform/$1/secrets/$2 used=$3 owner=$4
  shift 4
  if [[ -s $file ]]; then return; fi
  if has_files "$used"; then
    die "$file is missing, but $used contains data that needs it. Restore the key from your copy."
  fi
  run install -d -m 0700 "${file%/*}"
  if $dry_run; then
    say "  would create a random key: $file"
    return
  fi
  (umask 077 && "$@" >"$file.new")
  chown "$owner:$owner" "$file.new"
  chmod 0400 "$file.new"
  mv "$file.new" "$file"
}

has_files() { [[ -d $1 && -n $(ls -A "$1") ]]; }

readonly setup_lock=$platform/traefik/dynamic/pocket-id-setup.yaml
readonly setup_password=$platform/pocket-id/secrets/setup_password

# Only a Pocket ID that has never run lacks an account for certain. The password stays when
# the lock is deleted, so that no later run locks Pocket ID again.
needs_setup_lock() { ! $adopt && [[ ! -e $setup_lock && ! -e $setup_password ]] && ! has_files "$data/pocket-id"; }

# Closes Pocket ID with a password until its first account exists: whoever opens its setup
# page first becomes its administrator, and the name of the host is public as soon as
# Traefik has asked for a certificate.
lock_setup() {
  local lock=$setup_lock password=$setup_password hash
  if $dry_run; then
    say "  would write: $lock, which asks for a password until the first account exists"
    return
  fi
  (umask 077 && openssl rand -hex 16 >"$password.new")
  hash=$(openssl passwd -apr1 -stdin <"$password.new")
  [[ $hash == \$apr1\$* ]] || die "openssl cannot hash the password for the setup of Pocket ID."
  # Traefik reads the routes as a template, in which only {{ }} has a meaning.
  write_file 0644 "$lock" <<EOF
# Lock for the setup of Pocket ID, written by install.sh. Until the first account exists,
# everyone who can open https://id.$domain/setup becomes the administrator of Pocket ID.
# This route takes precedence over the one in platform.yaml, and asks for the user
# "setup" and the password in $password.
#
# Delete this file as soon as your account exists. Until then, nobody else can sign in,
# and Nodekeep cannot reach Pocket ID.
http:
  routers:
    pocket-id-setup:
      rule: Host(\`id.{{ env "DOMAIN" }}\`)
      priority: 1000
      entryPoints: [websecure]
      middlewares: [pocket-id-setup]
      service: pocket-id
  middlewares:
    pocket-id-setup:
      basicAuth:
        realm: Setup of Pocket ID
        removeHeader: true
        users:
          - "setup:$hash"
EOF
  mv "$password.new" "$password"
}

install_platform() {
  local name
  step "Prepare the platform stacks"
  run install -d -m 0755 "$platform" "$data"
  # First, because the settings name the subnets of the network of Pocket ID.
  for name in "$control" "$network"; do
    if ! docker network inspect "$name" >/dev/null 2>&1; then run docker network create "$name"; fi
  done
  if [[ ! -e $platform/platform.env ]]; then
    if $dry_run; then
      say "  would write: $platform/platform.env"
    else
      platform_settings | write_file 0644 "$platform/platform.env"
    fi
  fi
  install_stack nodekeep
  if [[ ! -e $platform/nodekeep/launcher.json ]]; then
    write_file 0644 "$platform/nodekeep/launcher.json" <<<"{
  \"baseDomain\": \"$domain\",
  \"applications\": []
}"
  fi
  run install -d -m 0700 -o 65532 -g 65532 "$data/nodekeep"
  if $adopt; then return; fi

  install_stack traefik
  install_stack coredns
  install_stack pocket-id
  install_stack openbao
  if [[ -n $acme_provider && ! -e $platform/traefik/traefik.env ]]; then
    write_file 0600 "$platform/traefik/traefik.env" <<<"# Credentials for the DNS provider $acme_provider:
# https://doc.traefik.io/traefik/https/acme/#providers"
  fi
  create_key pocket-id encryption_key "$data/pocket-id" "$pocket_id_uid" openssl rand -base64 32
  create_key openbao unseal.key "$data/openbao" 65532 openssl rand 32
  if needs_setup_lock; then lock_setup; fi
  run install -d -m 0700 "$data/traefik"
  # Pocket ID has a user of its own. The agent accepts only the user of Nodekeep on its socket.
  run install -d -m 0700 -o "$pocket_id_uid" -g "$pocket_id_uid" "$data/pocket-id"
  run install -d -m 0700 -o 65532 -g 65532 "$data/openbao" "$data/openbao-audit"
}

# Traefik needs the credentials before it can use the DNS challenge.
waits_for_credentials() {
  [[ -n $acme_provider ]] && ! grep -qs '^[A-Z]' "$platform/traefik/traefik.env"
}

start_platform() {
  step "Start the containers"
  if ! $adopt; then
    if waits_for_credentials; then
      say "Traefik waits for credentials in $platform/traefik/traefik.env."
    else
      compose traefik up --detach
    fi
    $skip_dns || compose coredns up --detach
    compose pocket-id up --detach
    compose openbao up --detach
  fi
  if [[ -n $client_id ]]; then
    compose nodekeep up --detach
  else
    say "Nodekeep waits for its OIDC client ID."
  fi
}

enable_baseline() {
  step "Enable the host baseline"
  # The module apt of Ansible needs python3-apt, and does not install it during a check.
  local -a packages=()
  command -v ansible-playbook >/dev/null || packages+=(ansible-core)
  /usr/bin/python3 -c 'import apt' 2>/dev/null || packages+=(python3-apt)
  if ((${#packages[@]})); then install_packages --no-install-recommends "${packages[@]}"; fi
  install_playbook
  run install -D -m 0644 "$share/systemd/nodekeep-agent-baseline.conf" "$units/nodekeep-agent.service.d/zz-baseline.conf"
  if ! grep -qs '^NODEKEEP_AGENT_BASELINE_DIR=' "$settings/agent.env"; then
    if $dry_run; then
      say "  would add to $settings/agent.env: NODEKEEP_AGENT_BASELINE_DIR=$settings/baseline"
    else
      printf '\n# Playbook of the host baseline.\nNODEKEEP_AGENT_BASELINE_DIR=%s\n' "$settings/baseline" >>"$settings/agent.env"
    fi
  fi
}

show_next_steps() {
  local number=1
  next() {
    say "$number. $*"
    number=$((number + 1))
  }
  step "Next steps"
  if ! $adopt; then
    if waits_for_credentials; then
      next "Enter the credentials in $platform/traefik/traefik.env, then start Traefik:
   cd $platform/traefik && docker compose up -d"
    fi
    next "Let nodekeep.$domain and id.$domain resolve to $host_ip."
    if [[ ! -e $settings/openbao-approle.json ]]; then
      next "Initialize OpenBao, and store the recovery key offline. The second command asks for the root
   token, and revokes it at its end:
   docker exec -it openbao bao operator init -recovery-shares=1 -recovery-threshold=1
   bash $platform/openbao/setup.sh"
    fi
    next "Copy these keys to a safe place outside of this host, and keep them out of its backups.
   Backups are useless without them, and no longer secret with them:
   $platform/openbao/secrets/unseal.key
   $platform/pocket-id/secrets/encryption_key"
  else
    next "Route nodekeep.$domain to http://nodekeep-server:8080 in the network $control.
   $share/platform/traefik/dynamic/platform.yaml is an example for Traefik.
   Every container in that network reaches Nodekeep without the reverse proxy. A network for
   the two alone is safer; docs/guides/adopt-existing-host.md tells how to move them."
  fi
  if [[ -e $setup_lock ]] || { $dry_run && needs_setup_lock; }; then
    next "Create your account at https://id.$domain/setup now. Whoever opens that page first becomes
   the administrator of Pocket ID, so the browser asks for a password before:
   user:     setup
   password: $(cat "$setup_password" 2>/dev/null || echo 'in the file setup_password next to the key of Pocket ID')
   Then delete the lock. Until you do, nobody else can sign in, and Nodekeep cannot use Pocket ID:
   rm $setup_lock"
  elif [[ -z $client_id ]] && ! $adopt; then
    next "Create your account at https://id.$domain/setup, if you have none yet."
  fi
  if [[ -z $client_id ]]; then
    next "Create a public OIDC client with PKCE and the callback URL
   https://nodekeep.$domain/auth/callback, and put administrators into the group nodekeep-admins."
    next "Enter its ID as NODEKEEP_OIDC_CLIENT_ID in $platform/platform.env, then start Nodekeep:
   cd $platform/nodekeep && docker compose up -d"
  fi
  next "Check the installation: nodekeepctl doctor"
}

main() {
  parse_options "$@"
  check_options
  check_host
  local tool
  for tool in ip ss openssl; do
    command -v "$tool" >/dev/null || die "$tool is missing. Install it first (packages iproute2 and openssl)."
  done
  if [[ -z $version && -z $archive ]]; then
    version=$(installed_version)
  fi
  resolve_version
  load_settings
  check_existing
  show_plan
  work=$(mktemp -d)
  trap 'rm -rf -- "$work"' EXIT
  fetch_release
  install_docker
  install_agent
  if $baseline; then enable_baseline; fi
  start_agent
  build_image
  install_platform
  start_platform
  write_file 0644 "$share/VERSION" <<<"$version"
  check_backup_paths
  show_next_steps
  if $dry_run; then printf '\nThis was a dry run. Nothing was changed.\n'; fi
}

main "$@"
