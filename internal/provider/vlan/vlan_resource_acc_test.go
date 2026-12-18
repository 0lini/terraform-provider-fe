// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package vlan_test

import (
	"fmt"
	"net/http"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	acctest "terraform-provider-fe/internal/acceptance_tests"
	fakedevice "terraform-provider-fe/internal/acceptance_tests/fake_device"
)

func TestAccVlanResourceMulticastInterfaceOrder(t *testing.T) {
	device := fakedevice.New(t)
	config := func(multicast bool) string {
		return acctest.ProviderConfig(device) + fmt.Sprintf(`
resource "fe_vlan" "test" {
  id = 100
  name = "users"
  vlan_type = "PORT_MSTP_RSTP"
  stp_name = "0"
	address_list = [{ address = { ip_address_type = "IPv4", address = "192.0.2.1", mask_length = 24 } }]
  spb_mcast_enabled = %t
  ip_interface_enabled = false
}
`, multicast)
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config(true),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_vlan.test", "spb_mcast_enabled", "true"),
					resource.TestCheckResourceAttr("fe_vlan.test", "ip_interface_enabled", "false"),
					acctest.CheckRequestCount(device, http.MethodPost, "/v0/configuration/vrf/GlobalRouter/vlan", 1),
					acctest.CheckRequestCount(device, http.MethodPatch, "/v0/configuration/vlan/100", 2),
				),
			},
			{Config: config(false)},
			{
				PreConfig: device.ResetRequests,
				Config:    config(true),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_vlan.test", "spb_mcast_enabled", "true"),
					resource.TestCheckResourceAttr("fe_vlan.test", "ip_interface_enabled", "false"),
					acctest.CheckRequestCount(device, http.MethodPatch, "/v0/configuration/vlan/100", 2),
				),
			},
			{Config: config(true), PlanOnly: true},
		},
	})
}

