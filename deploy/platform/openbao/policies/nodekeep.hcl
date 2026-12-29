# Policy of nodekeep-agent. It can list, write, and delete secrets, read the names of
# their keys, and read their values. It reads values for one purpose only: when it applies
# a stack that has a secrets.yaml, it writes the secrets of that stack to a file in
# memory for Docker Compose. It passes no value on to nodekeep-server. If no stack has a
# secrets.yaml, you can remove "read" from the last two lines.
path "secret/metadata/platform/*" { capabilities = ["list", "delete"] }
path "secret/metadata/apps/*"     { capabilities = ["list", "delete"] }
path "secret/subkeys/platform/*"  { capabilities = ["read"] }
path "secret/subkeys/apps/*"      { capabilities = ["read"] }
path "secret/data/platform/*"     { capabilities = ["create", "update", "read"] }
path "secret/data/apps/*"         { capabilities = ["create", "update", "read"] }
