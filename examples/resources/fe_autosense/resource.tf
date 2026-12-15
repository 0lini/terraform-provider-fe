# The global auto-sense settings are a singleton: declare at most one.
# Settings left out keep their current value on the switch.
resource "fe_autosense" "this" {
  wait_interval   = 35
  onboarding_isid = 15999999

  isis = {
    l1metric_auto_enabled = true
  }

  dot1x_multihost = {
    mac_max = 8
  }

  fabric_attach = {
    msg_auth_enabled = true
    # Fabric Engine stores the key hashed; give it in clear text.
    auth_key = {
      is_encrypted = false
      value        = var.fabric_attach_auth_key
    }
  }
}

variable "fabric_attach_auth_key" {
  type      = string
  sensitive = true
}
