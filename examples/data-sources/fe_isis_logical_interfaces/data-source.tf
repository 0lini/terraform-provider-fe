data "fe_isis_logical_interfaces" "all" {}

output "isis_logical_interfaces" {
  value = data.fe_isis_logical_interfaces.all.isis_logical_interfaces
}