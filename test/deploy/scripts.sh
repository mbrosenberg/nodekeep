#!/usr/bin/env bash
# Tests functions of the deployment scripts, and the command of the nightly backup. All
# paths lead into a temporary directory, and fake programs replace Docker and others.
# shellcheck disable=SC2016 # Other shells expand many of the strings here.
set -euo pipefail

deploy=$(cd "$(dirname "${BASH_SOURCE[0]}")/../../deploy" && pwd)
root=$(mktemp -d)
trap 'rm -rf -- "$root"' EXIT
mkdir "$root/bin"
export PATH="$root/bin:$PATH" root

failures=0
output='' status=0
# run_test COMMAND...: keeps the output and the status.
run_test() { output=$("$@" 2>&1) && status=0 || status=$?; }
expect() {
  local name=$1
  shift
  if "$@"; then
    echo "ok: $name"
  else
    echo "FAILED: $name"
    printf '%s\n' "status $status" "$output"
    failures=$((failures + 1))
  fi
}
succeeds() { [[ $status -eq 0 ]]; }
fails() { [[ $status -ne 0 ]]; }
prints() { grep -qF -- "$1" <<<"$output"; }
calls() { grep -qxF -- "$1" "$root/calls"; }
not() { ! "$@"; }

fake() {
  { echo '#!/bin/bash'; cat; } >"$root/bin/$1"
  chmod 0755 "$root/bin/$1"
}

# script NAME COMMANDS: runs commands with the functions of install.sh or upgrade.sh. The
# last line of these scripts calls main.
script() {
  {
    sed -e '$d' -e "s|^readonly share=.*|readonly share=$root/share|" \
      -e "s|^readonly settings=.*|readonly settings=$root/settings|" \
      -e "s|^readonly platform=.*|readonly platform=$root/platform|" \
      -e "s|^readonly units=.*|readonly units=$root/units|" \
      -e "s|^readonly programs=.*|readonly programs=$root/programs|" \
      -e "s|/usr/local/|$root/local/|g" -e "s|/etc/tmpfiles.d|$root/tmpfiles.d|g" "$deploy/$1"
    printf '%s\n' "$2"
  } >"$root/script"
  bash "$root/script"
}

# reset VERSION NODEKEEP_VERSION [SETTING...]: prepares an installation.
reset() {
  rm -rf -- "$root/share" "$root/settings" "$root/platform" "$root/units" "$root/release" "$root/local"
  mkdir -p "$root/share" "$root/settings" "$root/platform" "$root/units/nodekeep-agent.service.d" "$root/release" "$root/local"
  cp -R "$deploy" "$root/release/deploy"
  cp -R "$deploy/systemd" "$root/share/systemd"
  touch "$root/release/nodekeep-agent" "$root/release/nodekeepctl"
  : >"$root/calls"
  if [[ -n $1 ]]; then echo "$1" >"$root/share/VERSION"; fi
  if [[ -n $2 ]]; then
    printf '%s\n' DOMAIN=home.example.dev HOST_IP=192.0.2.10 DATA_DIR=/srv/data PLATFORM_NETWORK=platform \
      ACME_EMAIL=alex@example.com "NODEKEEP_VERSION=$2" "${@:3}" >"$root/platform/platform.env"
  fi
}

# --- The installed version
reset 1.0.0 1.0.0
run_test script install.sh "release=$root/release; install_files"
expect "The old version is known until the installation is complete" test "$(cat "$root/share/VERSION")" = 1.0.0
expect "The reference files are replaced" test -f "$root/share/platform/nodekeep/compose.yaml"
# The agent starts this copy when an administrator upgrades Nodekeep from its interface.
unit=$deploy/systemd/nodekeep-agent.service
expect "The upgrade script is among them" test -f "$root/share/upgrade.sh"
expect "The unit names that upgrade script" grep -qx \
  "Environment=NODEKEEP_AGENT_UPGRADE_SCRIPT=$(sed -n 's/^readonly share=//p' "$deploy/install.sh")/upgrade.sh" "$unit"

