data "fe_isis_ports" "all" {}

# Ports without authentication.
output "isis_ports_without_auth" {
  value = [for port in data.fe_isis_ports.all.isis_ports : port.port if port.auth_key_type == "NONE"]
}
