data "fe_ethernet_interface" "access" {
  port = "1:2"
}

output "access_port_description" {
  value = data.fe_ethernet_interface.access.description
}
