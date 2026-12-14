data "fe_lag_state" "uplink" {
  id = "25"
}

output "uplink_lag_state_members" {
  value = data.fe_lag_state.uplink.member_ports
}
