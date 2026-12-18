// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package spbm_test

import (
	"bytes"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	acctest "terraform-provider-fe/internal/acceptance_tests"
	fakedevice "terraform-provider-fe/internal/acceptance_tests/fake_device"
)

// The vIST settings of fe_isis_global_settings, against the simulated device.

const (
	vistAddress = "fe_isis_global_settings.home"
	peerPath    = "/v0/configuration/mlag/peers/Default"
	homePath    = "/v0/configuration/spbm/isis/areas/HOME"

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
	// vistSettings is a vIST on a switch with an automatically assigned
	// system ID.
	vistSettings = `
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
	noVistSettings = `
resource "fe_isis_global_settings" "home" {
  area_type    = "HOME"
  vist_vlan_id = 0
}
`
	noPeer    = "0.0.0.0 0 0000.0000.0000 00:00:00:00:00:00 00:00:00:00:00:00"
	firstPeer = "192.0.2.2 4000 0011.2233.4455 00:00:00:00:00:00 " + fakedevice.VirtualBmac
)

func replace(t *testing.T, text string, replacements ...string) string {
	t.Helper()
	for i := 0; i < len(replacements); i += 2 {
		if !strings.Contains(text, replacements[i]) {
			t.Fatalf("the configuration does not contain %q", replacements[i])
		}
		text = strings.ReplaceAll(text, replacements[i], replacements[i+1])
	}
	return text
}

// vistConfig returns the VLAN and the vIST, with replacements.
func vistConfig(t *testing.T, device *fakedevice.Device, replacements ...string) string {
	t.Helper()
	return acctest.ProviderConfig(device) + replace(t, vistVLAN+vistSettings, replacements...)
}

// noVistConfig returns the VLAN, with replacements, and no vIST.
func noVistConfig(t *testing.T, device *fakedevice.Device, replacements ...string) string {
	t.Helper()
	return acctest.ProviderConfig(device) + replace(t, vistVLAN, replacements...) + noVistSettings
}

// checkPeer checks the vIST, and that IS-IS is enabled again.
func checkPeer(device *fakedevice.Device, want string) func() error {
	return func() error {
		peer := device.MlagPeer()
		ip, _ := peer["peerIpAddress"].(map[string]any)
		got := fmt.Sprintf("%v %v %v %v %v", ip["address"], peer["vistVlanId"], peer["peerSysId"], peer["lacpSmltSysId"], peer["virtualBmac"])
		if got != want {
			return fmt.Errorf("the peer is %s, want %s", got, want)
		}
		if device.IsisState("HOME") != "ON" || device.IsisState("REMOTE") != "OFF" {
			return fmt.Errorf("IS-IS is %s (HOME) and %s (REMOTE), want ON and OFF", device.IsisState("HOME"), device.IsisState("REMOTE"))
		}
		return nil
	}
}

// vistTest runs the steps, and then removes the vIST: destroy leaves it, and
// the switch does not delete its VLAN.
func vistTest(t *testing.T, device *fakedevice.Device, steps ...resource.TestStep) {
	t.Helper()
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy:             func(*terraform.State) error { return checkPeer(device, noPeer)() },
		Steps:                    append(steps, resource.TestStep{Config: noVistConfig(t, device), Check: acctest.CheckDevice(checkPeer(device, noPeer))}),
	})
}

func vistAction(want plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(vistAddress, want)}}
}

// isisInterruptions returns how often IS-IS was disabled in the HOME area.
func isisInterruptions(device *fakedevice.Device) int {
	count := 0
	for _, request := range device.Requests() {
		if request.Method == http.MethodPatch && request.Path == homePath && bytes.Contains(request.Body, []byte(`"sysAdminState":"OFF"`)) {
			count++
		}
	}
	return count
}

func checkInterruptions(device *fakedevice.Device, want int) resource.TestCheckFunc {
	return acctest.CheckDevice(func() error {
		if got := isisInterruptions(device); got != want {
			return fmt.Errorf("IS-IS was disabled %d times, want %d", got, want)
		}
		return nil
	})
}

func TestAccIsisVistLifecycle(t *testing.T) {
	device := fakedevice.New(t)
	lacp := []string{"fe_vlan.vist.id\n", "fe_vlan.vist.id\n  lacp_smlt_sys_id = \"02:00:00:00:00:01\"\n"}
	withLacp := strings.Replace(firstPeer, "00:00:00:00:00:00", "02:00:00:00:00:01", 1)
	otherVLAN := []string{"= 4000", "= 4001", "15994000", "15994001"}
	otherSubnet := []string{"15994000", "15994002", `"192.0.2.1"`, `"198.51.100.1"`}
	removed := func(replacements ...string) resource.TestStep {
		return resource.TestStep{
			Config: noVistConfig(t, device, replacements...), ConfigPlanChecks: vistAction(plancheck.ResourceActionUpdate),
			Check: resource.ComposeAggregateTestCheckFunc(
				acctest.CheckDevice(checkPeer(device, noPeer)),
				resource.TestCheckResourceAttr(vistAddress, "vist_vlan_id", "0"), resource.TestCheckResourceAttr(vistAddress, "peer_ip_address.address", "0.0.0.0"),
				resource.TestCheckResourceAttr(vistAddress, "peer_sys_id", "0000.0000.0000"), resource.TestCheckResourceAttr(vistAddress, "virtual_bmac", "00:00:00:00:00:00"),
				resource.TestCheckResourceAttr(vistAddress, "lacp_smlt_sys_id", "00:00:00:00:00:00"),
			),
		}
	}
	vistTest(t, device,
		// VLAN and vIST in one apply, with one interruption of IS-IS.
		resource.TestStep{
			PreConfig: device.ResetRequests, Config: vistConfig(t, device),
			Check: resource.ComposeAggregateTestCheckFunc(
				acctest.CheckDevice(checkPeer(device, firstPeer)), checkInterruptions(device, 1),
				resource.TestCheckResourceAttr(vistAddress, "virtual_bmac", fakedevice.VirtualBmac), resource.TestCheckResourceAttr(vistAddress, "lacp_smlt_sys_id", "00:00:00:00:00:00"),
				resource.TestCheckResourceAttr(vistAddress, "sys_admin_state", "ON"),
			),
		},
		resource.TestStep{ResourceName: vistAddress, ImportState: true, ImportStateId: "HOME", ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "area_type"},
		resource.TestStep{ResourceName: vistAddress, ImportState: true, ImportStateId: "Default", ExpectError: regexp.MustCompile(`Use HOME or REMOTE`)},
		resource.TestStep{ // does not need IS-IS disabled
			PreConfig: device.ResetRequests,
			Config:    vistConfig(t, device, lacp...), ConfigPlanChecks: vistAction(plancheck.ResourceActionUpdate),
			Check: resource.ComposeAggregateTestCheckFunc(acctest.CheckDevice(checkPeer(device, withLacp)), acctest.CheckRequestCount(device, http.MethodPatch, homePath, 0)),
		},
		resource.TestStep{ // left out: keeps its value
			Config: vistConfig(t, device, "0011.2233.4455", "0011.2233.4466"), ConfigPlanChecks: vistAction(plancheck.ResourceActionUpdate),
			Check: acctest.CheckDevice(checkPeer(device, strings.Replace(withLacp, "4455", "4466", 1))),
		},
		resource.TestStep{ // drift
			PreConfig: func() { device.PatchMlagPeer(map[string]any{"peerSysId": "0000.0000.0001"}) },
			Config:    vistConfig(t, device), ConfigPlanChecks: vistAction(plancheck.ResourceActionUpdate), Check: acctest.CheckDevice(checkPeer(device, withLacp)),
		},
		// The switch does not change the I-SID of the VLAN of a vIST, so the
		// vIST is removed first, in an apply of its own.
		resource.TestStep{Config: vistConfig(t, device, otherVLAN...), ExpectError: regexp.MustCompile(`Cannot change\s+i-sid\s+on\s+virtual\s+IST\s+VLAN`)},
		removed(),
		resource.TestStep{
			Config: vistConfig(t, device, otherVLAN...), ConfigPlanChecks: vistAction(plancheck.ResourceActionUpdate),
			Check: acctest.CheckDevice(checkPeer(device, strings.Replace(firstPeer, "4000", "4001", 1))),
		},
		removed(otherVLAN...),
		resource.TestStep{
			Config: vistConfig(t, device, append(otherSubnet, `"192.0.2.2"`, `"198.51.100.2"`)...),
			Check:  acctest.CheckDevice(checkPeer(device, strings.Replace(firstPeer, "192.0.2.2", "198.51.100.2", 1))),
		},
		removed(otherSubnet...),
		resource.TestStep{Config: vistConfig(t, device), Check: acctest.CheckDevice(checkPeer(device, firstPeer))},
		resource.TestStep{Config: vistConfig(t, device), PlanOnly: true},
		resource.TestStep{ // removed on the switch
			PreConfig: func() { device.PatchMlagPeer(fakedevice.MlagPeerDefaults()) },
			Config:    vistConfig(t, device), ConfigPlanChecks: vistAction(plancheck.ResourceActionUpdate), Check: acctest.CheckDevice(checkPeer(device, firstPeer)),
		},
	)
}

func TestAccIsisVistErrors(t *testing.T) {
	device := fakedevice.New(t)
	fails := func(expected string, replacements ...string) resource.TestStep {
		return resource.TestStep{PlanOnly: true, Config: vistConfig(t, device, replacements...), ExpectError: regexp.MustCompile(expected)}
	}
	peerIP := `= "192.0.2.2"`
	vlan := "  vist_vlan_id = fe_vlan.vist.id\n"
	isisOn := func() {
		if state := device.IsisState("HOME"); state != "ON" {
			t.Errorf("IS-IS is %s after the failed apply", state)
		}
	}
	// untouched checks that the refused apply before sent no change at all.
	untouched := func() {
		for _, request := range device.Requests() {
			if request.Method != http.MethodGet && !strings.HasPrefix(request.Path, "/v0/configuration/vlan") && !strings.HasPrefix(request.Path, "/v0/configuration/vrf") &&
				!strings.HasPrefix(request.Path, "/v0/configuration/spbm/l2") && !strings.HasPrefix(request.Path, "/v0/operation/auth") {
				t.Errorf("the refused apply sent %s %s %s", request.Method, request.Path, request.Body)
			}
		}
		isisOn()
	}
	vistTest(t, device,
		fails(`Invalid peer IP address`, peerIP, `= "192.0.2.2/30"`),
		fails(`Invalid peer IP address`, peerIP, `= "0.0.0.0"`),
		fails(`Invalid ISIS system ID`, "0011.2233.4455", "0011.2233.44"),
		fails(`Use IPv4 or IPv6`, "ip_address_type = \"IPv4\"\n", "ip_address_type = \"IPv5\"\n"),
		fails(`matching ip_address_type`, "ip_address_type = \"IPv4\"\n", "ip_address_type = \"IPv6\"\n"),
		fails(`must be a MAC address`, vlan, vlan+"  lacp_smlt_sys_id = \"02:00:00:00:00:0g\"\n"),
		fails(`Missing vIST VLAN`, vlan, ""),
		// No vIST: no other vIST settings.
		fails(`vist_vlan_id = 0 removes the vIST: leave peer_sys_id out`, "fe_vlan.vist.id\n", "0\n", "192.0.2.2", "0.0.0.0"),
		fails(`vist_vlan_id = 0 removes the vIST: leave peer_ip_address\s+out`, "fe_vlan.vist.id\n", "0\n", "0011.2233.4455", "0000.0000.0000"),
		fails(`vist_vlan_id = 0 removes the vIST: leave virtual_bmac out`, "fe_vlan.vist.id\n", "0\n  virtual_bmac = \"02:00:00:00:00:01\"\n", "192.0.2.2", "0.0.0.0", "0011.2233.4455", "0000.0000.0000"),
		// A peer outside the subnet of the VLAN: found before IS-IS is disabled.
		resource.TestStep{PreConfig: device.ResetRequests, Config: vistConfig(t, device, peerIP, `= "198.51.100.2"`), ExpectError: regexp.MustCompile(`must be in the same\s+subnet`)},
		// Refused by the switch.
		resource.TestStep{PreConfig: untouched, Config: vistConfig(t, device, "0011.2233.4455", fakedevice.SysID), ExpectError: regexp.MustCompile(`cannot be the same as IST peer`)},
		resource.TestStep{PreConfig: isisOn, Config: vistConfig(t, device), Check: acctest.CheckDevice(checkPeer(device, firstPeer))},
		// A failed change restores the old vIST.
		resource.TestStep{Config: vistConfig(t, device, "0011.2233.4455", fakedevice.SysID), ExpectError: regexp.MustCompile(`previous vIST was restored`)},
		resource.TestStep{PreConfig: isisOn, Config: vistConfig(t, device), PlanOnly: true},
		// Also on a working vIST, a wrong address does not interrupt IS-IS.
		resource.TestStep{PreConfig: device.ResetRequests, Config: vistConfig(t, device, peerIP, `= "192.0.2.1"`), ExpectError: regexp.MustCompile(`Peer IP and local IP cannot be the same`)},
		resource.TestStep{PreConfig: untouched, Config: vistConfig(t, device), PlanOnly: true},
		// Disabling IS-IS fails: nothing changes.
		resource.TestStep{
			PreConfig: func() { device.FailNext(http.MethodPatch, homePath, http.StatusUnprocessableEntity, 1) },
			Config:    vistConfig(t, device, "0011.2233.4455", "0011.2233.4466"), ExpectError: regexp.MustCompile(`disable IS-IS`),
		},
		resource.TestStep{PreConfig: isisOn, Config: vistConfig(t, device), PlanOnly: true},
		resource.TestStep{Config: vistConfig(t, device), Check: acctest.CheckDevice(checkPeer(device, firstPeer))},
		// The empty values with a VLAN of 0 are the same as leaving them out.
		resource.TestStep{
			Config: vistConfig(t, device, "fe_vlan.vist.id\n", "0\n  virtual_bmac = \"00:00:00:00:00:00\"\n  lacp_smlt_sys_id = \"00:00:00:00:00:00\"\n", "192.0.2.2", "0.0.0.0", "0011.2233.4455", "0000.0000.0000"),
			Check:  acctest.CheckDevice(checkPeer(device, noPeer)),
		},
		resource.TestStep{Config: noVistConfig(t, device), PlanOnly: true},
	)
}

// TestAccIsisVistIsisStaysDisabled checks the message when IS-IS cannot be
// enabled again, also not with the previous settings.
func TestAccIsisVistIsisStaysDisabled(t *testing.T) {
	device := fakedevice.New(t)
	vistTest(t, device,
		resource.TestStep{
			PreConfig: func() { device.FailAfter(http.MethodPatch, homePath, http.StatusUnprocessableEntity, 1, 2) },
			Config:    vistConfig(t, device), ExpectError: regexp.MustCompile(`IS-IS IS STILL DISABLED in the HOME area`),
		},
		resource.TestStep{
			PreConfig: func() {
				if got := device.MlagPeer()["vistVlanId"]; got != int64(0) || device.IsisState("HOME") != "OFF" {
					t.Errorf("vIST VLAN %v and IS-IS %s, want the vIST removed again and IS-IS off", got, device.IsisState("HOME"))
				}
				device.SetIsisState("HOME", "ON")
			},
			Config: vistConfig(t, device), Check: acctest.CheckDevice(checkPeer(device, firstPeer)),
		},
	)
}

// TestAccIsisVistManualSysID covers switches with a configured system ID.
func TestAccIsisVistManualSysID(t *testing.T) {
	device := fakedevice.New(t)
	device.SetManualSysID()
	bmac := func(value string) []string {
		return []string{"fe_vlan.vist.id\n", "fe_vlan.vist.id\n  virtual_bmac = \"" + value + "\"\n"}
	}
	own := strings.Replace(firstPeer, fakedevice.VirtualBmac, "02:00:00:00:00:01", 1)
	second := strings.Replace(own, "00:01", "00:02", 1)
	otherPeer := []string{"0011.2233.4455", "0011.2233.4466"}
	vistTest(t, device,
		resource.TestStep{PlanOnly: true, Config: vistConfig(t, device, bmac("03:00:00:00:00:01")...), ExpectError: regexp.MustCompile(`must not be a multicast address`)},
		// The switch does not start IS-IS without the address: nothing is left behind.
		resource.TestStep{Config: vistConfig(t, device), ExpectError: regexp.MustCompile(`(?s)virtual-bmac\s+must be set to non-zero.*previous settings were restored`)},
		resource.TestStep{
			PreConfig: func() {
				if err := checkPeer(device, noPeer)(); err != nil {
					t.Error(err)
				}
			},
			Config: vistConfig(t, device, bmac("02:00:00:00:00:01")...), Check: acctest.CheckDevice(checkPeer(device, own)),
		},
		resource.TestStep{
			Config: vistConfig(t, device, bmac("02:00:00:00:00:02")...), ConfigPlanChecks: vistAction(plancheck.ResourceActionUpdate),
			Check: acctest.CheckDevice(checkPeer(device, second)),
		},
		// Left out, the address is not managed: the vIST keeps it.
		resource.TestStep{
			Config: vistConfig(t, device, otherPeer...), ConfigPlanChecks: vistAction(plancheck.ResourceActionUpdate),
			Check: acctest.CheckDevice(checkPeer(device, strings.Replace(second, "4455", "4466", 1))),
		},
		// Removing the address from a working vIST is refused and undone.
		resource.TestStep{Config: vistConfig(t, device, append(bmac("00:00:00:00:00:00"), otherPeer...)...), ExpectError: regexp.MustCompile(`previous settings were restored`)},
		resource.TestStep{
			PreConfig: func() {
				if err := checkPeer(device, strings.Replace(second, "4455", "4466", 1))(); err != nil {
					t.Error(err)
				}
			},
			Config: vistConfig(t, device, append(bmac("02:00:00:00:00:02"), otherPeer...)...), PlanOnly: true,
		},
	)
}

// TestAccIsisVistReplacedVirtualBmac covers switches with an automatically
// assigned system ID, which replace a configured address.
func TestAccIsisVistReplacedVirtualBmac(t *testing.T) {
	device := fakedevice.New(t)
	vistTest(t, device,
		resource.TestStep{
			Config:      vistConfig(t, device, "fe_vlan.vist.id\n", "fe_vlan.vist.id\n  virtual_bmac = \"02:00:00:00:00:01\"\n"),
			ExpectError: regexp.MustCompile(`The switch replaced 02:00:00:00:00:01 with`),
		},
		resource.TestStep{Config: vistConfig(t, device), Check: acctest.CheckDevice(checkPeer(device, firstPeer))},
	)
}

// TestAccIsisVistExists covers a switch that already has a vIST: create
// adopts it, and changes what the configuration has differently. Destroy
// leaves it.
func TestAccIsisVistExists(t *testing.T) {
	device := fakedevice.New(t)
	device.PatchMlagPeer(map[string]any{"vistVlanId": int64(3999), "lacpSmltSysId": "02:00:00:00:00:09"})
	kept := strings.Replace(firstPeer, "00:00:00:00:00:00", "02:00:00:00:00:09", 1)
	unchanged := resource.ComposeAggregateTestCheckFunc(
		acctest.CheckDevice(checkPeer(device, kept)), checkInterruptions(device, 0), acctest.CheckRequestCount(device, http.MethodPatch, homePath, 0), acctest.CheckRequestCount(device, http.MethodPatch, peerPath, 0),
	)
	vistTest(t, device,
		resource.TestStep{Config: vistConfig(t, device), ConfigPlanChecks: vistAction(plancheck.ResourceActionCreate), Check: acctest.CheckDevice(checkPeer(device, kept))},
		// Removed from the configuration: nothing is sent, the vIST stays.
		resource.TestStep{PreConfig: device.ResetRequests, Config: acctest.ProviderConfig(device) + vistVLAN, Check: unchanged},
		// Created again: the switch has these settings already.
		resource.TestStep{
			PreConfig: device.ResetRequests, Config: vistConfig(t, device), ConfigPlanChecks: vistAction(plancheck.ResourceActionCreate),
			Check: resource.ComposeAggregateTestCheckFunc(unchanged, resource.TestCheckResourceAttr(vistAddress, "lacp_smlt_sys_id", "02:00:00:00:00:09")),
		},
	)
}

// TestAccIsisWithoutVist checks that IS-IS can be enabled on a switch that
// has no vIST.
func TestAccIsisWithoutVist(t *testing.T) {
	device := fakedevice.New(t)
	device.SetIsisState("HOME", "OFF")
	config := acctest.ProviderConfig(device) + "resource \"fe_isis_global_settings\" \"home\" {\n  area_type       = \"HOME\"\n  sys_admin_state = \"ON\"\n}\n"
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy:             func(*terraform.State) error { return checkPeer(device, noPeer)() },
		Steps: []resource.TestStep{
			{
				PreConfig: device.ResetRequests, Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					acctest.CheckDevice(checkPeer(device, noPeer)), acctest.CheckRequestCount(device, http.MethodPatch, peerPath, 0), acctest.CheckRequestCount(device, http.MethodPatch, homePath, 1),
					resource.TestCheckResourceAttr(vistAddress, "sys_admin_state", "ON"), resource.TestCheckResourceAttr(vistAddress, "vist_vlan_id", "0"),
					resource.TestCheckResourceAttr(vistAddress, "peer_sys_id", "0000.0000.0000"), resource.TestCheckResourceAttr(vistAddress, "peer_ip_address.address", "0.0.0.0"),
				),
			},
			{Config: config, PlanOnly: true},
		},
	})
}

// TestAccIsisVistAndSysID changes the system ID and the vIST in one apply:
// IS-IS is disabled once for both.
func TestAccIsisVistAndSysID(t *testing.T) {
	device := fakedevice.New(t)
	sysID := func(id string) []string {
		return []string{"area_type = \"HOME\"\n", "area_type = \"HOME\"\n  sys_id    = \"" + id + "\"\n"}
	}
	bmac := []string{"fe_vlan.vist.id\n", "fe_vlan.vist.id\n  virtual_bmac = \"02:00:00:00:00:01\"\n"}
	own := strings.Replace(firstPeer, fakedevice.VirtualBmac, "02:00:00:00:00:01", 1)
	checkSysID := func(want string) resource.TestCheckFunc {
		return acctest.CheckDevice(func() error {
			if got := device.IsisSysID(); got != want {
				return fmt.Errorf("the system ID is %s, want %s", got, want)
			}
			return nil
		})
	}
	vistTest(t, device,
		// A switch with a configured system ID does not start IS-IS with a
		// vIST that has no virtual BMAC: both changes are taken back.
		resource.TestStep{
			Config:      vistConfig(t, device, sysID("0200.0011.0000")...),
			ExpectError: regexp.MustCompile(`(?s)virtual-bmac\s+must be set to non-zero.*previous settings were restored`),
		},
		resource.TestStep{
			PreConfig: func() {
				if err := checkPeer(device, noPeer)(); err != nil || device.IsisSysID() != fakedevice.SysID {
					t.Errorf("after the refused apply: %v, system ID %s", err, device.IsisSysID())
				}
				device.ResetRequests()
			},
			Config: vistConfig(t, device, append(sysID("0200.0011.0000"), bmac...)...),
			Check: resource.ComposeAggregateTestCheckFunc(
				acctest.CheckDevice(checkPeer(device, own)), checkSysID("0200.0011.0000"), checkInterruptions(device, 1),
				resource.TestCheckResourceAttr(vistAddress, "sys_id", "0200.0011.0000"), resource.TestCheckResourceAttr(vistAddress, "virtual_bmac", "02:00:00:00:00:01"),
			),
		},
		resource.TestStep{
			PreConfig: device.ResetRequests,
			Config:    vistConfig(t, device, append(sysID("0200.0011.0001"), append(bmac, "0011.2233.4455", "0011.2233.4466")...)...), ConfigPlanChecks: vistAction(plancheck.ResourceActionUpdate),
			Check: resource.ComposeAggregateTestCheckFunc(
				acctest.CheckDevice(checkPeer(device, strings.Replace(own, "4455", "4466", 1))), checkSysID("0200.0011.0001"), checkInterruptions(device, 1),
			),
		},
		// The switch refuses the vIST: the system ID is not changed either.
		resource.TestStep{
			Config:      vistConfig(t, device, append(sysID("0200.0011.0002"), append(bmac, "0011.2233.4455", "0200.0011.0001")...)...),
			ExpectError: regexp.MustCompile(`previous vIST was restored`),
		},
		resource.TestStep{
			Config: vistConfig(t, device, append(sysID("0200.0011.0001"), append(bmac, "0011.2233.4455", "0011.2233.4466")...)...), PlanOnly: true,
		},
	)
}

// TestAccIsisVistExample applies the example of the documentation: a switch
// with a configured system ID, a vIST and two areas.
func TestAccIsisVistExample(t *testing.T) {
	device := fakedevice.New(t)
	example := acctest.Example(t, "resources/fe_isis_global_settings/resource.tf")
	settings := example[strings.Index(example, "  vist_vlan_id = fe_vlan.vist.id"):strings.Index(example, "  # To remove the vIST")]
	want := "192.0.2.2 4000 0011.2233.4466 00:00:00:00:00:00 02:11:22:33:44:01"
	check := func(want string) resource.TestCheckFunc {
		return acctest.CheckDevice(func() error {
			peer := device.MlagPeer()
			ip, _ := peer["peerIpAddress"].(map[string]any)
			got := fmt.Sprintf("%v %v %v %v %v", ip["address"], peer["vistVlanId"], peer["peerSysId"], peer["lacpSmltSysId"], peer["virtualBmac"])
			if got != want || device.IsisState("HOME") != "ON" || device.IsisState("REMOTE") != "ON" || device.IsisSysID() != "0011.2233.4455" {
				return fmt.Errorf("the peer is %s, want %s; IS-IS is %s and %s, system ID %s", got, want, device.IsisState("HOME"), device.IsisState("REMOTE"), device.IsisSysID())
			}
			return nil
		})
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{PreConfig: device.ResetRequests, Config: acctest.ProviderConfig(device) + example, Check: resource.ComposeAggregateTestCheckFunc(check(want), checkInterruptions(device, 1))},
			{Config: acctest.ProviderConfig(device) + example, PlanOnly: true},
			// The settings of the switch, not of the area, are those of the time
			// when the REMOTE resource was written, until the next refresh: that
			// may be before the HOME resource changed them.
			{
				ResourceName: "fe_isis_global_settings.remote", ImportState: true, ImportStateId: "REMOTE", ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "area_type",
				ImportStateVerifyIgnore: []string{"sys_id", "peer_ip_address", "peer_sys_id", "vist_vlan_id", "virtual_bmac", "lacp_smlt_sys_id"},
			},
			// As the example says: the vIST is removed before its VLAN.
			{Config: acctest.ProviderConfig(device) + replace(t, example, settings, "  vist_vlan_id = 0\n\n"), Check: check(noPeer)},
		},
	})
}

// TestAccIsisVistBothAreas changes the resources of both areas of a switch in
// one apply, without depends_on, while IS-IS is enabled in both: the one that
// disables IS-IS for the vIST and the other one do not interfere.
func TestAccIsisVistBothAreas(t *testing.T) {
	device := fakedevice.New(t)
	device.SetIsisState("REMOTE", "ON")
	remote := func(address string) string {
		return "\nresource \"fe_isis_global_settings\" \"remote\" {\n  area_type           = \"REMOTE\"\n  sys_admin_state     = \"ON\"\n  manual_area_address = \"" + address + "\"\n}\n"
	}
	on := []string{"area_type = \"HOME\"\n", "area_type       = \"HOME\"\n  sys_admin_state = \"ON\"\n"}
	check := func(want string) resource.TestCheckFunc {
		return resource.ComposeAggregateTestCheckFunc(
			acctest.CheckDevice(func() error {
				peer := device.MlagPeer()
				if got := fmt.Sprintf("%v %v", peer["vistVlanId"], peer["peerSysId"]); got != want || device.IsisState("HOME") != "ON" || device.IsisState("REMOTE") != "ON" {
					return fmt.Errorf("the peer is %s, want %s; IS-IS is %s and %s", got, want, device.IsisState("HOME"), device.IsisState("REMOTE"))
				}
				return nil
			}),
			resource.TestCheckResourceAttr(vistAddress, "sys_admin_state", "ON"), resource.TestCheckResourceAttr("fe_isis_global_settings.remote", "sys_admin_state", "ON"),
		)
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: vistConfig(t, device, on...) + remote("49.0002"), Check: check("4000 0011.2233.4455")},
			{Config: vistConfig(t, device, append(on, "0011.2233.4455", "0011.2233.4466")...) + remote("49.0003"), Check: check("4000 0011.2233.4466")},
			{Config: vistConfig(t, device, on...) + remote("49.0004"), Check: check("4000 0011.2233.4455")},
			{Config: vistConfig(t, device, on...) + remote("49.0004"), PlanOnly: true},
			{Config: noVistConfig(t, device) + remote("49.0005"), Check: check("0 0000.0000.0000")},
		},
	})
}

// TestAccIsisVistUnmanaged covers a switch with a vIST and a configuration
// without vIST settings: nothing is sent for the peer or for IS-IS.
func TestAccIsisVistUnmanaged(t *testing.T) {
	device := fakedevice.New(t)
	device.PatchMlagPeer(map[string]any{"vistVlanId": int64(3999), "peerSysId": "0011.2233.4455", "virtualBmac": fakedevice.VirtualBmac, "peerIpAddress": map[string]any{"ipAddressType": "IPv4", "address": "192.0.2.2"}})
	config := acctest.ProviderConfig(device) + "resource \"fe_isis_global_settings\" \"home\" {\n  area_type = \"HOME\"\n}\n"
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				PreConfig: device.ResetRequests, Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					acctest.CheckRequestCount(device, http.MethodPatch, peerPath, 0), acctest.CheckRequestCount(device, http.MethodPatch, homePath, 0),
					resource.TestCheckResourceAttr(vistAddress, "vist_vlan_id", "3999"), resource.TestCheckResourceAttr(vistAddress, "peer_sys_id", "0011.2233.4455"),
					resource.TestCheckResourceAttr(vistAddress, "virtual_bmac", fakedevice.VirtualBmac),
				),
			},
			{Config: config, PlanOnly: true},
		},
	})
}

// TestAccIsisVistUpperCase covers system IDs and MAC addresses in upper case:
// the switch has them in lower case, and the plan is empty afterwards.
func TestAccIsisVistUpperCase(t *testing.T) {
	device := fakedevice.New(t)
	upper := []string{"0011.2233.4455", "0011.2233.AABB", "fe_vlan.vist.id\n", "fe_vlan.vist.id\n  lacp_smlt_sys_id = \"02:AA:BB:CC:DD:01\"\n"}
	want := "192.0.2.2 4000 0011.2233.aabb 02:aa:bb:cc:dd:01 " + fakedevice.VirtualBmac
	vistTest(t, device,
		resource.TestStep{
			Config: vistConfig(t, device, upper...),
			Check: resource.ComposeAggregateTestCheckFunc(
				acctest.CheckDevice(checkPeer(device, want)),
				resource.TestCheckResourceAttr(vistAddress, "peer_sys_id", "0011.2233.AABB"), resource.TestCheckResourceAttr(vistAddress, "lacp_smlt_sys_id", "02:AA:BB:CC:DD:01"),
			),
		},
		resource.TestStep{Config: vistConfig(t, device, upper...), PlanOnly: true},
		resource.TestStep{ResourceName: vistAddress, ImportState: true, ImportStateId: "HOME", ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "area_type", ImportStateVerifyIgnore: []string{"peer_sys_id", "lacp_smlt_sys_id"}},
		// Lower case is the same value: nothing is sent.
		resource.TestStep{
			PreConfig: device.ResetRequests, Config: vistConfig(t, device, "0011.2233.4455", "0011.2233.aabb", "fe_vlan.vist.id\n", "fe_vlan.vist.id\n  lacp_smlt_sys_id = \"02:aa:bb:cc:dd:01\"\n"),
			Check: resource.ComposeAggregateTestCheckFunc(acctest.CheckDevice(checkPeer(device, want)), acctest.CheckRequestCount(device, http.MethodPatch, peerPath, 0), checkInterruptions(device, 0)),
		},
	)
}
