# Run with terraform apply -invoke=action.fe_ethernet_interface_speed_set.uplink
action "fe_ethernet_interface_speed_set" "uplink" {
  config {
    port                 = "1:2"
    speed                = "10G"
    vim_group_speed_only = true
  }
}