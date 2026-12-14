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