func TestAccVlanResourceLifecycle(t *testing.T) {
	device := fakedevice.New(t)
	config := func(name, port, untaggedPort, address, vlanType string) string {
		stpName := "0"
		if vlanType == "SPBM_BVLAN" {
			stpName = "62"
		}
		return acctest.ProviderConfig(device) + fmt.Sprintf(`
resource "fe_vlan" "test" {
  id        = 100
	vlan_type = %q
  stp_name  = %q
  name      = %q
  tagged_interfaces = [{ interface_type = "PORT", interface_name = %q }]
	untagged_interfaces = [{ interface_type = "PORT", interface_name = %q }]
  address_list = [{ address = { ip_address_type = "IPv4", address = %q, mask_length = 24 }, name = "primary" }]
}
data "fe_vlan" "test" {
  id = fe_vlan.test.id
}
data "fe_vlans" "test" {
  page_size  = 10
  start      = 0
  depends_on = [fe_vlan.test]
}
data "fe_vlan_state" "test" {
  id = fe_vlan.test.id
}
data "fe_vlans_state" "test" {
  depends_on = [fe_vlan.test]
}
`, vlanType, stpName, name, port, untaggedPort, address)
	}
	updated := config("renamed", "1:2", "1:4", "198.51.100.1", "SPBM_BVLAN")
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy: acctest.CheckDevice(func() error {
			if _, exists := device.VLAN("100"); exists {
				return fmt.Errorf("VLAN still exists after destroy")
			}
			return nil
		}),
		Steps: []resource.TestStep{
			{
				Config: config("users", "1:1", "1:3", "192.0.2.1", "PORT_MSTP_RSTP"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_vlan.test", "vr_name", "GlobalRouter"),
					resource.TestCheckResourceAttr("fe_vlan.test", "address_list.0.address.address", "192.0.2.1"),
					resource.TestCheckResourceAttr("data.fe_vlan.test", "name", "users"),
					resource.TestCheckResourceAttr("data.fe_vlans.test", "vlans.#", "1"),
					resource.TestCheckResourceAttr("data.fe_vlans.test", "page_size", "10"),
					resource.TestCheckResourceAttr("data.fe_vlan_state.test", "state", "ACTIVE"),
					resource.TestCheckResourceAttr("data.fe_vlans_state.test", "vlans_state.#", "1"),
				),
			},
			{
				PreConfig: device.ResetRequests,
				Config:    config("users", "1:1", "1:3", "198.51.100.1", "PORT_MSTP_RSTP"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_vlan.test", plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_vlan.test", "address_list.0.address.address", "198.51.100.1"),
					acctest.CheckRequestCount(device, http.MethodPatch, "/v0/configuration/vlan/100", 0),
					acctest.CheckRequestCount(device, http.MethodDelete, "/v0/configuration/vrf/GlobalRouter/vlan/100", 1),
					acctest.CheckRequestCount(device, http.MethodPost, "/v0/configuration/vrf/GlobalRouter/vlan", 1),
				),
			},
			{
				PreConfig: device.ResetRequests,
				Config:    config("users", "1:2", "1:4", "198.51.100.1", "PORT_MSTP_RSTP"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_vlan.test", plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_vlan.test", "tagged_interfaces.0.interface_name", "1:2"),
					resource.TestCheckResourceAttr("fe_vlan.test", "untagged_interfaces.0.interface_name", "1:4"),
					acctest.CheckRequestCount(device, http.MethodPost, "/v0/operation/vlan/100/interfaces/:remove", 1),
					acctest.CheckRequestCount(device, http.MethodPost, "/v0/operation/vlan/100/interfaces/:add", 1),
					acctest.CheckRequestCount(device, http.MethodDelete, "/v0/configuration/vrf/GlobalRouter/vlan/100", 0),
					acctest.CheckRequestCount(device, http.MethodPost, "/v0/configuration/vrf/GlobalRouter/vlan", 0),
				),
			},
			{
				PreConfig: device.ResetRequests,
				Config:    updated,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_vlan.test", plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_vlan.test", "name", "renamed"),
					resource.TestCheckResourceAttr("fe_vlan.test", "vlan_type", "SPBM_BVLAN"),
					resource.TestCheckResourceAttr("fe_vlan.test", "tagged_interfaces.0.interface_name", "1:2"),
					resource.TestCheckResourceAttr("fe_vlan.test", "untagged_interfaces.0.interface_name", "1:4"),
					resource.TestCheckResourceAttr("fe_vlan.test", "address_list.0.address.address", "198.51.100.1"),
					acctest.CheckRequestCount(device, http.MethodPatch, "/v0/configuration/vlan/100", 0),
					acctest.CheckRequestCount(device, http.MethodDelete, "/v0/configuration/vrf/GlobalRouter/vlan/100", 1),
					acctest.CheckRequestCount(device, http.MethodPost, "/v0/configuration/vrf/GlobalRouter/vlan", 1),
				),
			},
			{ResourceName: "fe_vlan.test", ImportState: true, ImportStateId: "100", ImportStateVerify: true},
			{
				PreConfig: func() {
					configuration, _ := device.VLAN("100")
					configuration["name"] = "changed-on-device"
					device.SetVLAN("100", configuration)
					device.ResetRequests()
				},
				Config: updated,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_vlan.test", plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_vlan.test", "name", "renamed"),
					acctest.CheckRequestCount(device, http.MethodPatch, "/v0/configuration/vlan/100", 1),
					acctest.CheckRequestCount(device, http.MethodDelete, "/v0/configuration/vrf/GlobalRouter/vlan/100", 0),
					acctest.CheckRequestCount(device, http.MethodPost, "/v0/configuration/vrf/GlobalRouter/vlan", 0),
				),
			},
			{
				PreConfig: func() { device.DeleteVLAN("100") },
				Config:    updated,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_vlan.test", plancheck.ResourceActionCreate)},
				},
				Check: resource.TestCheckResourceAttr("fe_vlan.test", "name", "renamed"),
			},
		},
	})
}

