# An LACP LAG with two member ports. LACP and VLACP need a non-zero lacp_key.
# Changing id replaces the resource: the old LAG is deleted and the new one created.
resource "fe_lag" "uplink" {
  id           = "25"
  name         = "uplink"
  mode         = "LACP"
  lacp_key     = "10"
  member_ports = ["1:3", "1:4"]
}
