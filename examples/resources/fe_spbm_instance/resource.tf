resource "fe_spbm_instance" "home" {
  id            = 7
  area_type     = "HOME"
  vlans         = [100, 200]
  primary_vlan  = 100
  node_nickname = "1.00.07"
}

resource "fe_spbm_instance" "remote" {
  id            = fe_spbm_instance.home.id
  area_type     = "REMOTE"
  node_nickname = "2.00.07"

  lifecycle {
    replace_triggered_by = [
      fe_spbm_instance.home.id,
      fe_spbm_instance.home.area_type,
      fe_spbm_instance.home.vlans,
      fe_spbm_instance.home.primary_vlan,
    ]
  }
}