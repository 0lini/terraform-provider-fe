data "fe_mlag_ports" "all" {}

output "smlts" {
  value = [for port in data.fe_mlag_ports.all.mlag_ports : port.lag_id]
}
