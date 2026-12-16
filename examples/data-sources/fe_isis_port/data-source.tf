data "fe_isis_port" "uplink" {
  port = "1:5"
}

output "uplink_metrics" {
  value = [for area in data.fe_isis_port.uplink.isis_port : area.spbm.l1metric_operational]
}