fake docker <<<'if [[ $1 == version ]]; then echo 1.44; fi'
existing='adopt=true network=platform; check_existing'
reset '' 1.0.0
run_test script install.sh 'installed_version'
expect "An incomplete installation has the version of the stacks" test "$output" = 1.0.0
run_test script install.sh "version=1.1.0; $existing"
expect "An incomplete installation refuses another version" fails
expect "It asks to complete the installation" prints 'The installation of Nodekeep 1.0.0 is incomplete'
run_test script install.sh "version=1.0.0; $existing"
expect "An incomplete installation can be completed" succeeds
run_test script upgrade.sh 'version=1.1.0; check_installation'
expect "An incomplete installation cannot be upgraded" prints 'Run install.sh again first'
reset 1.0.0 1.0.0
run_test script install.sh "version=1.1.0; $existing"
expect "install.sh does not upgrade" prints 'Use upgrade.sh to change to 1.1.0'
reset 1.0.0 1.1.0
run_test script install.sh "version=1.0.0; $existing"
expect "The stacks must have the same version" prints 'has NODEKEEP_VERSION=1.1.0, not 1.0.0'

# --- Drop-ins. The network drop-in would limit the agent if systemd read it after one that
# removes the sandbox.
reset 1.0.0 1.0.0
fake ansible-playbook </dev/null
run_test script install.sh 'dry_run=true; enable_baseline'
expect "The drop-in of the baseline is installed" prints 'nodekeep-agent.service.d/zz-baseline.conf'
expect "The drop-in of the firewall switches the firewall on" grep -qx 'Environment=NODEKEEP_AGENT_FIREWALL=true' \
  "$deploy/systemd/nodekeep-agent-firewall.conf"
# The agent asks the kernel for the network interfaces to find out whether it has network
# access, and looks for newer images and releases only then.
expect "The network drop-in lets the agent see the network interfaces" grep -q '^RestrictAddressFamilies=.* AF_NETLINK$' \
  "$deploy/systemd/nodekeep-agent-network.conf"
for name in baseline firewall; do
  installed=$root/units/nodekeep-agent.service.d/zz-$name.conf
  last=$(printf '%s\n' network.conf backups.conf updates.conf "zz-$name.conf" | LC_ALL=C sort | tail -n 1)
  expect "systemd reads the drop-in last ($name)" test "$last" = "zz-$name.conf"
  for installer in install.sh upgrade.sh; do
    cp "$deploy/systemd/nodekeep-agent-$name.conf" "$root/share/systemd/"
    echo '# older' >>"$root/share/systemd/nodekeep-agent-$name.conf"
    cp "$root/share/systemd/nodekeep-agent-$name.conf" "$installed"
    run_test script "$installer" "release=$root/release; install_files"
    expect "The drop-in is updated ($name, $installer)" cmp "$deploy/systemd/nodekeep-agent-$name.conf" "$installed"
  done
  echo '# local' >>"$installed"
  run_test script install.sh "release=$root/release; install_files"
  expect "Local changes of the drop-in are reported ($name)" prints "zz-$name.conf has local changes"
  expect "Local changes of the drop-in stay ($name)" grep -q '^# local' "$installed"
done

# --- Packages for the baseline
if ! /usr/bin/python3 -c 'import apt' 2>/dev/null; then
  run_test script install.sh 'dry_run=true; enable_baseline'
  expect "python3-apt is installed, also if Ansible exists" grep -q 'apt-get install .* python3-apt$' <<<"$output"
fi

# --- Options that differ from the settings
load='load_settings; echo "provider=$acme_provider"; if waits_for_credentials; then echo waits; fi'
for option in 'domain=other.example.dev' 'acme_email=sam@example.com' 'acme_provider=example' 'host_ip=192.0.2.11' \
  'issuer=https://login.example.net' 'client_id=other' 'network=proxy'; do
  reset 1.0.0 1.0.0 ACME_CHALLENGE=tlschallenge=true NODEKEEP_OIDC_CLIENT_ID=nodekeep
  run_test script install.sh "$option; $load"
  expect "Another value is refused: $option" fails
  expect "The message names the file: $option" prints 'platform.env has another value for'
