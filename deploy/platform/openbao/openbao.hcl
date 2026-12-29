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
# but not against someone who controls the host. Keep a copy of the key offline: the
# recovery keys cannot replace it.
seal "static" {
  current_key_id = "nodekeep-1"
  current_key    = "file:///openbao/unseal.key"
}

api_addr      = "http://127.0.0.1:8200"
cluster_addr  = "https://127.0.0.1:8201"
disable_mlock = true
ui            = false
