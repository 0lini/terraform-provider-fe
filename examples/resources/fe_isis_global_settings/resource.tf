# The vIST VLAN needs an I-SID, an IP address and no member ports.
resource "fe_vlan" "vist" {
  id        = 4000
  name      = "vist"
  vlan_type = "PORT_MSTP_RSTP"
  stp_name  = "0"
  isid      = 15994000
  isid_name = "vist"

  address_list = [{
    address = { ip_address_type = "IPv4", address = "192.0.2.1", mask_length = 30 }
  }]
}

resource "fe_isis_global_settings" "home" {
  area_type           = "HOME"
  manual_area_address = "49.0001"
  sys_id              = "0011.2233.4455"
  sys_admin_state     = "ON"

  # The vIST to the other switch of the cluster. That one needs the same with
  # address 192.0.2.2, and 192.0.2.1 and the system ID of this switch as peer.
  vist_vlan_id = fe_vlan.vist.id
  peer_sys_id  = "0011.2233.4466"
  peer_ip_address = {
    ip_address_type = "IPv4"
    address         = "192.0.2.2"
  }

  # A switch with a configured sys_id needs it. The same on both switches.
  virtual_bmac = "02:11:22:33:44:01"

  # To remove the vIST, replace its settings above by: vist_vlan_id = 0
}

resource "fe_isis_global_settings" "remote" {
  area_type           = "REMOTE"
  manual_area_address = "49.0002"
  sys_admin_state     = "ON"
}
