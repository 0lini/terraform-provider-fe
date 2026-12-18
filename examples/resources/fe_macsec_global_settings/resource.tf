# Enable MACsec on the switch. Destroy leaves the setting as it is.
resource "fe_macsec_global_settings" "this" {
  enabled = true
}