func TestAccVlanResourceReadOnlyL3Mtu(t *testing.T) {
	device := fakedevice.New(t)
	for _, mtu := range []int{1500, 1600} {
		t.Run(fmt.Sprintf("l3mtu=%d", mtu), func(t *testing.T) {
			config := acctest.ProviderConfig(device) + fmt.Sprintf(`
resource "fe_vlan" "test" {
  id = 100
  vlan_type = "PORT_MSTP_RSTP"
  stp_name = "0"
  l3mtu = %d
}
`, mtu)
			resource.Test(t, resource.TestCase{
				PreCheck:                 func() { acctest.PreCheck(t) },
				ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config: config, PlanOnly: true,
					ExpectError: regexp.MustCompile(`(?s)(read.only|unconfigurable|cannot be set).*l3mtu|l3mtu.*(read.only|unconfigurable|cannot be set)`),
				}},
			})
		})
	}
}

func TestAccVlanResourceAdoptExisting(t *testing.T) {
	device := fakedevice.New(t)
	device.SetVLAN("100", map[string]any{
		"id": 100, "name": "users", "vlanType": "PORT_MSTP_RSTP", "vrName": "tenant",
		"dynamic": false, "l3Mtu": 1500, "stpName": "0",
	})
	config := acctest.ProviderConfig(device) + `
resource "fe_vlan" "test" {
  id   = 100
  name = "users"
	vlan_type = "PORT_MSTP_RSTP"
	stp_name = "0"
}
`
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy: acctest.CheckDevice(func() error {
			if _, exists := device.VLAN("100"); exists {
				return fmt.Errorf("adopted VLAN still exists after destroy")
			}
			return nil
		}),
		Steps: []resource.TestStep{
			{
				PreConfig: device.ResetRequests,
				Config:    config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_vlan.test", "id", "100"),
					resource.TestCheckResourceAttr("fe_vlan.test", "vlan_type", "PORT_MSTP_RSTP"),
					resource.TestCheckResourceAttr("fe_vlan.test", "name", "users"),
					resource.TestCheckResourceAttr("fe_vlan.test", "vr_name", "tenant"),
					resource.TestCheckResourceAttr("fe_vlan.test", "l3mtu", "1500"),
					acctest.CheckRequestCount(device, http.MethodPost, "/v0/configuration/vrf/GlobalRouter/vlan", 0),
					acctest.CheckRequestCount(device, http.MethodPost, "/v0/configuration/vrf/tenant/vlan", 0),
					acctest.CheckRequestCount(device, http.MethodPatch, "/v0/configuration/vlan/100", 0),
				),
			},
			{Config: config, PlanOnly: true},
			{
				ResourceName:      "fe_vlan.test",
				ImportState:       true,
				ImportStateId:     "100",
				ImportStateVerify: true,
			},
			{Config: config, PlanOnly: true},
		},
	})
}

func TestAccVlanResourceImportExistingVRF(t *testing.T) {
	device := fakedevice.New(t)
	device.SetVLAN("100", map[string]any{
		"id": 100, "name": "users", "vlanType": "PORT_MSTP_RSTP", "vrName": "tenant", "stpName": "0",
	})
	config := acctest.ProviderConfig(device) + `
resource "fe_vlan" "test" {
  id   = 100
  name = "users"
	vlan_type = "PORT_MSTP_RSTP"
	stp_name = "0"
}
`
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy: acctest.CheckDevice(func() error {
			if _, exists := device.VLAN("100"); exists {
				return fmt.Errorf("imported VLAN still exists after destroy")
			}
			return nil
		}),
		Steps: []resource.TestStep{
			{
				Config:             config,
				ResourceName:       "fe_vlan.test",
				ImportState:        true,
				ImportStateId:      "100",
				ImportStatePersist: true,
			},
			{Config: config, PlanOnly: true},
		},
	})
}

