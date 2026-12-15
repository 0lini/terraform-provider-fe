# Settings of one Ethernet port. Do not manage the port that carries the
# management connection. Settings left out keep their current value; destroy
# removes the port from state and leaves its settings on the switch.
resource "fe_ethernet_interface" "access" {
  port                     = "1:2"
  description              = "Access port"
  enabled                  = true
  auto_negotiation_enabled = true
  debounce_timer           = 5
}
