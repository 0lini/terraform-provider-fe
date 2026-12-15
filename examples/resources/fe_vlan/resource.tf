resource "fe_vlan" "users" {
  id        = 100
  name      = "vlan1"
  stp_name  = "0"
  vlan_type = "PORT_MSTP_RSTP"
  vr_name   = "GlobalRouter"
}