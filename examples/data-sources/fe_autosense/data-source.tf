data "fe_autosense" "this" {}

output "autosense_wait_interval" {
  value = data.fe_autosense.this.wait_interval
}
