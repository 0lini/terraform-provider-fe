resource "fe_isis_global_settings" "home" {
  area_type           = "HOME"
  manual_area_address = "49.0001"
  sys_id              = "0011.2233.4455"
  sys_admin_state     = "ON"
  peer_sys_id         = "0011.2233.4466"
  vist_vlan_id        = 4000
  peer_ip_address = {
    ip_address_type = "IPv4"
    address         = "192.0.2.2"
  }
}

resource "fe_isis_global_settings" "remote" {
  area_type           = "REMOTE"
  manual_area_address = "49.0002"
  sys_admin_state     = "ON"
  peer_sys_id         = fe_isis_global_settings.home.peer_sys_id
  peer_ip_address     = fe_isis_global_settings.home.peer_ip_address
  vist_vlan_id        = fe_isis_global_settings.home.vist_vlan_id
}