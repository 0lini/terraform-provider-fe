data "fe_autosense_port_states" "all" {}

output "autosense_port_states" {
  value = { for port in data.fe_autosense_port_states.all.autosense_port_states : port.port_name => port.state }
}