func TestAccVlanResourceRejectMismatchingAdoption(t *testing.T) {
	device := fakedevice.New(t)
	device.SetVLAN("100", map[string]any{
		"id": 100, "name": "existing", "vlanType": "PORT_MSTP_RSTP", "vrName": "GlobalRouter", "stpName": "0",
	})
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy: acctest.CheckDevice(func() error {
			configuration, exists := device.VLAN("100")
			if !exists || configuration["name"] != "existing" {
				return fmt.Errorf("failed adoption modified or deleted the existing VLAN")
			}
			return nil
		}),
		Steps: []resource.TestStep{
			{
				Config: acctest.ProviderConfig(device) + `
resource "fe_vlan" "test" {
  id   = 100
  name = "wanted"
	vlan_type = "PORT_MSTP_RSTP"
	stp_name = "0"
}
`,
				ExpectError: regexp.MustCompile("Existing VLAN configuration mismatch"),
			},
			{
				Config: acctest.ProviderConfig(device),
				Check: resource.ComposeAggregateTestCheckFunc(
					acctest.CheckRequestCount(device, http.MethodPost, "/v0/configuration/vrf/GlobalRouter/vlan", 0),
					acctest.CheckRequestCount(device, http.MethodPatch, "/v0/configuration/vlan/100", 0),
					acctest.CheckRequestCount(device, http.MethodDelete, "/v0/configuration/vrf/GlobalRouter/vlan/100", 0),
				),
			},
		},
	})
}

// checkNoMembershipChange fails when the step sent a membership operation for
// the VLAN; the step's PreConfig must call device.ResetRequests.
func checkNoMembershipChange(device *fakedevice.Device, vlan string) resource.TestCheckFunc {
	return resource.ComposeAggregateTestCheckFunc(
		acctest.CheckRequestCount(device, http.MethodPost, "/v0/operation/vlan/"+vlan+"/interfaces/:remove", 0),
		acctest.CheckRequestCount(device, http.MethodPost, "/v0/operation/vlan/"+vlan+"/interfaces/:add", 0),
	)
}

// checkMembershipChange compares the body of the one membership operation
// (":add" or ":remove") the step sent for the VLAN.
func checkMembershipChange(device *fakedevice.Device, vlan, operation, want string) resource.TestCheckFunc {
	return acctest.CheckDevice(func() error {
		var bodies []string
		for _, request := range device.Requests() {
			if request.Method == http.MethodPost && request.Path == "/v0/operation/vlan/"+vlan+"/interfaces/"+operation {
				bodies = append(bodies, string(request.Body))
			}
		}
		if len(bodies) != 1 || bodies[0] != want {
			return fmt.Errorf("VLAN %s %s requests %v, want one with %s", vlan, operation, bodies, want)
		}
		return nil
	})
}

