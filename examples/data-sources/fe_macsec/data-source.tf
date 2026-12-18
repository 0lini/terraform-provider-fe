data "fe_macsec" "this" {}

output "macsec_enabled" {
  value = data.fe_macsec.this.enabled
}

# Ports with MACsec settings.
output "macsec_ports" {
  value = [for port in data.fe_macsec.this.ports : port.port if port.macsec_type != null]
}
