# Every change replaces the connectivity association: the switch cannot
# update one.
resource "fe_macsec_connectivity_association" "uplink" {
  name = "uplink-ca"

  key = {
    value = var.macsec_uplink_key
  }
}

# The pre-shared key. It is assumed to be a string of hexadecimal digits: the
# API definition only says string.
variable "macsec_uplink_key" {
  type      = string
  sensitive = true
}