// TestAccVlanResourceLacpLagMembers checks the VLANs of an LACP LAG, which are
// configured on its member ports: the switch reports the ports as the LAG
// while LACP is up (measured on virtual Fabric Engine 9.4.0.0,
// lacp_vlan_probe.py in the lab tests). That is no difference, and nothing is
// removed and added again, which would take the VLAN off the LAG; changes made
// on the device are still found and repaired.
func TestAccVlanResourceLacpLagMembers(t *testing.T) {
	device := fakedevice.New(t)
	// The LAG is created after the VLANs of its member ports.
	config := acctest.ProviderConfig(device) + `
resource "fe_vlan" "untagged" {
  id                  = 700
  vlan_type           = "PORT_MSTP_RSTP"
  stp_name            = "0"
  untagged_interfaces = [{ interface_type = "PORT", interface_name = "1:13" }, { interface_type = "PORT", interface_name = "1:14" }]
  tagged_interfaces   = [{ interface_type = "PORT", interface_name = "1:20" }]
}
resource "fe_vlan" "tagged" {
  id                = 701
  vlan_type         = "PORT_MSTP_RSTP"
  stp_name          = "0"
  tagged_interfaces = [{ interface_type = "PORT", interface_name = "1:14" }, { interface_type = "PORT", interface_name = "1:13" }]
}
resource "fe_lag" "test" {
  id           = "13"
  mode         = "LACP"
  lacp_key     = "13"
  member_ports = ["1:13", "1:14"]
  depends_on   = [fe_vlan.untagged, fe_vlan.tagged]
}
`
	noChange := resource.ComposeAggregateTestCheckFunc(
		checkNoMembershipChange(device, "700"),
		checkNoMembershipChange(device, "701"),
		resource.TestCheckResourceAttr("fe_vlan.untagged", "untagged_interfaces.#", "2"),
		resource.TestCheckResourceAttr("fe_vlan.untagged", "untagged_interfaces.0.interface_type", "PORT"),
		resource.TestCheckResourceAttr("fe_vlan.untagged", "untagged_interfaces.0.interface_name", "1:13"),
		resource.TestCheckResourceAttr("fe_vlan.untagged", "untagged_interfaces.1.interface_name", "1:14"),
		resource.TestCheckResourceAttr("fe_vlan.untagged", "tagged_interfaces.0.interface_name", "1:20"),
		resource.TestCheckResourceAttr("fe_vlan.tagged", "tagged_interfaces.#", "2"),
		resource.TestCheckResourceAttr("fe_vlan.tagged", "tagged_interfaces.0.interface_type", "PORT"),
		resource.TestCheckResourceAttr("fe_vlan.tagged", "tagged_interfaces.0.interface_name", "1:14"),
		resource.TestCheckResourceAttr("fe_vlan.tagged", "tagged_interfaces.1.interface_name", "1:13"),
	)
	emptyPlan := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				// LACP is negotiated: the device reports LAG 13 instead of the ports.
				PreConfig: func() {
					device.SetLACPUp("13", true)
					device.ResetRequests()
				},
				Config:           config,
				ConfigPlanChecks: emptyPlan,
				Check:            noChange,
			},
			{
				// LACP is down again: the device reports the ports.
				PreConfig: func() {
					device.SetLACPUp("13", false)
					device.ResetRequests()
				},
				Config:           config,
				ConfigPlanChecks: emptyPlan,
				Check:            noChange,
			},
			{
				// Changes on the device while LACP is up: the LAG is no member of
				// VLAN 700 any more, and VLAN 701 has another port.
				PreConfig: func() {
					device.SetLACPUp("13", true)
					untagged, _ := device.VLAN("700")
					untagged["untaggedInterfaces"] = []any{}
					device.SetVLAN("700", untagged)
					tagged, _ := device.VLAN("701")
					members, _ := tagged["taggedInterfaces"].([]any)
					tagged["taggedInterfaces"] = append(append([]any{}, members...), map[string]any{"interfaceType": "PORT", "interfaceName": "1:21"})
					device.SetVLAN("701", tagged)
					device.ResetRequests()
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("fe_vlan.untagged", plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction("fe_vlan.tagged", plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction("fe_lag.test", plancheck.ResourceActionNoop),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					acctest.CheckRequestCount(device, http.MethodPost, "/v0/operation/vlan/700/interfaces/:remove", 0),
					checkMembershipChange(device, "700", ":add", `[{"interfaceName":"1:13","interfaceType":"PORT","tagType":"UNTAG"},{"interfaceName":"1:14","interfaceType":"PORT","tagType":"UNTAG"}]`),
					checkMembershipChange(device, "701", ":remove", `[{"interfaceName":"1:21","interfaceType":"PORT","tagType":"TAG"}]`),
					acctest.CheckRequestCount(device, http.MethodPost, "/v0/operation/vlan/701/interfaces/:add", 0),
					acctest.CheckDevice(func() error {
						untagged, _ := device.VLAN("700")
						tagged, _ := device.VLAN("701")
						if got := fmt.Sprint(untagged["untaggedInterfaces"], tagged["taggedInterfaces"]); got != "[map[interfaceName:1:13 interfaceType:PORT] map[interfaceName:1:14 interfaceType:PORT]] [map[interfaceName:1:14 interfaceType:PORT] map[interfaceName:1:13 interfaceType:PORT]]" {
							return fmt.Errorf("VLAN members on the device after the repair: %s", got)
						}
						return nil
					}),
				),
			},
			{
				PreConfig:        device.ResetRequests,
				Config:           config,
				ConfigPlanChecks: emptyPlan,
				Check:            noChange,
			},
		},
	})
}

