# Everything the service may do in OpenBao. It cannot list or delete anything, and it
# cannot read server configs back.

path "oauth2/servers/+" {
  capabilities = ["create", "update"]
}

path "oauth2/auth-code-url" {
  capabilities = ["create", "update"]
}

path "oauth2/creds/+" {
  capabilities = ["create", "update", "read"]
}
