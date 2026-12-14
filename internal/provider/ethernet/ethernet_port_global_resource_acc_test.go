// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package ethernet_test

import (
	"fmt"
	"reflect"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	acctest "terraform-provider-fe/internal/acceptance_tests"
	fakedevice "terraform-provider-fe/internal/acceptance_tests/fake_device"
)

const portGlobalRequestPath = "/v0/configuration/ports/global"

// checkPortGlobal compares global port settings on the simulated device.
func checkPortGlobal(device *fakedevice.Device, want map[string]any) resource.TestCheckFunc {
	return acctest.CheckDevice(func() error {
		got := device.PortGlobal()
		for name, value := range want {
			if !reflect.DeepEqual(got[name], value) {
				return fmt.Errorf("global port setting %s is %#v on the device, want %#v", name, got[name], value)
			}
		}
		return nil
	})
}

// TestAccEthernetPortGlobalResourceLifecycle covers create, update, drift and
// destroy, which leaves the settings on the device (CheckDestroy).
func TestAccEthernetPortGlobalResourceLifecycle(t *testing.T) {
	device := fakedevice.New(t)
	config := func(reservation string) string {
		return acctest.ProviderConfig(device) + fmt.Sprintf(`
resource "fe_ethernet_port_global" "this" {
  flow_control_mode                      = true
  advanced_feature_bandwidth_reservation = %q
}
`, reservation)
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			return checkPortGlobal(device, map[string]any{"flowControlMode": true, "advancedFeatureBandwidthReservation": "HIGH"})(nil)
		},
		Steps: []resource.TestStep{
			{
				Config: config("LOW"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_ethernet_port_global.this", "flow_control_mode", "true"),
					resource.TestCheckResourceAttr("fe_ethernet_port_global.this", "global_port_locked_for_config_change", "false"),
					checkPortGlobal(device, map[string]any{"flowControlMode": true, "advancedFeatureBandwidthReservation": "LOW"}),
				),
			},
			{
				PreConfig: device.ResetRequests,
				Config:    config("HIGH"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_ethernet_port_global.this", plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkPortGlobal(device, map[string]any{"advancedFeatureBandwidthReservation": "HIGH"}),
					checkLastPatch(device, portGlobalRequestPath, map[string]any{"advancedFeatureBandwidthReservation": "HIGH"}),
				),
			},
			{
				PreConfig: func() { device.PatchPortGlobal(map[string]any{"flowControlMode": false}) },
				Config:    config("HIGH"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_ethernet_port_global.this", plancheck.ResourceActionUpdate)},
				},
				Check: checkPortGlobal(device, map[string]any{"flowControlMode": true}),
			},
		},
	})
}

// TestAccEthernetPortGlobalResourceStatusIsReadOnly checks that the status
// fields, which only the device sets, cannot be configured.
func TestAccEthernetPortGlobalResourceStatusIsReadOnly(t *testing.T) {
	device := fakedevice.New(t)
	for _, setting := range []string{`flow_control_mode_oper_status = true`, `advanced_feature_bandwidth_reservation_status = "HIGH"`} {
		resource.Test(t, resource.TestCase{
			PreCheck:                 func() { acctest.PreCheck(t) },
			ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
			Steps: []resource.TestStep{{
				Config:      acctest.ProviderConfig(device) + "resource \"fe_ethernet_port_global\" \"this\" {\n  " + setting + "\n}\n",
				ExpectError: regexp.MustCompile(`Invalid Configuration for Read-Only Attribute`),
			}},
		})
	}
}

// TestAccEthernetPortGlobalResourcePortLockNeedsVersion checks that
// global_port_locked_for_config_change is refused before OpenAPI 0.1.14.1.
func TestAccEthernetPortGlobalResourcePortLockNeedsVersion(t *testing.T) {
	device := fakedevice.New(t)
	device.SetApplicationVersion("0.1.13.9")
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: acctest.ProviderConfig(device) + `
resource "fe_ethernet_port_global" "this" {
  global_port_locked_for_config_change = true
}
`,
			ExpectError: regexp.MustCompile(`requires OpenAPI version 0\.1\.14\.1`),
		}},
	})
}
