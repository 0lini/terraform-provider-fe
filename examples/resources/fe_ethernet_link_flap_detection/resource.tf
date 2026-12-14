# The link-flap detection settings are a singleton: declare at most one.
resource "fe_ethernet_link_flap_detection" "this" {
  enabled       = true
  disable_port  = true
  generate_trap = true
  interval      = 60
  threshold     = 20
}
