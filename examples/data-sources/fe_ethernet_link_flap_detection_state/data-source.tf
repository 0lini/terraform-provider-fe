data "fe_ethernet_link_flap_detection_state" "all" {}

output "link_flap_detection_state" {
  value = data.fe_ethernet_link_flap_detection_state.all.ethernet_link_flap_detection_state
}
