data "fe_vlan_state" "users" {
  id = 100
}

output "vlan_state" {
  value = data.fe_vlan_state.users
}