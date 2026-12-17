data "fe_isis_lags" "all" {}

# LAGs that auto-sense configured as fabric links.
output "isis_autosense_lags" {
  value = [for lag in data.fe_isis_lags.all.isis_lags : lag.lag_id if lag.spbm.origin == "AUTO_SENSE"]
}
