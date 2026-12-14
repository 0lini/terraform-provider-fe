data "fe_ethernet_interfaces_state" "all" {}

output "ethernet_interfaces_state" {
  value = data.fe_ethernet_interfaces_state.all.ethernet_interfaces_state
}
