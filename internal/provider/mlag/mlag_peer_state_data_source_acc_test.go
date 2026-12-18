// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package mlag_test

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"

	acctest "terraform-provider-fe/internal/acceptance_tests"
	fakedevice "terraform-provider-fe/internal/acceptance_tests/fake_device"
)

// vist is a vIST with its VLAN, on a switch with an automatically assigned
// system ID. noVist removes it: destroy leaves it, and the switch does not
// delete its VLAN.
const (
	vistVLAN = `
resource "fe_vlan" "vist" {
  id        = 4000
  name      = "vist"
  vlan_type = "PORT_MSTP_RSTP"
  stp_name  = "0"
  isid      = 15994000
  isid_name = "vist"

  address_list = [{
    address = { ip_address_type = "IPv4", address = "192.0.2.1", mask_length = 30 }
  }]
}
`
	vist = vistVLAN + `
resource "fe_isis_global_settings" "home" {
  area_type = "HOME"

  peer_ip_address = {
    ip_address_type = "IPv4"
    address         = "192.0.2.2"
  }
  peer_sys_id  = "0011.2233.4455"
  vist_vlan_id = fe_vlan.vist.id
}
`
	noVist = vistVLAN + `
resource "fe_isis_global_settings" "home" {
  area_type    = "HOME"
  vist_vlan_id = 0
}
`
)

// TestAccMlagPeerDataSources reads the settings of the vIST with
// fe_isis_global_settings and its state with fe_mlag_peer_state.
func TestAccMlagPeerDataSources(t *testing.T) {
	device := fakedevice.New(t)
	sources := acctest.Example(t, "data-sources/fe_isis_global_settings/data-source.tf") + acctest.Example(t, "data-sources/fe_mlag_peer_state/data-source.tf")
	after := strings.NewReplacer("\"this\" {}", "\"this\" {\n  depends_on = [fe_isis_global_settings.home]\n}", "\"vist\" {}", "\"vist\" {\n  depends_on = [fe_isis_global_settings.home]\n}").Replace(sources)
	if after == sources {
		t.Fatal("the examples have no data sources to add depends_on to")
	}
	const settings, state = "data.fe_isis_global_settings.this", "data.fe_mlag_peer_state.vist"
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: acctest.ProviderConfig(device) + sources,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(settings, "vist_vlan_id", "0"), resource.TestCheckResourceAttr(settings, "peer_sys_id", "0000.0000.0000"),
					resource.TestCheckResourceAttr(settings, "virtual_bmac", "00:00:00:00:00:00"), resource.TestCheckResourceAttr(settings, "lacp_smlt_sys_id", "00:00:00:00:00:00"),
				),
				ConfigStateChecks: []statecheck.StateCheck{statecheck.ExpectKnownOutputValue("vist_peer", knownvalue.StringExact("0.0.0.0"))},
			},
			{
				Config: acctest.ProviderConfig(device) + strings.Replace(vist, "fe_vlan.vist.id\n", "fe_vlan.vist.id\n  lacp_smlt_sys_id = \"02:00:00:00:00:01\"\n", 1) + after,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(settings, "peer_sys_id", "0011.2233.4455"),
					resource.TestCheckResourceAttr(settings, "vist_vlan_id", "4000"),
					resource.TestCheckResourceAttr(settings, "virtual_bmac", fakedevice.VirtualBmac),
					resource.TestCheckResourceAttr(settings, "lacp_smlt_sys_id", "02:00:00:00:00:01"),
					resource.TestCheckResourceAttr(state, "local_vlan_id", "4000"),
					resource.TestCheckResourceAttr(state, "smlt_split_beb", "SECONDARY"),
					resource.TestCheckResourceAttr(state, "counters.hello_tx", "3"),
				),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownOutputValue("vist_peer", knownvalue.StringExact("192.0.2.2")),
					statecheck.ExpectKnownOutputValue("vist_is_up", knownvalue.Bool(false)),
				},
			},
			{Config: acctest.ProviderConfig(device) + noVist},
		},
	})
}
