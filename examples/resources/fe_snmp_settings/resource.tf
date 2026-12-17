resource "fe_snmp_settings" "this" {
  name     = "core-1"
  contact  = "noc@example.com"
  location = "Building 1, rack 4"

  # One setting for SNMPv1, SNMPv2c and SNMPv3.
  enabled = true
}
