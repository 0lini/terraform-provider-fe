# Starts a cable test on one copper port; it disrupts an active connection. Run it with:
#   terraform apply -invoke=action.fe_ethernet_cable_test.access
action "fe_ethernet_cable_test" "access" {
  config {
    port = "1:2"
  }
}
