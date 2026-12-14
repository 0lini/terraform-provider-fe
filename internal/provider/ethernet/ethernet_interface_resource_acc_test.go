// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package ethernet_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	acctest "terraform-provider-fe/internal/acceptance_tests"
	fakedevice "terraform-provider-fe/internal/acceptance_tests/fake_device"
)

const portsRequestPath = "/v0/configuration/ports"

// checkPort compares settings of one port on the simulated device with want.
func checkPort(device *fakedevice.Device, port string, want map[string]any) resource.TestCheckFunc {
	return acctest.CheckDevice(func() error {
		got, ok := device.EthernetPort(port)
		if !ok {
			return fmt.Errorf("port %s does not exist on the device", port)
		}
		for name, value := range want {
			if !reflect.DeepEqual(got[name], value) {
				return fmt.Errorf("port %s: %s is %#v on the device, want %#v", port, name, got[name], value)
			}
		}
		return nil
	})
}

// checkLastPatch compares the body of the last PATCH to path with want, so a
// test can check that only changed settings are sent.
func checkLastPatch(device *fakedevice.Device, path string, want map[string]any) resource.TestCheckFunc {
	return acctest.CheckDevice(func() error {
		var last []byte
		for _, request := range device.Requests() {
			if request.Method == http.MethodPatch && request.Path == path {
				last = request.Body
			}
		}
		if last == nil {
			return fmt.Errorf("no PATCH %s was sent", path)
		}
		var got map[string]any
		if err := json.Unmarshal(last, &got); err != nil {
			return err
		}
		wantJSON, _ := json.Marshal(want)
		var wantNormalised map[string]any
		_ = json.Unmarshal(wantJSON, &wantNormalised)
		if !reflect.DeepEqual(got, wantNormalised) {
			return fmt.Errorf("PATCH %s sent %s, want %s", path, last, wantJSON)
		}
		return nil
	})
}

