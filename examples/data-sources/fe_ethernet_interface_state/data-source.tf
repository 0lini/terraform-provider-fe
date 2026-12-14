data "fe_ethernet_interface_state" "access" {
  port = "1:2"
}

output "access_port_state" {
  value = data.fe_ethernet_interface_state.access
}
