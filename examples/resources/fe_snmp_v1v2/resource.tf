variable "snmp_community" {
  type      = string
  sensitive = true
}

# One read-only community. The communities "public" and "private" of the
# factory settings are removed.
resource "fe_snmp_v1v2" "this" {
  enabled = true

  communities = {
    monitoring = {
      community     = var.snmp_community
      group_name    = "readgrp"
      security_name = "readview"
    }
  }

  trap_receivers = {
    "192.0.2.10:162" = {
      security_name = "readview" # sends the community "monitoring"
      version       = "v2c"
    }
  }
}
