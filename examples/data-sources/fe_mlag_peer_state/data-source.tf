data "fe_mlag_peer_state" "vist" {}

output "vist_is_up" {
  value = data.fe_mlag_peer_state.vist.chkpt_state == "UP"
}
