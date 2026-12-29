#!/usr/bin/env bash
# Prepares OpenBao for Nodekeep after "bao operator init": the engine at secret/, the
# policy of the agent, and its credentials. Running it again is safe, and replaces the
# credentials: the old ones cannot sign in any more. Tokens that they received before stay
# valid until they expire; docs/guides/break-glass.md tells how to revoke them.
#
# Usage, as root: BAO_TOKEN=... ./setup.sh
set -euo pipefail

directory=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
credentials=${NODEKEEP_APPROLE_FILE:-/etc/nodekeep/openbao-approle.json}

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
bao write auth/approle/role/nodekeep token_policies=nodekeep token_ttl=1h secret_id_num_uses=0 </dev/null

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

# The token has unlimited access to all secrets.
answer=''
if [[ -t 0 ]]; then read -rp "Revoke the root token now? Nodekeep does not need it. [y/N] " answer; fi
if [[ $answer == [yY]* ]]; then
  bao token revoke -self </dev/null
else
  echo "Revoke the root token when you no longer need it, as root:
  read -rsp 'Root token of OpenBao: ' BAO_TOKEN && export BAO_TOKEN
  docker exec -e BAO_TOKEN openbao bao token revoke -self"
fi
