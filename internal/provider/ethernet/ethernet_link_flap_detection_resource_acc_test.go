// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package ethernet_test

import (
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	acctest "terraform-provider-fe/internal/acceptance_tests"
	fakedevice "terraform-provider-fe/internal/acceptance_tests/fake_device"
)

const linkFlapRequestPath = "/v0/configuration/link-flap-detect/global"

// checkLinkFlap compares link-flap detection settings on the simulated device.
func checkLinkFlap(device *fakedevice.Device, want map[string]any) resource.TestCheckFunc {
	return acctest.CheckDevice(func() error {
		got := device.LinkFlap()
		for name, value := range want {
			if !reflect.DeepEqual(got[name], value) {
				return fmt.Errorf("link-flap setting %s is %#v on the device, want %#v", name, got[name], value)
			}
		}
		return nil
	})
}

// TestAccEthernetLinkFlapDetectionResourceLifecycle covers create, update,
// drift and destroy, which resets interval and threshold to the Fabric Engine
// defaults (60 and 20) and leaves the other settings (CheckDestroy).
func TestAccEthernetLinkFlapDetectionResourceLifecycle(t *testing.T) {
	device := fakedevice.New(t)
	config := func(interval, threshold int) string {
		return acctest.ProviderConfig(device) + fmt.Sprintf(`
resource "fe_ethernet_link_flap_detection" "this" {
  enabled       = true
  disable_port  = true
  generate_trap = false
  interval      = %d
  threshold     = %d
}
`, interval, threshold)
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			return checkLinkFlap(device, map[string]any{"interval": int64(60), "threshold": int64(20), "enabled": true, "disablePort": true})(nil)
		},
		Steps: []resource.TestStep{
			{
				Config: config(30, 5),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_ethernet_link_flap_detection.this", "interval", "30"),
					checkLinkFlap(device, map[string]any{"enabled": true, "disablePort": true, "generateTrap": false, "interval": int64(30), "threshold": int64(5)}),
				),
			},
			{
				PreConfig: device.ResetRequests,
				Config:    config(30, 8),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_ethernet_link_flap_detection.this", plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkLinkFlap(device, map[string]any{"threshold": int64(8)}),
					checkLastPatch(device, linkFlapRequestPath, map[string]any{"threshold": 8}),
				),
			},
			{
				PreConfig: func() { device.PatchLinkFlap(map[string]any{"interval": int64(120)}) },
				Config:    config(30, 8),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_ethernet_link_flap_detection.this", plancheck.ResourceActionUpdate)},
				},
				Check: checkLinkFlap(device, map[string]any{"interval": int64(30)}),
			},
		},
	})
}

// TestAccEthernetLinkFlapDetectionResourceOutOfRange checks that an interval
// outside the Fabric Engine range (2-600) is reported.
func TestAccEthernetLinkFlapDetectionResourceOutOfRange(t *testing.T) {
	device := fakedevice.New(t)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: acctest.ProviderConfig(device) + `
resource "fe_ethernet_link_flap_detection" "this" {
  interval = 1
}
`,
			ExpectError: regexp.MustCompile(`interval`),
		}},
	})
}

// TestAccEthernetLinkFlapDetectionResourceEnableRules checks the Fabric Engine
// rule for enabled and the two actions (Device_check_results.md F-23): the
// impossible combinations are refused at plan time; disabling clears the
// actions without an inconsistent result; enabling, or clearing the last
// action, while the actions left out are false on the device is refused
// before any PATCH; enabling with an action works; and clearing both actions
// turns detection off.
func TestAccEthernetLinkFlapDetectionResourceEnableRules(t *testing.T) {
	device := fakedevice.New(t)
	config := func(body string) string {
		return acctest.ProviderConfig(device) + "resource \"fe_ethernet_link_flap_detection\" \"this\" {\n" + body + "\n}\n"
	}
	const address = "fe_ethernet_link_flap_detection.this"
	// A step that expects an error skips its Check, so the next step's
	// PreConfig verifies that the refused step sent no PATCH and left the
	// settings as they were (the refused step resets the request log first).
	unchanged := func(want map[string]any) func() {
		return func() {
			if got := device.CountRequests(http.MethodPatch, linkFlapRequestPath); got != 0 {
				t.Errorf("refused step sent %d PATCH requests, want none", got)
			}
			if err := checkLinkFlap(device, want)(nil); err != nil {
				t.Errorf("after the refused step: %v", err)
			}
		}
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      config("enabled = true\ngenerate_trap = false\ndisable_port = false"),
				ExpectError: regexp.MustCompile(`(?s)Missing link-flap detection action.*When enabled is true, generate_trap or disable_port must be set to true\.`),
			},
			{
				Config:      config("enabled = false\ngenerate_trap = true"),
				ExpectError: regexp.MustCompile(`Link-flap action with detection disabled`),
			},
			{
				// Disable: the device clears both actions; the state follows.
				Config: config("enabled = false"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "generate_trap", "false"),
					resource.TestCheckResourceAttr(address, "disable_port", "false"),
					checkLinkFlap(device, map[string]any{"enabled": false, "generateTrap": false, "disablePort": false}),
				),
			},
			{
				// Both actions are false on the device: refused before the PATCH.
				PreConfig:   device.ResetRequests,
				Config:      config("enabled = true"),
				ExpectError: regexp.MustCompile(`(?s)Missing link-flap detection action.*generate_trap or disable_port must be set to true\.`),
			},
			{
				PreConfig: unchanged(map[string]any{"enabled": false, "generateTrap": false, "disablePort": false}),
				Config:    config("enabled = true\ndisable_port = true"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "enabled", "true"),
					checkLinkFlap(device, map[string]any{"enabled": true, "generateTrap": false, "disablePort": true}),
				),
			},
			{
				// Clearing the last action with enabled = true and
				// generate_trap left out (false on the device): refused, the
				// device keeps detection on.
				PreConfig:   device.ResetRequests,
				Config:      config("enabled = true\ndisable_port = false"),
				ExpectError: regexp.MustCompile(`(?s)Missing link-flap detection action.*generate_trap or disable_port must be set to true\.`),
			},
			{
				// Switching the action in one step works.
				PreConfig: unchanged(map[string]any{"enabled": true, "generateTrap": false, "disablePort": true}),
				Config:    config("enabled = true\ngenerate_trap = true\ndisable_port = false"),
				Check:     checkLinkFlap(device, map[string]any{"enabled": true, "generateTrap": true, "disablePort": false}),
			},
			{
				// Clearing both actions (enabled left out) turns detection off.
				Config: config("generate_trap = false\ndisable_port = false"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "enabled", "false"),
					checkLinkFlap(device, map[string]any{"enabled": false}),
				),
			},
			{
				// An action true from another resource is unknown at plan.
				// Terraform validates again at apply with the value known, so
				// ValidateConfig still refuses it before any PATCH.
				PreConfig: device.ResetRequests,
				Config: config("enabled = false\ngenerate_trap = terraform_data.action.output") +
					"resource \"terraform_data\" \"action\" {\n  input = true\n}\n",
				ExpectError: regexp.MustCompile(`Link-flap action with detection disabled`),
			},
			{
				PreConfig: unchanged(map[string]any{"enabled": false, "generateTrap": false, "disablePort": false}),
				Config:    config("enabled = false"),
				Check:     checkLinkFlap(device, map[string]any{"enabled": false, "generateTrap": false, "disablePort": false}),
			},
		},
	})
}
