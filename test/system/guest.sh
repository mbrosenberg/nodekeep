#!/usr/bin/env bash
# The phases of the system test. run.sh runs them on the machine that it has created, as
# root. Never run this on a computer that you use: it installs Nodekeep.
set -euo pipefail

readonly files=/root/nodekeep platform=/srv/nodekeep/platform domain=home.example.test
failures=0

# expect NAME COMMAND...: the command must succeed. The test continues if it does not.
expect() {
  local name=$1 output
  shift
  if output=$("$@" 2>&1); then
    echo "ok: $name"
  else
    echo "FAILED: $name"
    tail -n 40 <<<"$output"
    failures=$((failures + 1))
  fi
}
# prints VALUE COMMAND...: the command must print exactly this.
prints() {
  local want=$1 got
  shift
  got=$("$@" 2>&1) || true
  [[ $got == "$want" ]] || {
    echo "expected \"$want\", not \"$got\""
    return 1
  }
}
fails() { ! "$@"; }
# within SECONDS COMMAND...: repeats the command until it succeeds.
within() {
  local end=$((SECONDS + $1))
  shift
  until "$@"; do
    if ((SECONDS >= end)); then return 1; fi
    sleep 2
  done
}

# Prints the status of a page behind Traefik: page HOST PATH [CURL_OPTION...]. The
# certificate is not valid, because no authority can verify the domain.
page() {
  local host=$1 path=$2
  shift 2
  curl --silent --insecure --max-time 10 --output /dev/null --write-out '%{http_code}' \
    --resolve "$host.$domain:443:127.0.0.1" "$@" "https://$host.$domain$path"
}
# Prints the health of a container, or its state if it has no health check.
health() { docker inspect --format '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$1"; }
bao() { docker exec --env BAO_TOKEN openbao bao "$@"; }
waits_for_initialization() { grep -q '"initialized": false' <<<"$(bao status -format=json)"; }

# What a host has before the installation.
prepare() {
  if [[ -f $files/proxy.crt ]]; then
    cp "$files/proxy.crt" /usr/local/share/ca-certificates/
    update-ca-certificates >/dev/null 2>&1
  fi
  apt-get update -qq
  DEBIAN_FRONTEND=noninteractive apt-get install -y -qq curl openssl iproute2 dnsutils >/dev/null
  # No test may ask Let's Encrypt for a certificate.
  mkdir -p "$platform/traefik"
  cat >"$platform/traefik/compose.override.yaml" <<'EOF'
services:
  traefik:
    extra_hosts: ["acme-v02.api.letsencrypt.org:127.0.0.1"]
EOF
}

install_nodekeep() {
  local -a installer=(bash "$files/install.sh" --domain "$domain" --acme-email alex@example.com
    --oidc-client-id nodekeep --archive "$files"/nodekeep_*.tar.gz --checksums "$files/checksums.txt")
  expect "The installer shows a plan" "${installer[@]}" --dry-run
  expect "The dry run installs nothing" test ! -e /usr/local/share/nodekeep
  expect "The installer succeeds" "${installer[@]}"
  if ((failures == 0)); then expect "The installer can run again" "${installer[@]}"; fi
}

set_up_openbao() {
  expect "OpenBao waits for its initialization" within 60 waits_for_initialization
  BAO_TOKEN=$(docker exec openbao bao operator init -recovery-shares=1 -recovery-threshold=1 -format=json |
    sed -n 's/.*"root_token": "\(.*\)".*/\1/p')
  export BAO_TOKEN
  expect "OpenBao is set up" bash "$platform/openbao/setup.sh" </dev/null
  expect "The root token is revoked" fails bao token lookup
}

# What must be true at any time after the installation.
check() {
  local container file address
  address=$(sed -n 's/^HOST_IP=//p' "$platform/platform.env")
  expect "The agent answers" within 60 nodekeepctl health --socket /run/nodekeep/agent.sock
  for container in traefik pocket-id openbao nodekeep-server; do
    expect "$container is healthy" within 120 prints healthy health "$container"
  done
  expect "coredns runs" prints running health coredns
  expect "Only root and nodekeep may open the socket" prints "660 root nodekeep" stat -c '%a %U %G' /run/nodekeep/agent.sock
  expect "The setup of Pocket ID asks for a password" within 30 prints 401 page id /setup
  expect "The password opens the setup" prints 200 page id /setup --user "setup:$(cat "$platform/pocket-id/secrets/setup_password")"
  expect "Nodekeep answers behind Traefik" within 30 prints 200 page nodekeep /healthz
  expect "HTTP leads to HTTPS" prints "https://nodekeep.$domain/" curl --silent --output /dev/null \
    --write-out '%{redirect_url}' --header "Host: nodekeep.$domain" http://127.0.0.1/
  expect "CoreDNS answers for the domain" prints "$address" dig +short +time=2 +tries=1 "@$address" "nodekeep.$domain"
  for file in "$platform/openbao/secrets/unseal.key" "$platform/pocket-id/secrets/encryption_key" /etc/nodekeep/openbao-approle.json; do
    expect "Only its owner can read ${file##*/}" prints "" find "$file" -perm /077
  done
  expect "nodekeepctl doctor finds no problem" nodekeepctl doctor
  echo "Memory: $(free --mega | awk '/^Mem:/ { print $3 " of " $2 " MB used" }')"
}

# Shows what helps to understand a failure.
diagnose() {
  local container
  set +e
  systemctl --failed --no-pager
  journalctl --no-pager --boot --priority warning --lines 40
  journalctl --no-pager --unit nodekeep-agent --lines 40
  docker ps --all
  for container in $(docker ps --all --format '{{.Names}}'); do
    if [[ $(health "$container") != healthy ]]; then docker logs --tail 40 "$container" 2>&1 | sed "s/^/$container: /"; fi
  done
}

[[ $EUID -eq 0 && -d $files ]] || {
  echo "Only run.sh starts this script." >&2
  exit 1
}
case ${1:-} in
  prepare | check | diagnose) "$1" ;;
  install) install_nodekeep ;;
  openbao) set_up_openbao ;;
  *) exit 2 ;;
esac
((failures == 0)) || {
  echo "$failures checks failed"
  exit 1
}
