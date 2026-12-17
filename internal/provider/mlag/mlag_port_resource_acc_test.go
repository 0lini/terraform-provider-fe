// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package mlag_test

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	acctest "terraform-provider-fe/internal/acceptance_tests"
	fakedevice "terraform-provider-fe/internal/acceptance_tests/fake_device"
)

const portAddress = "fe_mlag_port.server"

func smlts(device *fakedevice.Device, want ...string) func() error {
	return func() error {
		got := device.SMLTs()
		slices.Sort(got)
		if !slices.Equal(got, want) {
			return fmt.Errorf("the SMLTs are %v, want %v", got, want)
		}
		return nil
	}
}

func portTest(t *testing.T, device *fakedevice.Device, left []string, steps ...resource.TestStep) {
	t.Helper()
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy:             func(*terraform.State) error { return smlts(device, left...)() },
		Steps:                    steps,
	})
}

func TestAccMlagPortLifecycle(t *testing.T) {
	device := fakedevice.New(t)
	// An SMLT that Terraform does not manage must stay.
	device.SetLAG(fakedevice.LAG{ID: "99", Name: "other", Mode: "STATIC"})
	device.SetSMLTs("99")
	config := acctest.ProviderConfig(device) + acctest.Example(t, "resources/fe_mlag_port/resource.tf")
	expect := func(want plancheck.ResourceActionType) resource.ConfigPlanChecks {
		return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(portAddress, want)}}
	}
	both := acctest.CheckDevice(smlts(device, "17", "99"))
	portTest(t, device, []string{"99"},
		resource.TestStep{PlanOnly: true, Config: acctest.ProviderConfig(device) + "resource \"fe_mlag_port\" \"server\" {\n  lag_id = \"1:17\"\n}\n", ExpectError: regexp.MustCompile(`LAG ID from 1 to 512`)},
		resource.TestStep{Config: acctest.ProviderConfig(device) + "resource \"fe_mlag_port\" \"server\" {\n  lag_id = \"18\"\n}\n", ExpectError: regexp.MustCompile(`LAG 18 does\s+not exist`)},
		resource.TestStep{Config: config, Check: both},
		resource.TestStep{ResourceName: portAddress, ImportState: true, ImportStateId: "17", ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "lag_id"},
		resource.TestStep{ResourceName: portAddress, ImportState: true, ImportStateId: "1:17", ExpectError: regexp.MustCompile(`must be a LAG ID`)},
		resource.TestStep{PreConfig: func() { device.SetSMLTs("99") }, Config: config, ConfigPlanChecks: expect(plancheck.ResourceActionCreate), Check: both}, // drift
		resource.TestStep{Config: strings.ReplaceAll(config, `"1:17"`, `"1:18"`), ConfigPlanChecks: expect(plancheck.ResourceActionReplace), Check: both},
	)
}

// TestAccMlagPortParallel fails when two resources overwrite each other's
// change of the list.
func TestAccMlagPortParallel(t *testing.T) {
	device := fakedevice.New(t)
	config := func(ids string) string {
		return acctest.ProviderConfig(device) + fmt.Sprintf(`
resource "fe_lag" "all" {
  count        = 12
  id           = tostring(count.index + 1)
  name         = "mlt-${count.index + 1}"
  mode         = "STATIC"
  member_ports = ["1:${count.index + 1}"]
}

resource "fe_mlag_port" "all" {
  count  = %s
  lag_id = fe_lag.all[count.index].id
}
`, ids)
	}
	portTest(t, device, nil,
		resource.TestStep{Config: config("12"), Check: acctest.CheckDevice(smlts(device, "1", "10", "11", "12", "2", "3", "4", "5", "6", "7", "8", "9"))},
		resource.TestStep{Config: config("2"), Check: acctest.CheckDevice(smlts(device, "1", "2"))},
	)
}

// TestAccMlagPortVlans covers the VLANs of an SMLT, which need their I-SID
// before the SMLT can be a member.
func TestAccMlagPortVlans(t *testing.T) {
	device := fakedevice.New(t)
	base := acctest.ProviderConfig(device) + acctest.Example(t, "resources/fe_mlag_port/resource.tf")
	vlan := func(id int, isid string) string {
		return fmt.Sprintf(`
resource "fe_vlan" "v%[1]d" {
  id        = %[1]d
  name      = "v%[1]d"
  vlan_type = "PORT_MSTP_RSTP"
  stp_name  = "0"
  %[2]s
  tagged_interfaces = [{ interface_type = "LAG", interface_name = fe_lag.server.id }]
}
`, id, isid)
	}
	isid := func(value int) string { return fmt.Sprintf("isid = %d\n  isid_name = \"v\"", value) }
	members := func(ids ...string) resource.TestCheckFunc {
		return acctest.CheckDevice(func() error {
			for _, id := range ids {
				settings, _ := device.VLAN(id)
				if tagged, _ := settings["taggedInterfaces"].([]any); len(tagged) != 1 {
					return fmt.Errorf("VLAN %s has the members %v, want LAG 17", id, tagged)
				}
			}
			return smlts(device, "17")()
		})
	}
	portTest(t, device, nil,
		// In one apply, in any order.
		resource.TestStep{Config: base + vlan(510, isid(10510)), Check: members("510")},
		// A new VLAN on the existing SMLT.
		resource.TestStep{Config: base + vlan(510, isid(10510)) + vlan(520, isid(10520)), Check: members("510", "520")},
		// Without a virtual IST the switch removes the SMLT from the VLAN with the old I-SID.
		resource.TestStep{Config: base + vlan(510, isid(10511)) + vlan(520, isid(10520)), Check: members("510", "520")},
		// With one it refuses to remove the I-SID while the SMLT is a member.
		resource.TestStep{
			PreConfig: func() { device.PatchMlagPeer(map[string]any{"vistVlanId": int64(4000)}) },
			Config:    base + vlan(510, isid(10512)) + vlan(520, isid(10520)), Check: members("510", "520"),
		},
		// The same when a VLAN is deleted while the SMLT stays.
		resource.TestStep{Config: base + vlan(510, isid(10512)), Check: resource.ComposeAggregateTestCheckFunc(members("510"), acctest.CheckDevice(func() error {
			if _, exists := device.VLAN("520"); exists {
				return fmt.Errorf("VLAN 520 still exists")
			}
			return nil
		}))},
		resource.TestStep{Config: base + vlan(510, isid(10511)) + vlan(520, isid(10520)) + vlan(530, ""), ExpectError: regexp.MustCompile(`SMLT VLAN\s+must have i-sid`)},
	)
}

func TestAccMlagPortsDataSources(t *testing.T) {
	device := fakedevice.New(t)
	config := acctest.ProviderConfig(device) + acctest.Example(t, "resources/fe_mlag_port/resource.tf")
	for _, name := range []string{"fe_mlag_ports", "fe_mlag_ports_state"} {
		config += strings.Replace(acctest.Example(t, "data-sources/"+name+"/data-source.tf"), "{}", "{\n  depends_on = [fe_mlag_port.server]\n}", 1)
	}
	portTest(t, device, nil, resource.TestStep{Config: config, ConfigStateChecks: []statecheck.StateCheck{
		statecheck.ExpectKnownOutputValue("smlts", knownvalue.TupleExact([]knownvalue.Check{knownvalue.StringExact("17")})),
		statecheck.ExpectKnownOutputValue("smlts_not_split", knownvalue.TupleExact([]knownvalue.Check{})),
	}})
}
