// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package acctest

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	fakedevice "terraform-provider-fe/internal/acceptance_tests/fake_device"
)

// TestAccDataSources reads every LAG and auto-sense data source from the
// simulated device, next to a LAG created in the same configuration.
func TestAccDataSources(t *testing.T) {
	device := fakedevice.New(t)
	device.PatchAutosensePort("1:2", map[string]any{"enable": false, "nsi": int64(200)})
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { PreCheck(t) },
		ProtoV6ProviderFactories: ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: ProviderConfig(device) + `
resource "fe_lag" "test" {
  id           = "70"
  name         = "tf-acc-ds"
  mode         = "LACP"
  lacp_key     = "170"
  member_ports = ["1:31", "1:30"]
}

data "fe_lag" "one" {
  id = fe_lag.test.id
}

data "fe_lags" "all" {
  depends_on = [fe_lag.test]
}

data "fe_lag_state" "one" {
  id = fe_lag.test.id
}

data "fe_lag_states" "all" {
  depends_on = [fe_lag.test]
}

data "fe_autosense" "global" {}

data "fe_autosense_port" "two" {
	port = "1:2"
}

data "fe_autosense_ports" "all" {}

data "fe_autosense_port_states" "all" {}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.fe_lag.one", "name", "tf-acc-ds"),
					resource.TestCheckResourceAttr("data.fe_lag.one", "mode", "LACP"),
					resource.TestCheckResourceAttr("data.fe_lag.one", "lacp_key", "170"),
					resource.TestCheckResourceAttr("data.fe_lag.one", "load_balance_algo", "CUSTOM"),
					resource.TestCheckResourceAttr("data.fe_lag.one", "member_ports.#", "2"),
					resource.TestCheckResourceAttr("data.fe_lags.all", "lags.#", "1"),
					resource.TestCheckTypeSetElemNestedAttrs("data.fe_lags.all", "lags.*", map[string]string{
						"lag_id": "70", "name": "tf-acc-ds", "mode": "LACP", "lacp_key": "170",
					}),
					resource.TestCheckResourceAttr("data.fe_lag_state.one", "name", "tf-acc-ds"),
					resource.TestCheckResourceAttr("data.fe_lag_state.one", "member_ports.#", "2"),
					resource.TestCheckTypeSetElemNestedAttrs("data.fe_lag_states.all", "lag_states.*", map[string]string{
						"lag_id": "70", "name": "tf-acc-ds",
					}),
					resource.TestCheckResourceAttr("data.fe_autosense.global", "access_diffserv_enabled", "true"),
					// Factory values of the switch in the device check (run 2).
					resource.TestCheckResourceAttr("data.fe_autosense.global", "auto_mlt_enabled", "true"),
					resource.TestCheckResourceAttr("data.fe_autosense.global", "fabric_attach.ovs.status", "AUTO"),
					resource.TestCheckResourceAttr("data.fe_autosense.global", "onboarding_isid", "15999999"),
					resource.TestCheckResourceAttr("data.fe_autosense.global", "wait_interval", "35"),
					resource.TestCheckResourceAttr("data.fe_autosense.global", "isis.l1metric", "10"),
					resource.TestCheckResourceAttr("data.fe_autosense.global", "fabric_attach.proxy.mgmt_isid", "0"),
					resource.TestCheckTypeSetElemNestedAttrs("data.fe_autosense_ports.all", "autosense_ports.*", map[string]string{
						"port_name": "1:1", "port_settings.nsi": "0",
					}),
					resource.TestCheckResourceAttr("data.fe_autosense_port.two", "enable", "false"),
					resource.TestCheckResourceAttr("data.fe_autosense_port.two", "nsi", "200"),
					resource.TestCheckResourceAttr("data.fe_autosense_port.two", "wait_interval", "35"),
					resource.TestCheckResourceAttr("data.fe_autosense_ports.all", "autosense_ports.#", "48"),
					resource.TestCheckTypeSetElemNestedAttrs("data.fe_autosense_ports.all", "autosense_ports.*", map[string]string{
						"port_name": "1:2", "port_settings.enable": "false", "port_settings.nsi": "200",
					}),
					resource.TestCheckResourceAttr("data.fe_autosense_port_states.all", "autosense_port_states.#", "48"),
					resource.TestCheckTypeSetElemNestedAttrs("data.fe_autosense_port_states.all", "autosense_port_states.*", map[string]string{
						"port_name": "1:2", "state": "DOWN",
					}),
				),
			},
		},
	})
}
