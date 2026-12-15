data "fe_vlan" "users" {
  id = 100
}

output "vlan1" {
  value = data.fe_vlan.users
}