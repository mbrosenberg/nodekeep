#!/usr/bin/env bash
# Prepares OpenBao for Nodekeep after "bao operator init": the engine at secret/, the
# policy of the agent, and its credentials. Running it again is safe, and replaces the
# credentials: the old ones cannot sign in any more. Tokens that they received before stay
# valid until they expire; docs/guides/break-glass.md tells how to revoke them. Each run
# also writes the policy again, from policies/nodekeep.hcl next to this script. That is
# how a changed policy takes effect.
#
# Usage, as root: bash setup.sh [--keep-root-token]
#
# It asks for the root token without showing it. Do not write the token on the command
# line, where it ends up in the history of the shell. Programs can pass it in the
# variable BAO_TOKEN.
#
# The root token has unlimited access to all secrets, and Nodekeep does not need it, so
# this script revokes it at its end. --keep-root-token, or NODEKEEP_KEEP_ROOT_TOKEN=1,
# keeps it. "bao operator generate-root" creates a new one from the recovery key.
#
# The credentials expire after NODEKEEP_SECRET_ID_TTL (default: 8760h, a year). Run this
# script again before, which replaces them. 0 means that they never expire.
set -euo pipefail

directory=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
credentials=${NODEKEEP_APPROLE_FILE:-/etc/nodekeep/openbao-approle.json}
secret_id_ttl=${NODEKEEP_SECRET_ID_TTL:-8760h}
keep_root_token=false
if [[ ${NODEKEEP_KEEP_ROOT_TOKEN:-} == 1 ]]; then keep_root_token=true; fi

while (($#)); do
  case $1 in
    --keep-root-token) keep_root_token=true ;;
    -h | --help)
      sed -n '2,/^set /{/^set /d;s/^# \{0,1\}//;p}' "${BASH_SOURCE[0]}"
      exit 0
      ;;
    *)
      echo "Unknown option \"$1\". See --help." >&2
      exit 1
      ;;
  esac
  shift
done
if [[ ! $secret_id_ttl =~ ^[0-9]+[smhd]?$ ]]; then
  echo "NODEKEEP_SECRET_ID_TTL must be a duration such as 8760h, not \"$secret_id_ttl\"." >&2
  exit 1
fi

if [[ -z ${BAO_TOKEN:-} ]]; then
  read -rsp "Root token of OpenBao: " BAO_TOKEN
  echo
fi
export BAO_TOKEN

# Passes the name of the variable only, because every user can see arguments.
bao() { docker exec -i -e BAO_TOKEN openbao bao "$@"; }

if ! grep -q '"secret/"' <<<"$(bao secrets list -format=json </dev/null)"; then
  bao secrets enable -path=secret -version=2 kv </dev/null
fi
if ! grep -q '"approle/"' <<<"$(bao auth list -format=json </dev/null)"; then
  bao auth enable approle </dev/null
fi
bao policy write nodekeep - <"$directory/policies/nodekeep.hcl"
# Without the default policy, the tokens of the agent can do what its own policy permits,
# and nothing else.
bao write auth/approle/role/nodekeep token_policies=nodekeep token_no_default_policy=true token_ttl=1h \
  secret_id_num_uses=0 secret_id_ttl="$secret_id_ttl" </dev/null

role_id=$(bao read -field=role_id auth/approle/role/nodekeep/role-id </dev/null)
# Without any secret ID, the list is an empty object, and the command fails as it does after
# an error.
if ! accessors=$(bao list -format=json auth/approle/role/nodekeep/secret-id </dev/null) && [[ $accessors != '{}' ]]; then
  echo "Cannot list the old credentials, so they were not replaced." >&2
  exit 1
fi
mapfile -t accessors < <(grep -oE '[0-9a-f]+(-[0-9a-f]+){4}' <<<"$accessors")
for accessor in "${accessors[@]}"; do
  bao write auth/approle/role/nodekeep/secret-id-accessor/destroy secret_id_accessor="$accessor" </dev/null
done
secret_id=$(bao write -f -field=secret_id auth/approle/role/nodekeep/secret-id </dev/null)
umask 077
printf '{"role_id":"%s","secret_id":"%s"}\n' "$role_id" "$secret_id" >"$credentials"
echo "The agent signs in with $credentials."
if [[ $secret_id_ttl =~ ^0[smhd]?$ ]]; then
  echo "These credentials never expire. Whoever copies the file can use them until you run this script again."
else
  echo "These credentials expire after $secret_id_ttl. Run this script again before: without them, Nodekeep
cannot manage secrets. Applications are not affected."
fi

# openbao.hcl names the audit device. Older installations have none, and OpenBao does not
# let anyone add one through its API.
if ! grep -q '"file/"' <<<"$(bao audit list -format=json </dev/null 2>/dev/null || true)"; then
  echo "Note: OpenBao keeps no audit log, so nothing records what a token reads or writes. Compare
openbao.hcl and compose.yaml in $directory with those of the release, and restart OpenBao." >&2
fi

if $keep_root_token; then
  echo "The root token stays valid, with unlimited access to all secrets. Revoke it when you no
longer need it, as root:
  read -rsp 'Root token of OpenBao: ' BAO_TOKEN && export BAO_TOKEN
  docker exec -e BAO_TOKEN openbao bao token revoke -self"
  exit 0
fi
answer=y
if [[ -t 0 ]]; then read -rp "Revoke the root token now? Nodekeep does not need it. [Y/n] " answer; fi
if [[ $answer == [nN]* ]]; then
  echo "The root token stays valid. Revoke it when you no longer need it, as root:
  read -rsp 'Root token of OpenBao: ' BAO_TOKEN && export BAO_TOKEN
  docker exec -e BAO_TOKEN openbao bao token revoke -self"
else
  bao token revoke -self </dev/null
  echo "The root token is revoked. \"bao operator generate-root\" creates a new one from the recovery key."
fi
