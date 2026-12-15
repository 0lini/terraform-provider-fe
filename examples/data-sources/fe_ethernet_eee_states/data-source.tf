data "fe_ethernet_eee_states" "all" {}

output "ethernet_eee_states" {
  value = data.fe_ethernet_eee_states.all.ethernet_eee_states
}
