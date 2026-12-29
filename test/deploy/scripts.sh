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

fake docker </dev/null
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

# --- Drop-ins. The network drop-in would limit the agent if systemd read it last.
reset 1.0.0 1.0.0
fake ansible-playbook </dev/null
run_test script install.sh 'dry_run=true; enable_baseline'
expect "The drop-in of the baseline is installed" prints 'nodekeep-agent.service.d/zz-baseline.conf'
last=$(printf '%s\n' network.conf backups.conf updates.conf zz-baseline.conf | LC_ALL=C sort | tail -n 1)
expect "systemd reads it last" test "$last" = zz-baseline.conf
cp "$deploy/systemd/nodekeep-agent-baseline.conf" "$root/share/systemd/"
echo '# older' | tee -a "$root/share/systemd/nodekeep-agent-baseline.conf" >"$root/units/nodekeep-agent.service.d/zz-baseline.conf"
cp "$root/share/systemd/nodekeep-agent-baseline.conf" "$root/units/nodekeep-agent.service.d/zz-baseline.conf"
run_test script install.sh "release=$root/release; install_files"
expect "The drop-in is updated" cmp "$deploy/systemd/nodekeep-agent-baseline.conf" "$root/units/nodekeep-agent.service.d/zz-baseline.conf"
echo '# local' >>"$root/units/nodekeep-agent.service.d/zz-baseline.conf"
run_test script install.sh "release=$root/release; install_files"
expect "Local changes of the drop-in are reported" prints 'zz-baseline.conf has local changes'
expect "Local changes of the drop-in stay" grep -q '^# local' "$root/units/nodekeep-agent.service.d/zz-baseline.conf"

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

# --- Credentials for OpenBao. The secret IDs are files.
fake docker <<'END'
[[ "$1 $2 $3 $4 $5 $6" == "exec -i -e BAO_TOKEN openbao bao" && $BAO_TOKEN == root ]] || { echo "permission denied" >&2; exit 2; }
shift 6
echo "$*" >>"$root/calls"
case "$*" in
  "secrets list"*) echo '{"secret/": {}}' ;;
  "auth list"*) echo '{"approle/": {}}' ;;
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
setup() { bash "$deploy/platform/openbao/setup.sh" </dev/null; }
run_test setup
expect "The first credentials are created" succeeds
touch "$root/ids/00000000-0000-4000-8000-000000000000"
first=$(cat "$root/approle.json")
run_test setup
expect "The credentials are replaced" test "$first" != "$(cat "$root/approle.json")"
expect "Only the new credentials are valid" test "$(ls "$root/ids")" = "$(sed 's/.*"secret_id":"\([^"]*\)".*/\1/' "$root/approle.json")"
expect "The command for revoking the token passes it" prints 'docker exec -e BAO_TOKEN openbao bao token revoke -self'
touch "$root/broken"
last=$(cat "$root/approle.json")
run_test setup
expect "Unknown old credentials are an error" fails
expect "The credentials stay then" test "$last" = "$(cat "$root/approle.json")"
if command -v script >/dev/null; then
  rm "$root/broken"
  # A terminal is needed for the question. "command" skips the function of the same name.
  run_test command script --quiet --return --command "bash '$deploy/platform/openbao/setup.sh'" /dev/null <<<y
  expect "The token is revoked after a confirmation" calls 'token revoke -self'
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
