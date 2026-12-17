data "fe_mlag_ports_state" "all" {}

# SMLTs that only work on this switch.
output "smlts_not_split" {
  value = [for port in data.fe_mlag_ports_state.all.mlag_ports_state : port.lag_id if port.mlt_smlt_state == "NORMAL_MLT"]
}
