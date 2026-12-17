# LAGs cannot be configured on ports with auto-sense.
resource "fe_autosense_port" "server" {
  port   = "1:17"
  enable = false
}

resource "fe_lag" "server" {
  id           = "17"
  name         = "mlt-17"
  mode         = "STATIC"
  member_ports = [fe_autosense_port.server.port]
}

# The same on the other switch makes port 1:17 of both switches one link.
resource "fe_mlag_port" "server" {
  lag_id = fe_lag.server.id

  # A new mode or new member ports replace the LAG, which ends the SMLT.
  lifecycle {
    replace_triggered_by = [fe_lag.server.mode, fe_lag.server.member_ports]
  }
}
