data "fe_isis_ports_state" "all" {}

# Fabric links without a neighbor.
output "isis_ports_without_adjacency" {
  value = [for port in data.fe_isis_ports_state.all.isis_ports_state : port.port if port.adjacencies_up_num == 0]
}
