# IS-IS and LAGs cannot be configured on ports with auto-sense.
resource "fe_autosense_port" "first" {
  port   = "1:5"
  enable = false
}

resource "fe_autosense_port" "second" {
  port   = "1:6"
  enable = false
}

resource "fe_lag" "uplink" {
  id           = "10"
  name         = "fabric-uplink"
  mode         = "STATIC"
  member_ports = [fe_autosense_port.first.port, fe_autosense_port.second.port]
}

# Fabric link over the LAG with a fixed metric.
resource "fe_isis_lag" "uplink" {
  lag_id  = fe_lag.uplink.id
  enabled = true

  spbm = {
    id       = 1
    l1metric = 50
  }

  # A new mode or new member ports replace the LAG, which the switch refuses
  # while IS-IS is configured on it.
  lifecycle {
    replace_triggered_by = [fe_lag.uplink.mode, fe_lag.uplink.member_ports]
  }
}