done
reset 1.0.0 1.0.0 ACME_CHALLENGE=dnschallenge.provider=example NODEKEEP_OIDC_CLIENT_ID=nodekeep
run_test script install.sh "domain=home.example.dev acme_email=alex@example.com acme_provider=example host_ip=192.0.2.10
issuer=https://id.home.example.dev client_id=nodekeep network=platform; $load"
expect "The same values are accepted" succeeds
run_test script install.sh "$load"
expect "The DNS provider comes from the file" prints 'provider=example'
expect "Traefik waits for its credentials" grep -qx waits <<<"$output"
reset 1.0.0 1.0.0 ACME_CHALLENGE=tlschallenge=true
run_test script install.sh "$load"
expect "Traefik does not wait without a DNS provider" not grep -qx waits <<<"$output"

# --- A failed upgrade whose old agent does not start either
fake docker <<<'echo "docker $*" >>"$root/calls"'
fake systemctl <<<'echo "systemctl $*" >>"$root/calls"'
fake nodekeepctl <<<'[[ ! -e $root/broken ]]'
fake sleep </dev/null
restore='set +e; (restore); echo "restore: $?"'
for agent in broken healthy; do
  reset 1.0.0 1.0.0
  mkdir -p "$root/programs" "$root/data" "$root/platform/nodekeep" "$root/backup/"{data,programs,units,share,settings}
  touch "$root/backup/programs/nodekeepctl"
  echo 1.0.0 >"$root/backup/share/VERSION"
  cp "$root/platform/platform.env" "$root/backup/platform.env"
  rm -f "$root/broken"
  if [[ $agent == broken ]]; then touch "$root/broken"; fi
  run_test script upgrade.sh "installed=1.0.0 version=1.1.0 server=true data=$root/data backup=$root/backup; $restore"
  expect "A rollback starts the server ($agent agent)" calls 'docker compose up --detach --wait --wait-timeout 120'
  if [[ $agent == broken ]]; then
    expect "A rollback reports an agent that does not answer" prints 'but its agent does not answer'
    expect "Such a rollback is not a success" prints 'restore: 1'
  else
    expect "A rollback with a healthy agent succeeds" prints 'restore: 0'
  fi
  rm -rf -- "$root/data" "$root/backup"
done

# --- The latest release
fake curl <<'END'
echo "curl $*" >>"$root/calls"
echo https://github.com/example/nodekeep/releases/tag/v1.2.3
END
reset 1.0.0 1.0.0
run_test script install.sh 'resolve_version; echo "version=$version"'
expect "The latest release is found" prints 'version=1.2.3'
expect "The lookup refuses old versions of TLS" grep -q -- "^curl .*--proto =https --tlsv1.2 .*releases/latest" "$root/calls"
rm "$root/bin/curl"

# --- Networks, users, and keys of the platform stacks. Only root can set owners.
mkdir "$root/networks"
export docker_api=1.44
fake docker <<'END'
case "$1 $2" in
  "version --format") echo "$docker_api" ;;
  "network inspect")
    if [[ $3 == --format ]]; then
      [[ -e $root/networks/$5 ]] && printf '%s\n' 172.30.0.0/16 fd00:30::/64 ''
    else
      [[ -e $root/networks/$3 ]]
    fi
    ;;
  "network create")
    touch "$root/networks/$3"
    echo "docker $*" >>"$root/calls"
    ;;
esac
END
fake chown <<<'echo "chown $*" >>"$root/calls"'
fake install <<'END'
arguments=()
while (($#)); do
  case $1 in
    -o | -g)
      echo "install $1 $2 ${*: -1}" >>"$root/calls"
      shift
      ;;
    *) arguments+=("$1") ;;
  esac
  shift
