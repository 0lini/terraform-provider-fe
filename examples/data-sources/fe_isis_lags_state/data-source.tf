data "fe_isis_lags_state" "all" {}

# Fabric links over a LAG without a neighbor.
output "isis_lags_without_adjacency" {
  value = [for lag in data.fe_isis_lags_state.all.isis_lags_state : lag.lag_id if lag.adjacencies_up_num == 0]
}
