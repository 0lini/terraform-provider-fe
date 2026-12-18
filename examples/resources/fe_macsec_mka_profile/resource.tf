# Settings left out keep their value on the switch.
resource "fe_macsec_mka_profile" "uplink" {
  id                     = 1
  name                   = "uplink"
  replay_protect_enabled = true
  replay_protect_window  = 100
}
