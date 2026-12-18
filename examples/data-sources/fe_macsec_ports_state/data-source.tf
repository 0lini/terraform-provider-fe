data "fe_macsec_ports_state" "this" {}

# Ports with an established MACsec connection. A port without active MACsec
# has no status.
output "macsec_secured_ports" {
  value = sort([for port in data.fe_macsec_ports_state.this.macsec_ports_state : port.port if port.status == "SECURED"])
}
