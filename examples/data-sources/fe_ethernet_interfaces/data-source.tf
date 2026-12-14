data "fe_ethernet_interfaces" "all" {}

output "ethernet_interfaces" {
  value = data.fe_ethernet_interfaces.all.ethernet_interfaces
}
