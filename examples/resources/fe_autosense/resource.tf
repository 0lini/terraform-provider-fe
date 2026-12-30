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
  }

  # Write-only (Terraform 1.11 or later): the key is sent to the switch but
  # never stored in plan or state. Change the version to send a new key.
  fabric_attach_auth_key_wo         = var.fabric_attach_auth_key
  fabric_attach_auth_key_wo_version = 1
}

variable "fabric_attach_auth_key" {
  type      = string
  sensitive = true
  ephemeral = true
}
