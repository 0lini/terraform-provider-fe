data "fe_ethernet_port_global" "this" {}

output "ethernet_port_global" {
  value = data.fe_ethernet_port_global.this
}
