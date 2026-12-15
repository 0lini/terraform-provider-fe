# Disable auto-sense on one port. Changing port replaces the resource:
# the old port is reset and the new one configured.
resource "fe_autosense_port" "uplink" {
  port   = "1:5"
  enable = false
}
