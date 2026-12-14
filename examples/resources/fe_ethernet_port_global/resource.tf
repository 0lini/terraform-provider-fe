# The global Ethernet port settings are a singleton: declare at most one.
resource "fe_ethernet_port_global" "this" {
  flow_control_mode                      = true
  advanced_feature_bandwidth_reservation = "LOW"
}
