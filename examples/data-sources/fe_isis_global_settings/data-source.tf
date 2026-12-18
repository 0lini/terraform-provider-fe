data "fe_isis_global_settings" "this" {}

# The other switch of the cluster. Without a vIST, vist_vlan_id is 0.
output "vist_peer" {
  value = data.fe_isis_global_settings.this.peer_ip_address.address
}