done
exec /usr/bin/install "${arguments[@]}"
END
fake ss </dev/null
fresh='adopt=false domain=home.example.dev acme_email=alex@example.com host_ip=192.0.2.10 version=1.0.0 architecture=amd64'
prepare() {
  reset '' ''
  rm -rf -- "$root/data" "$root/networks"/*
  cp -R "$deploy/platform" "$root/share/platform"
}
lock=$root/platform/traefik/dynamic/pocket-id-setup.yaml
password=$root/platform/pocket-id/secrets/setup_password

prepare
run_test script install.sh "$fresh; data=$root/data; load_settings; data=$root/data; check_existing; show_plan; install_platform; show_next_steps"
expect "A new installation succeeds" succeeds
expect "The plan names both networks" prints 'Networks:  nodekeep-control for Nodekeep and Pocket ID, platform for applications'
expect "The network of the control plane is created" calls 'docker network create nodekeep-control'
expect "The network of the applications is created" calls 'docker network create platform'
expect "The settings name the network of the control plane" grep -qx 'CONTROL_NETWORK=nodekeep-control' "$root/platform/platform.env"
expect "The settings name the network of the applications" grep -qx 'PLATFORM_NETWORK=platform' "$root/platform/platform.env"
expect "Pocket ID believes the proxies of its network only" grep -qx 'POCKET_ID_TRUST_PROXY=172.30.0.0/16,fd00:30::/64' "$root/platform/platform.env"
expect "Pocket ID gets a user of its own" grep -qx 'POCKET_ID_UID=65531' "$root/platform/platform.env"
expect "Its key belongs to that user" calls "chown 65531:65531 $root/platform/pocket-id/secrets/encryption_key.new"
expect "Its data belongs to that user" calls "install -o 65531 $root/data/pocket-id"
expect "The key of OpenBao belongs to its user" calls "chown 65532:65532 $root/platform/openbao/secrets/unseal.key.new"
expect "The data of Nodekeep belongs to its user" calls "install -o 65532 $root/data/nodekeep"
expect "The audit log of OpenBao has a directory" test -d "$root/data/openbao-audit"
expect "The script of OpenBao can be executed" test -x "$root/platform/openbao/setup.sh"
expect "The next steps run it with bash" prints "bash $root/platform/openbao/setup.sh"
expect "The setup of Pocket ID is locked" grep -q '^          - "setup:\$apr1\$' "$lock"
expect "The lock takes precedence over the route of Pocket ID" grep -qx '      priority: 1000' "$lock"
expect "The lock applies to the whole of Pocket ID" grep -qxF '      rule: Host(`id.{{ env "DOMAIN" }}`)' "$lock"
expect "Only root can read the password of the lock" test "$(stat -c %a "$password")" = 600
hash=$(sed -n 's/.*"setup:\(.*\)"$/\1/p' "$lock")
salt=$(cut -d'$' -f3 <<<"$hash")
expect "The lock accepts the password" test "$(openssl passwd -apr1 -salt "$salt" "$(cat "$password")")" = "$hash"
expect "The next steps name the password" prints "password: $(cat "$password")"
expect "The next steps tell how to remove the lock" prints "rm $lock"
before=$(cat "$lock")
run_test script install.sh "$fresh; load_settings; check_existing; install_platform"
expect "A second run keeps the lock" test "$before" = "$(cat "$lock")"
expect "A second run keeps the user of Pocket ID" calls "install -o 65531 $root/data/pocket-id"
rm "$lock"
run_test script install.sh "$fresh; load_settings; check_existing; install_platform; show_next_steps"
expect "A removed lock stays away" not test -e "$lock"
expect "The next steps no longer name a password" not prints 'password:'

prepare
mkdir -p "$root/data/pocket-id" "$root/platform/pocket-id/secrets"
touch "$root/data/pocket-id/pocket-id.db"
echo key >"$root/platform/pocket-id/secrets/encryption_key"
printf '%s\n' DOMAIN=home.example.dev HOST_IP=192.0.2.10 "DATA_DIR=$root/data" PLATFORM_NETWORK=platform \
  ACME_EMAIL=alex@example.com NODEKEEP_VERSION=1.0.0 >"$root/platform/platform.env"
run_test script install.sh "adopt=false version=1.0.0; load_settings; check_existing; install_platform"
expect "An older installation can run the installer again" succeeds
expect "A Pocket ID with data is not locked" not test -e "$lock"
expect "Its data keeps the previous user" calls "install -o 65532 $root/data/pocket-id"
expect "Its settings stay as they are" not grep -q CONTROL_NETWORK "$root/platform/platform.env"

prepare
run_test script install.sh "$fresh; dry_run=true; data=$root/data; load_settings; data=$root/data; check_existing; install_platform; show_next_steps"
expect "A dry run announces the lock" prints "would write: $lock"
expect "A dry run writes no lock" not test -e "$lock"
expect "A dry run creates no network" not calls 'docker network create nodekeep-control'

prepare
run_test script install.sh "$fresh; network=nodekeep-control; load_settings; check_existing"
expect "The applications cannot share the network of the control plane" prints 'The applications need another network'
prepare
docker_api=1.43
run_test script install.sh "$fresh; load_settings; check_existing; install_platform"
docker_api=1.44
expect "A Docker that is too old is refused" prints 'Nodekeep needs Docker Engine 25 or later'
expect "Nothing is installed with it" not test -e "$root/platform/platform.env"
prepare
touch "$root/networks/proxy"
run_test script install.sh "adopt=true network=proxy domain=home.example.dev host_ip=192.0.2.10 version=1.0.0 architecture=amd64
data=$root/data; load_settings; data=$root/data; check_existing; show_plan; install_platform; show_next_steps"
expect "An adopted host succeeds" succeeds
expect "Nodekeep joins the network of the existing proxy" grep -qx 'CONTROL_NETWORK=proxy' "$root/platform/platform.env"
expect "No other network is created for it" not grep -q '^docker network create' "$root/calls"
expect "An adopted Pocket ID is not locked" not test -e "$lock"
expect "The next steps warn about a shared network" prints 'A network for'
rm "$root/bin/chown" "$root/bin/install" "$root/bin/ss"

# --- Backups must not contain the key of OpenBao next to its data
reset 1.0.0 1.0.0
mkdir -p "$root/platform/openbao/secrets"
touch "$root/platform/openbao/secrets/unseal.key"
run_test script install.sh "adopt=false data=$root/data; agent_settings"
suggested=$(sed -n 's/^#NODEKEEP_AGENT_BACKUP_PATHS=//p' <<<"$output")
expect "The installer suggests paths to back up" test -n "$suggested"
expect "The suggestion contains the data" grep -q "^$root/data," <<<"$suggested"
echo "NODEKEEP_AGENT_BACKUP_PATHS=$suggested" >"$root/settings/agent.env"
for name in install.sh upgrade.sh; do
  run_test script "$name" 'check_backup_paths'
  expect "The suggested paths leave out the key ($name)" not prints 'the key'
done
for paths in "$root" "/etc, $root/platform/ " "$root/platform/openbao" "$root/platform/openbao/secrets" /; do
  echo "NODEKEEP_AGENT_BACKUP_PATHS=$paths" >"$root/settings/agent.env"
  for name in install.sh upgrade.sh; do
    run_test script "$name" 'check_backup_paths'
    expect "A backup with the key is reported ($name): \"${paths//$root/}\"" prints 'that unseals OpenBao, next to the data'
  done
done
rm "$root/platform/openbao/secrets/unseal.key"
run_test script upgrade.sh 'check_backup_paths'
expect "Without a key, there is nothing to report" not prints 'the key'

# --- An upgrade leaves the networks as they are, and says so
reset 1.0.0 1.0.0
mkdir "$root/platform/nodekeep"
printf '%s\n' 'services:' '  nodekeep:' '    networks: [platform]' >"$root/platform/nodekeep/compose.yaml"
run_test script upgrade.sh 'check_networks'
expect "An upgrade reports a shared network" prints 'Separate the networks'
cp "$deploy/platform/nodekeep/compose.yaml" "$root/platform/nodekeep/compose.yaml"
run_test script upgrade.sh 'check_networks'
expect "An upgrade is silent about separate networks" not prints 'Separate the networks'

# --- No platform container is in the network of the applications, except Traefik
for stack in nodekeep pocket-id; do
  expect "$stack is in the network of the control plane only" test "$(grep -c '^    networks: \[control\]$' "$deploy/platform/$stack/compose.yaml")" = 1
  expect "$stack does not know the network of the applications" not grep -q PLATFORM_NETWORK "$deploy/platform/$stack/compose.yaml"
done
expect "OpenBao has no network" grep -qx '    network_mode: none' "$deploy/platform/openbao/compose.yaml"
for file in "$deploy"/platform/*/compose.yaml "$deploy"/examples/config-repo/stacks/*/compose.yaml; do
  services=$(grep -c '^    image:' "$file")
  expect "Every service drops all capabilities: ${file#"$deploy"/}" test "$(grep -c '^    cap_drop: \[ALL\]$' "$file")" = "$services"
done
expect "The example stacks stay out of the network of the control plane" not grep -rq 'nodekeep-control\|CONTROL_NETWORK' \
  --include=compose.yaml "$deploy/examples"
for name in CONTROL_NETWORK POCKET_ID_UID POCKET_ID_TRUST_PROXY; do
  expect "The example settings contain $name" grep -q "^$name=." "$deploy/platform/platform.env.example"
done

# --- The secrets of a stack with a secrets.yaml. The agent writes them where the unit lets
# it, and where the example stack looks for them.
secrets=$(sed -n 's/^Environment=NODEKEEP_AGENT_SECRETS_DIR=//p' "$unit")
expect "The unit names a directory in memory for the secrets" test "$secrets" != "${secrets#/run/}"
expect "systemd creates that directory" grep -qx "RuntimeDirectory=${secrets#/run/}" "$unit"
expect "Only root can open it" grep -qx 'RuntimeDirectoryMode=0700' "$unit"
expect "It stays when the agent restarts" grep -qx 'RuntimeDirectoryPreserve=yes' "$unit"
expect "The example stack reads its secrets there" grep -qx "      - $secrets/budget/secrets.env" \
  "$deploy/examples/config-repo/stacks/budget/compose.yaml"

# --- Credentials for OpenBao. The secret IDs are files.
fake docker <<'END'
[[ "$1 $2 $3 $4 $5 $6" == "exec -i -e BAO_TOKEN openbao bao" && $BAO_TOKEN == root ]] || { echo "permission denied" >&2; exit 2; }
shift 6
echo "$*" >>"$root/calls"
case "$*" in
  "secrets list"*) echo '{"secret/": {}}' ;;
  "auth list"*) echo '{"approle/": {}}' ;;
  "audit list"*) if [[ -e $root/audit ]]; then echo '{"file/": {}}'; else echo "No audit devices are enabled." >&2; exit 2; fi ;;
  "policy write"*) cat >/dev/null ;;
  *role-id) echo role ;;
  "list "*)
    [[ ! -e $root/broken ]] || { echo "Error listing" >&2; exit 2; }
    if [[ -z $(ls "$root/ids") ]]; then echo '{}'; exit 2; fi
    for id in "$root/ids/"*; do echo "  \"${id##*/}\","; done
    ;;
  *destroy*) rm "$root/ids/${!##*=}" ;;
  *"-field=secret_id"*)
    id=$(cat /proc/sys/kernel/random/uuid)
    touch "$root/ids/$id"
    echo "$id"
    ;;
