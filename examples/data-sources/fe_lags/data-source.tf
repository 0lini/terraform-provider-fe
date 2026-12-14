data "fe_lags" "all" {}

# Configured LAG IDs and their modes.
output "lag_modes" {
  value = { for lag in data.fe_lags.all.lags : lag.lag_id => lag.mode }
}