// lacpLagDevice returns a device with VLAN 700 on the member ports of LACP LAG
// 13, whose LACP is up, so that the device reports the LAG as the member.
func lacpLagDevice(t *testing.T) (*fakedevice.Device, string) {
	t.Helper()
	device := fakedevice.New(t)
	device.SetVLAN("700", map[string]any{
		"id": 700, "name": "VLAN-700", "vlanType": "PORT_MSTP_RSTP", "vrName": "GlobalRouter", "dynamic": false, "l3Mtu": 1500, "stpName": "0",
		"taggedInterfaces": []any{},
		"untaggedInterfaces": []any{
			map[string]any{"interfaceType": "PORT", "interfaceName": "1:13"},
			map[string]any{"interfaceType": "PORT", "interfaceName": "1:14"},
		},
	})
	device.SetLAG(fakedevice.LAG{ID: "13", Mode: "LACP", LACPKey: "13", MemberPorts: []string{"1:13", "1:14"}})
	device.SetLACPUp("13", true)
	return device, acctest.ProviderConfig(device) + `
resource "fe_vlan" "test" {
  id                  = 700
  vlan_type           = "PORT_MSTP_RSTP"
  stp_name            = "0"
  untagged_interfaces = [{ interface_type = "PORT", interface_name = "1:13" }, { interface_type = "PORT", interface_name = "1:14" }]
}
`
}

// TestAccVlanResourceLacpLagImport imports a VLAN while LACP is up. The import
// has no earlier value to compare with, so the state gets the LAG as the device
// reports it. The configuration has the member ports: the first apply changes
// only the state and sends no membership operation.
func TestAccVlanResourceLacpLagImport(t *testing.T) {
	device, config := lacpLagDevice(t)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:             config,
				ResourceName:       "fe_vlan.test",
				ImportState:        true,
				ImportStateId:      "700",
				ImportStatePersist: true,
			},
			{
				PreConfig: device.ResetRequests,
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_vlan.test", plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkNoMembershipChange(device, "700"),
					acctest.CheckRequestCount(device, http.MethodPatch, "/v0/configuration/vlan/700", 0),
					resource.TestCheckResourceAttr("fe_vlan.test", "untagged_interfaces.#", "2"),
					resource.TestCheckResourceAttr("fe_vlan.test", "untagged_interfaces.0.interface_type", "PORT"),
					resource.TestCheckResourceAttr("fe_vlan.test", "untagged_interfaces.0.interface_name", "1:13"),
					resource.TestCheckResourceAttr("fe_vlan.test", "untagged_interfaces.1.interface_name", "1:14"),
				),
			},
			{
				PreConfig:        device.ResetRequests,
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            checkNoMembershipChange(device, "700"),
			},
		},
	})
}

// TestAccVlanResourceLacpLagAdopt creates a VLAN that exists on the device
// while LACP is up: the configured member ports match the reported LAG, so the
// VLAN is adopted without a change.
func TestAccVlanResourceLacpLagAdopt(t *testing.T) {
	device, config := lacpLagDevice(t)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				PreConfig: device.ResetRequests,
				Config:    config,
				Check: resource.ComposeAggregateTestCheckFunc(
					checkNoMembershipChange(device, "700"),
					acctest.CheckRequestCount(device, http.MethodPost, "/v0/configuration/vrf/GlobalRouter/vlan", 0),
					acctest.CheckRequestCount(device, http.MethodPatch, "/v0/configuration/vlan/700", 0),
					resource.TestCheckResourceAttr("fe_vlan.test", "untagged_interfaces.#", "2"),
					resource.TestCheckResourceAttr("fe_vlan.test", "untagged_interfaces.0.interface_type", "PORT"),
					resource.TestCheckResourceAttr("fe_vlan.test", "untagged_interfaces.1.interface_name", "1:14"),
				),
			},
			{
				PreConfig:        device.ResetRequests,
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            checkNoMembershipChange(device, "700"),
			},
		},
	})
}