// TestAccEthernetInterfaceResourceLifecycle covers adopting a port (only the
// changed settings are sent), an update, drift, import, and destroy, which
// leaves the port configured. Every step is followed by the framework's check
// that a second plan is empty.
func TestAccEthernetInterfaceResourceLifecycle(t *testing.T) {
	device := fakedevice.New(t)
	config := func(body string) string {
		return acctest.ProviderConfig(device) + "resource \"fe_ethernet_interface\" \"test\" {\n  port = \"1:3\"\n" + body + "}\n"
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		// Destroy only removes the port from state: the settings stay.
		CheckDestroy: func(*terraform.State) error {
			return checkPort(device, "1:3", map[string]any{"description": "tf-acc renamed", "debounceTimer": int64(5), "eee": true})(nil)
		},
		Steps: []resource.TestStep{
			{
				// enabled = true matches the device, so it is not sent.
				PreConfig: device.ResetRequests,
				Config: config(`
  description    = "tf-acc"
  enabled        = true
  debounce_timer = 5
  eee            = true
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_ethernet_interface.test", "description", "tf-acc"),
					resource.TestCheckResourceAttr("fe_ethernet_interface.test", "speed", "100M"),
					resource.TestCheckNoResourceAttr("fe_ethernet_interface.test", "vim_group_speed_only"),
					checkPort(device, "1:3", map[string]any{"description": "tf-acc", "debounceTimer": int64(5), "eee": true}),
					acctest.CheckRequestCount(device, http.MethodPatch, portsRequestPath+"/1:3", 1),
					checkLastPatch(device, portsRequestPath+"/1:3", map[string]any{"description": "tf-acc", "debounceTimer": 5, "eee": true}),
				),
			},
			{
				PreConfig: device.ResetRequests,
				Config: config(`
  description    = "tf-acc renamed"
  enabled        = true
  debounce_timer = 5
  eee            = true
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_ethernet_interface.test", plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkPort(device, "1:3", map[string]any{"description": "tf-acc renamed"}),
					checkLastPatch(device, portsRequestPath+"/1:3", map[string]any{"description": "tf-acc renamed"}),
				),
			},
			{
				// A change on the switch is planned as an update and reverted.
				PreConfig: func() {
					device.PatchEthernetPort("1:3", map[string]any{"description": "changed on the switch", "eee": false, "speed": "1G"})
				},
				Config: config(`
  description    = "tf-acc renamed"
  enabled        = true
  debounce_timer = 5
  eee            = true
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_ethernet_interface.test", plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkPort(device, "1:3", map[string]any{"description": "tf-acc renamed", "eee": true, "speed": "1G"}),
					resource.TestCheckResourceAttr("fe_ethernet_interface.test", "speed", "1G"),
				),
			},
			{
				ResourceName:                         "fe_ethernet_interface.test",
				ImportState:                          true,
				ImportStateId:                        "1:3",
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "port",
			},
		},
	})
}

// TestAccEthernetInterfaceResourceGoneFromDevice checks that a port the device
// answers 404 for is removed from state, so the next plan configures it again.
func TestAccEthernetInterfaceResourceGoneFromDevice(t *testing.T) {
	device := fakedevice.New(t)
	config := acctest.ProviderConfig(device) + `
resource "fe_ethernet_interface" "test" {
  port          = "1:5"
  description = "tf-acc"
}
`
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				// The refresh gets a 404 once (for example a port that went
				// away with its module); the port is planned again.
				PreConfig: func() { device.FailNext(http.MethodGet, portsRequestPath+"/1:5", http.StatusNotFound, 1) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_ethernet_interface.test", plancheck.ResourceActionCreate)},
				},
			},
		},
	})
}

// TestAccEthernetInterfaceResourceMatchingSettings checks that adopting a port
// whose settings already match sends no PATCH.
func TestAccEthernetInterfaceResourceMatchingSettings(t *testing.T) {
	device := fakedevice.New(t)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: acctest.ProviderConfig(device) + `
resource "fe_ethernet_interface" "test" {
  port                       = "1:7"
  enabled                  = true
  auto_negotiation_enabled = true
  flow_control             = "DISABLE"
}
`,
				Check: acctest.CheckRequestCount(device, http.MethodPatch, portsRequestPath+"/1:7", 0),
			},
		},
	})
}

// TestAccEthernetInterfaceResourcePortChangeReplaces checks that a new port plans a
// replace: the new port is configured and the old one keeps its settings
// (destroy does not reset a port).
func TestAccEthernetInterfaceResourcePortChangeReplaces(t *testing.T) {
	device := fakedevice.New(t)
	config := func(port string) string {
		return acctest.ProviderConfig(device) + fmt.Sprintf(`
resource "fe_ethernet_interface" "test" {
  port          = %q
  description = "tf-acc"
}
`, port)
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config("1:10")},
			{
				Config: config("1:11"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_ethernet_interface.test", plancheck.ResourceActionReplace)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkPort(device, "1:11", map[string]any{"description": "tf-acc"}),
					checkPort(device, "1:10", map[string]any{"description": "tf-acc"}),
				),
			},
		},
	})
}

// TestAccEthernetInterfaceResourceNativeVLAN checks native_vlan: with
// port_mode true, the device refuses a VLAN the port is not a member of
// (Device_check_results.md F-22) and the provider adds its hint; once the
// port is a member, the VLAN is set.
func TestAccEthernetInterfaceResourceNativeVLAN(t *testing.T) {
	device := fakedevice.New(t)
	device.SetVLAN("20", map[string]any{"taggedInterfaces": []any{}, "untaggedInterfaces": []any{}})
	config := acctest.ProviderConfig(device) + `
resource "fe_ethernet_interface" "trunk" {
  port          = "1:12"
  port_mode   = true
  native_vlan = 20
}
`
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)Check native VLAN prerequisites.*Cannot set native_vlan=20: port 1:12 is not a member of the VLAN's\s+taggedInterfaces or untaggedInterfaces list`),
			},
			{
				PreConfig: func() {
					device.SetPortVLANs("1:12", 20)
					device.SetVLAN("20", map[string]any{"untaggedInterfaces": []any{map[string]any{"interfaceName": "1:12", "interfaceType": "PORT"}}})
				},
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_ethernet_interface.trunk", "native_vlan", "20"),
					checkPort(device, "1:12", map[string]any{"nativeVlan": int64(20), "portMode": true}),
				),
			},
		},
	})
}

// TestAccEthernetInterfaceResourceInvalidConfig checks errors the provider or
// the device reports for a configuration that cannot work.
func TestAccEthernetInterfaceResourceInvalidConfig(t *testing.T) {
	device := fakedevice.New(t)
	for name, tc := range map[string]struct {
		body string
		want string
	}{
		"native_vlan without port_mode": {"port = \"1:2\"\nnative_vlan = 20", `port_mode must be explicitly set to true`},
		"unknown port":                  {"port = \"9:99\"\ndescription = \"x\"", `HTTP 404\)`},
		"description too long":          {fmt.Sprintf("port = \"1:2\"\ndescription = %q", strings.Repeat("x", 65)), `at most 64`},
		"missing port":                  {`description = "x"`, `The argument "port" is required`},
		"read-only speed":               {"port = \"1:2\"\nspeed = \"10G\"", `Invalid Configuration for Read-Only Attribute|Value for unconfigurable attribute`},
		"removed VIM scope":             {"port = \"1:2\"\nvim_group_speed_only = true", `Unsupported argument`},
	} {
		t.Run(name, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				PreCheck:                 func() { acctest.PreCheck(t) },
				ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config:      acctest.ProviderConfig(device) + "resource \"fe_ethernet_interface\" \"test\" {\n" + tc.body + "\n}\n",
					ExpectError: regexp.MustCompile(tc.want),
				}},
			})
		})
	}
}

