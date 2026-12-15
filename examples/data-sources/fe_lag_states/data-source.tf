data "fe_lag_states" "all" {}

output "lag_state_members" {
  value = { for lag in data.fe_lag_states.all.lag_states : lag.lag_id => lag.member_ports }
}
