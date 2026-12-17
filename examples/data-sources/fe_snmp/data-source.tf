data "fe_snmp" "this" {}

# Users without authentication, such as "initial" of the factory settings.
output "snmp_users_without_authentication" {
  value = [for user in data.fe_snmp.this.users : user.username if user.type == "NO_AUTH"]
}
