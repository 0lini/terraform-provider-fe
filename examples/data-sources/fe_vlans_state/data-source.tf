data "fe_vlans_state" "all" {}

output "vlans_state" {
  value = data.fe_vlans_state.all.vlans_state
}