esac
END
rm -f "$root/broken"
mkdir "$root/ids"
export BAO_TOKEN=root NODEKEEP_APPROLE_FILE="$root/approle.json"
setup() { bash "$deploy/platform/openbao/setup.sh" "$@" </dev/null; }
: >"$root/calls"
run_test setup
expect "The first credentials are created" succeeds
expect "The tokens of the agent have its policy only, and the credentials expire" calls \
  'write auth/approle/role/nodekeep token_policies=nodekeep token_no_default_policy=true token_ttl=1h secret_id_num_uses=0 secret_id_ttl=8760h'
expect "The root token is revoked without a terminal" calls 'token revoke -self'
expect "The end of the credentials is announced" prints 'These credentials expire after 8760h'
expect "A missing audit log is reported" prints 'OpenBao keeps no audit log'
touch "$root/audit"
run_test setup
expect "An audit log is not reported" not prints 'OpenBao keeps no audit log'
for keep in '--keep-root-token' 'NODEKEEP_KEEP_ROOT_TOKEN=1'; do
  : >"$root/calls"
  if [[ $keep == --* ]]; then run_test setup "$keep"; else run_test env "$keep" bash "$deploy/platform/openbao/setup.sh" </dev/null; fi
  expect "The root token can be kept: $keep" not calls 'token revoke -self'
  expect "The command for revoking the token passes it: $keep" prints 'docker exec -e BAO_TOKEN openbao bao token revoke -self'
