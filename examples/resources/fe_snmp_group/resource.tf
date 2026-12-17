# Read-only access for users with authentication and encryption.
resource "fe_snmp_group" "monitoring" {
  name           = "monitoring"
  security_level = "AUTH_PRIV"
  read_view      = "root"
  notify_view    = "root"
}
