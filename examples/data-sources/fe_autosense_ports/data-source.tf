data "fe_autosense_ports" "all" {}

# Ports with auto-sense disabled.
output "autosense_disabled_ports" {
  value = [for port in data.fe_autosense_ports.all.autosense_ports : port.port_name if !port.port_settings.enable]
}