done
run_test env NODEKEEP_SECRET_ID_TTL=0 bash "$deploy/platform/openbao/setup.sh" </dev/null
expect "Credentials without an end are possible" calls \
  'write auth/approle/role/nodekeep token_policies=nodekeep token_no_default_policy=true token_ttl=1h secret_id_num_uses=0 secret_id_ttl=0'
expect "Credentials without an end are announced" prints 'These credentials never expire'
: >"$root/calls"
run_test env NODEKEEP_SECRET_ID_TTL='1h; reboot' bash "$deploy/platform/openbao/setup.sh" </dev/null
expect "An invalid duration is refused" fails
expect "Nothing is changed then" not test -s "$root/calls"
run_test setup --unknown
expect "An unknown option is refused" fails
run_test setup --help
expect "The help describes the hidden prompt" prints 'It asks for the root token without showing it'
rm -f "$root/ids"/*
touch "$root/ids/00000000-0000-4000-8000-000000000000"
first=$(cat "$root/approle.json")
run_test setup
expect "The credentials are replaced" test "$first" != "$(cat "$root/approle.json")"
expect "Only the new credentials are valid" test "$(ls "$root/ids")" = "$(sed 's/.*"secret_id":"\([^"]*\)".*/\1/' "$root/approle.json")"
touch "$root/broken"
last=$(cat "$root/approle.json")
run_test setup
expect "Unknown old credentials are an error" fails
expect "The credentials stay then" test "$last" = "$(cat "$root/approle.json")"
if command -v script >/dev/null; then
  rm "$root/broken"
  # A terminal is needed for the question. "command" skips the function of the same name.
  : >"$root/calls"
  run_test command script --quiet --return --command "bash '$deploy/platform/openbao/setup.sh'" /dev/null <<<n
  expect "The token stays after a refusal" not calls 'token revoke -self'
  run_test command script --quiet --return --command "bash '$deploy/platform/openbao/setup.sh'" /dev/null <<<''
  expect "The token is revoked unless the answer is no" calls 'token revoke -self'
