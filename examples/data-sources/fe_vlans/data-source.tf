data "fe_vlans" "all" {
  start     = 0
  page_size = 100
}

output "vlans" {
  value = data.fe_vlans.all.vlans
}