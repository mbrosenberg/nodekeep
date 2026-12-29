storage "raft" {
  path    = "/openbao/file"
  node_id = "node"
}

# Without TLS, because each network of this container has two members only.
listener "tcp" {
  address     = "0.0.0.0:8200"
  tls_disable = true
}

# OpenBao opens itself with a key of this host, so that it works after a restart.
seal "static" {
  current_key_id = "nodekeep-1"
  current_key    = "file:///openbao/unseal.key"
}

# Records who read or changed which secret, with hashes in place of the values.
audit "file" "file" {
  options {
    file_path = "/openbao/audit/audit.log"
    mode      = "0600"
  }
}

api_addr      = "http://openbao:8200"
cluster_addr  = "https://127.0.0.1:8201"
disable_mlock = true
ui            = false
