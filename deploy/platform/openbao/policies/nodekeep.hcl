# Policy of nodekeep-agent. It can list, write, and delete secrets, and read the names
# of their keys. It has no "read" on secret/data/, so it cannot read a value.
path "secret/metadata/platform/*" { capabilities = ["list", "delete"] }
path "secret/metadata/apps/*"     { capabilities = ["list", "delete"] }
path "secret/subkeys/platform/*"  { capabilities = ["read"] }
path "secret/subkeys/apps/*"      { capabilities = ["read"] }
path "secret/data/platform/*"     { capabilities = ["create", "update"] }
path "secret/data/apps/*"         { capabilities = ["create", "update"] }
