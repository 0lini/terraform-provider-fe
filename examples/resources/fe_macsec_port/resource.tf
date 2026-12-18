resource "fe_macsec_connectivity_association" "core" {
  name = "core-ca"

  key = {
    value = var.macsec_core_key
  }
}

resource "fe_macsec_mka_profile" "core" {
  id   = 2
  name = "core"
}

# Static keys: the port uses the key of the connectivity association. The
# reference makes sure the port is released before the association is deleted.
resource "fe_macsec_port" "static" {
  port                     = "1:1"
  macsec_type              = "STATIC"
  connectivity_association = fe_macsec_connectivity_association.core.name
  enabled                  = true
  encryption_enabled       = true
  cipher_suite             = "GCM_AES_256"
}

# MKA: the port negotiates its keys with the settings of the profile.
resource "fe_macsec_port" "mka" {
  port                     = "1:2"
  macsec_type              = "MKA"
  connectivity_association = fe_macsec_connectivity_association.core.name
  mka_profile              = fe_macsec_mka_profile.core.name
  mka_enabled              = true
  actor_priority           = 32
}

# The pre-shared key. It is assumed to be a string of hexadecimal digits: the
# API definition only says string.
variable "macsec_core_key" {
  type      = string
  sensitive = true
}
