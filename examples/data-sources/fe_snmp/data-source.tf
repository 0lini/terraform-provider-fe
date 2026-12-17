data "fe_snmp" "this" {}

# One setting for SNMPv1, SNMPv2c and SNMPv3.
output "snmp_enabled" {
  value = data.fe_snmp.this.enabled
}

# Users without authentication, such as "initial" of the factory settings.
output "snmp_users_without_authentication" {
  value = [for user in data.fe_snmp.this.users : user.username if user.type == "NO_AUTH"]
}
