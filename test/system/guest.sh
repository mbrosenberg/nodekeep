#!/usr/bin/env bash
# Runs on the machine that run.sh has created, as root. Never run it on a computer that
# you use: it installs Nodekeep.
#
#   guest.sh install ARCHIVE  installs Nodekeep, sets up OpenBao, and checks everything
#   guest.sh check            checks that everything runs
set -euo pipefail

readonly files=/root/nodekeep platform=/srv/nodekeep/platform domain=home.example.test
readonly containers=(traefik coredns pocket-id openbao nodekeep-server)
failures=0

ok() { echo "ok: $1"; }
failed() {
  echo "FAILED: $1"
  if [[ -n ${2:-} ]]; then printf '%s\n' "$2" | tail -n 30; fi
  failures=$((failures + 1))
}
# expect NAME COMMAND...: the command must succeed.
expect() {
  local name=$1 output
  shift
  if output=$("$@" 2>&1); then ok "$name"; else failed "$name" "$output"; fi
}
# within SECONDS COMMAND...: repeats the command until it succeeds.
within() {
  local end=$((SECONDS + $1))
  shift
  until "$@"; do
    if ((SECONDS >= end)); then return 1; fi
    sleep 2
  done
}

health() { [[ $(docker inspect --format '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$1") =~ ^(healthy|running)$ ]]; }
# Prints the status of a page behind Traefik: status HOST PATH [CURL_OPTION...]. The
# certificate is not valid, because no authority can verify the domain.
status() {
  local host=$1 path=$2
  shift 2
  curl --silent --insecure --max-time 10 --output /dev/null --write-out '%{http_code}' \
    --resolve "$host.$domain:443:127.0.0.1" "$@" "https://$host.$domain$path"
}
answers() {
  local code=$1
  shift
  [[ $(status "$@") == "$code" ]]
}
uninitialized() { grep -q '"initialized": false' <<<"$(docker exec openbao bao status -format=json)"; }
address() { sed -n 's/^HOST_IP=//p' "$platform/platform.env"; }
resolves() { [[ $(dig +short +time=2 +tries=1 "@$(address)" "$1") == "$2" ]]; }

install() {
  local archive=$1 output token
  if [[ -f $files/proxy.crt ]]; then
    cp "$files/proxy.crt" /usr/local/share/ca-certificates/
    update-ca-certificates >/dev/null
  fi
  apt-get update -qq
  DEBIAN_FRONTEND=noninteractive apt-get install -y -qq curl openssl iproute2 dnsutils >/dev/null
  # No request may reach Let's Encrypt from a test.
  command install -d "$platform/traefik"
  cat >"$platform/traefik/compose.override.yaml" <<'EOF'
services:
  traefik:
    extra_hosts: ["acme-v02.api.letsencrypt.org:127.0.0.1"]
EOF
  local -a options=(--domain "$domain" --acme-email alex@example.com --oidc-client-id nodekeep
    --archive "$files/$archive" --checksums "$files/checksums.txt")
  expect "The installer shows a plan without changes" bash "$files/install.sh" "${options[@]}" --dry-run
  expect "The dry run installs nothing" test ! -e /usr/local/share/nodekeep
  output=$(bash "$files/install.sh" "${options[@]}" 2>&1) || {
    failed "The installer succeeds" "$output"
    exit 1
  }
  ok "The installer succeeds"
  expect "The installer can run again" bash "$files/install.sh" "${options[@]}"

  expect "OpenBao waits for its initialization" within 60 uninitialized
  output=$(docker exec openbao bao operator init -recovery-shares=1 -recovery-threshold=1 -format=json)
  token=$(sed -n 's/.*"root_token": "\(.*\)".*/\1/p' <<<"$output")
  BAO_TOKEN=$token expect "OpenBao is set up" bash "$platform/openbao/setup.sh" </dev/null
  if docker exec --env BAO_TOKEN="$token" openbao bao token lookup >/dev/null 2>&1; then
    failed "The root token is revoked"
  else
    ok "The root token is revoked"
  fi
}

check() {
  local container password file
  expect "The agent answers" within 60 nodekeepctl health --socket /run/nodekeep/agent.sock
  for container in "${containers[@]}"; do
    expect "$container runs" within 120 health "$container"
  done
  expect "Nobody but root and nodekeep may open the socket" \
    test "$(stat -c '%a %U %G' /run/nodekeep/agent.sock)" = "660 root nodekeep"
  expect "OpenBao opens by itself" docker exec openbao bao status

  password=$(cat "$platform/pocket-id/secrets/setup_password")
  expect "The setup of Pocket ID asks for a password" within 30 answers 401 id /setup
  expect "The password opens the setup" answers 200 id /setup --user "setup:$password"
  expect "Nodekeep answers behind Traefik" within 30 answers 200 nodekeep /healthz
  expect "HTTP leads to HTTPS" test "$(curl --silent --output /dev/null --write-out '%{redirect_url}' \
    --header "Host: nodekeep.$domain" http://127.0.0.1/)" = "https://nodekeep.$domain/"
  expect "CoreDNS answers for the domain" resolves "nodekeep.$domain" "$(address)"

  for file in "$platform/openbao/secrets/unseal.key" "$platform/pocket-id/secrets/encryption_key" \
    /etc/nodekeep/openbao-approle.json; do
    expect "Only its owner can read ${file##*/}" test "$(stat -c %a "$file" | cut -c2-)" = 00
  done
  expect "nodekeepctl doctor finds no problem" nodekeepctl doctor
  echo "Memory: $(free --mega | awk '/^Mem:/ { print $3 " of " $2 " MB used" }')"
}

[[ $EUID -eq 0 && -d $files ]] || { echo "Only run.sh starts this script." >&2; exit 1; }
case ${1:-} in
  install)
    install "$2"
    check
    ;;
  check) check ;;
  *) exit 2 ;;
esac
if ((failures > 0)); then
  echo "$failures checks failed"
  exit 1
fi
