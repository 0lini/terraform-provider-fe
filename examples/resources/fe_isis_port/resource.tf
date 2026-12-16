variable "isis_key" {
  type      = string
  sensitive = true
}

# IS-IS cannot be configured on a port while auto-sense is enabled.
resource "fe_autosense_port" "uplink" {
  port   = "1:5"
  enable = false
}

# Fabric link with a fixed metric and authenticated hello packets. The other
# end of the link needs the same type and key.
resource "fe_isis_port" "uplink" {
  port    = fe_autosense_port.uplink.port
  enabled = true

  spbm = {
    id       = 1
    l1metric = 100
  }

  auth_key_type = "HMAC_SHA_256"
  auth_key_id   = 1
  auth_key      = { value = var.isis_key }
}
