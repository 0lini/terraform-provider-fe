data "fe_autosense_port" "uplink" {
  port = "1:5"
}

output "uplink_autosense_enabled" {
  value = data.fe_autosense_port.uplink.enable
}
