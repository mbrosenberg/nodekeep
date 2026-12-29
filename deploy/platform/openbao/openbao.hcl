# Configuration of OpenBao for a single host.
storage "raft" {
  path    = "/openbao/file"
  node_id = "node"
}

# Inside of the container only.
listener "tcp" {
  address     = "127.0.0.1:8200"
  tls_disable = true
}

# For nodekeep-agent. OpenBao ignores the mode without user and group. The directory
# /run/openbao on the host admits only root and this container.
listener "unix" {
  address      = "/run/openbao/openbao.sock"
  socket_mode  = "0666"
  socket_user  = "65532"
  socket_group = "65532"
}

# OpenBao unseals itself with a key on this host. This protects the backups of its data,
# but not against someone who controls the host, and not if a backup contains the key as
# well: leave secrets/unseal.key out of the backups of this host. Keep a copy of the key
# offline: the recovery keys cannot replace it.
seal "static" {
  current_key_id = "nodekeep-1"
  current_key    = "file:///openbao/unseal.key"
}

# Records every request with its token and path, also those of the root token and of
# "docker exec", which the audit log of Nodekeep does not see. Values are replaced by
# hashes. OpenBao answers no request that it cannot record, so keep space free in
# DATA_DIR/openbao-audit, and rotate the file: OpenBao opens it again after SIGHUP.
audit "file" "file" {
  description = "Requests and their answers, for the administrators of this host"
  options {
    file_path = "/openbao/audit/audit.log"
    mode      = "0600"
  }
}

api_addr      = "http://127.0.0.1:8200"
cluster_addr  = "https://127.0.0.1:8201"
disable_mlock = true
ui            = false