// TestAccEthernetInterfaceResourcePortLockNeedsVersion checks that
// port_locked_for_config_change is refused before OpenAPI 0.1.14.1.
func TestAccEthernetInterfaceResourcePortLockNeedsVersion(t *testing.T) {
	device := fakedevice.New(t)
	device.SetApplicationVersion("0.1.13.9")
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: acctest.ProviderConfig(device) + `
resource "fe_ethernet_interface" "test" {
  port                            = "1:2"
  port_locked_for_config_change = true
}
`,
			ExpectError: regexp.MustCompile(`requires OpenAPI version 0\.1\.14\.1`),
		}},
	})
}

// TestAccEthernetExamples applies the Ethernet resource and data source
// examples to the simulated device and imports the interface with the
// documented import ID.
func TestAccEthernetExamples(t *testing.T) {
	device := fakedevice.New(t)
	resources := acctest.Example(t, "resources/fe_ethernet_interface/resource.tf") +
		acctest.Example(t, "resources/fe_ethernet_port_global/resource.tf") +
		acctest.Example(t, "resources/fe_ethernet_link_flap_detection/resource.tf")
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: acctest.ProviderConfig(device) + resources,
				Check: resource.ComposeAggregateTestCheckFunc(
					checkPort(device, "1:2", map[string]any{"description": "Access port"}),
					resource.TestCheckResourceAttr("fe_ethernet_port_global.this", "advanced_feature_bandwidth_reservation", "LOW"),
					resource.TestCheckResourceAttr("fe_ethernet_link_flap_detection.this", "interval", "60"),
				),
			},
			{
				Config: acctest.ProviderConfig(device) + resources +
					acctest.Example(t, "data-sources/fe_ethernet_interface/data-source.tf") +
					acctest.Example(t, "data-sources/fe_ethernet_interfaces/data-source.tf") +
					acctest.Example(t, "data-sources/fe_ethernet_interface_state/data-source.tf") +
					acctest.Example(t, "data-sources/fe_ethernet_interfaces_state/data-source.tf") +
					acctest.Example(t, "data-sources/fe_ethernet_port_global/data-source.tf") +
					acctest.Example(t, "data-sources/fe_ethernet_link_flap_detection/data-source.tf") +
					acctest.Example(t, "data-sources/fe_ethernet_link_flap_detection_state/data-source.tf") +
					acctest.Example(t, "data-sources/fe_ethernet_eee_states/data-source.tf"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckOutput("access_port_description", "Access port"),
					// A port without a link, as 9.4.1 returns it (Device_check_results.md #24).
					resource.TestCheckResourceAttr("data.fe_ethernet_interface_state.access", "oper_state", "DOWN"),
					resource.TestCheckResourceAttr("data.fe_ethernet_interface_state.access", "oper_duplex", "NONE"),
					resource.TestCheckResourceAttr("data.fe_ethernet_interface_state.access", "local_name", "1/2"),
					resource.TestCheckResourceAttr("data.fe_ethernet_interface_state.access", "utilization.rx.avg", "0"),
					resource.TestCheckResourceAttr("data.fe_ethernet_interfaces.all", "ethernet_interfaces.#", "48"),
					resource.TestCheckResourceAttr("data.fe_ethernet_interfaces_state.all", "ethernet_interfaces_state.#", "48"),
					resource.TestCheckResourceAttr("data.fe_ethernet_link_flap_detection_state.all", "ethernet_link_flap_detection_state.#", "49"), // the ports and mgmt, as on the switch
					resource.TestCheckTypeSetElemNestedAttrs("data.fe_ethernet_link_flap_detection_state.all", "ethernet_link_flap_detection_state.*", map[string]string{"port": "mgmt", "enabled": "true"}),
					resource.TestCheckResourceAttr("data.fe_ethernet_eee_states.all", "ethernet_eee_states.#", "49"), // the ports and mgmt, as on the switch
					resource.TestCheckTypeSetElemNestedAttrs("data.fe_ethernet_eee_states.all", "ethernet_eee_states.*", map[string]string{"name": "mgmt", "settings.eee_status": "UNSUPPORTED"}),
				),
			},
			{
				ResourceName:                         "fe_ethernet_interface.access",
				ImportState:                          true,
				ImportStateId:                        "1:2",
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "port",
			},
		},
	})
}
