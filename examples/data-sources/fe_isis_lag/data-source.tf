data "fe_isis_lag" "uplink" {
  lag_id = "10"
}

output "uplink_lag_metrics" {
  value = [for area in data.fe_isis_lag.uplink.isis_lag : area.spbm.l1metric_operational]
}
