data "fe_lag" "uplink" {
  id = "25"
}

output "uplink_lag_members" {
  value = data.fe_lag.uplink.member_ports
}