fi

# --- The nightly backup. This decodes the command as systemd does.
command=$(sed -n "/^ExecStart=/,/'\$/p" "$deploy/systemd/nodekeep-backup.service" |
  sed -e "s|^ExecStart=/bin/sh -eufc '||" -e "s|'\$||" -e 's|\\$||' -e 's|\$\$|$|g' -e 's|%%|%|g')
fake restic <<<'printf "<%s>" "$@"; echo " $RESTIC_REPOSITORY $RESTIC_PASSWORD_FILE"'
mkdir "$root/a b" "$root/c"
backup() {
  env NODEKEEP_AGENT_RESTIC_REPOSITORY=/mnt/backup NODEKEEP_AGENT_RESTIC_PASSWORD_FILE=/etc/password \
    NODEKEEP_AGENT_BACKUP_PATHS="$1" /bin/sh -eufc "$command"
}
run_test backup "$root/c"
expect "One path is backed up" test "$output" = "<backup><--tag><nightly><--><$root/c> /mnt/backup /etc/password"
run_test backup " $root/a b ,  $root/c"
expect "Spaces around paths are ignored" test "$output" = "<backup><--tag><nightly><--><$root/a b><$root/c> /mnt/backup /etc/password"
for paths in "$root/c,$root/missing" "$root/c, relative" "$root/c,," "$root/*" ''; do
  run_test backup "$paths"
  expect "Paths are refused: \"${paths//$root/}\"" fails
  expect "Nothing is backed up then" not prints '<backup>'
done

if ((failures)); then
  echo "$failures checks failed"
  exit 1
fi
