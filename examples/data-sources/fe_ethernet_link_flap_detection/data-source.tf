data "fe_ethernet_link_flap_detection" "this" {}

output "link_flap_detection" {
  value = data.fe_ethernet_link_flap_detection.this
}
