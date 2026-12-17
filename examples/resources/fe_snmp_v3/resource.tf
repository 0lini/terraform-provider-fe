variable "snmp_auth_password" {
  type      = string
  sensitive = true
}

variable "snmp_encryption_password" {
  type      = string
  sensitive = true
}

resource "fe_snmp_group" "monitoring" {
  name           = "monitoring"
  security_level = "AUTH_PRIV"
  read_view      = "root"
  notify_view    = "root"
}

# The user "initial" of the factory settings is removed.
resource "fe_snmp_v3" "this" {
  enabled = true

  users = {
    monitoring = {
      group_name = fe_snmp_group.monitoring.name
      authentication = {
        method   = "SHA"
        password = var.snmp_auth_password
      }
      encryption = {
        method   = "AES_128"
        password = var.snmp_encryption_password
      }
    }
  }

  trap_receivers = {
    "192.0.2.20:162" = {
      username       = "monitoring"
      security_level = "AUTH_PRIV"
    }
  }
}
