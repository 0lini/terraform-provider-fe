// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package autosense_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/config"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	acctest "terraform-provider-fe/internal/acceptance_tests"
	fakedevice "terraform-provider-fe/internal/acceptance_tests/fake_device"
)

// checkSetting compares one global auto-sense setting on the simulated
// device; path names nested API fields, e.g. "fabricAttach", "msgAuthEnabled".
func checkSetting(device *fakedevice.Device, want any, path ...string) resource.TestCheckFunc {
	return acctest.CheckDevice(func() error {
		var got any = device.Autosense()
		for _, name := range path {
			object, ok := got.(map[string]any)
			if !ok {
				return fmt.Errorf("auto-sense setting %v is missing on the device", path)
			}
			got = object[name]
		}
		if !reflect.DeepEqual(got, want) {
			return fmt.Errorf("auto-sense setting %v on the device is %#v, want %#v", path, got, want)
		}
		return nil
	})
}

// checkAutosenseAfterDestroy checks the global settings after destroy: every
// setting is back at the device's factory value, except autoMltEnabled, which
// destroy sets to the OpenAPI default false although the factory value is true
// (decision 2026-10-29, Device_check_results.md F-10).
func checkAutosenseAfterDestroy(device *fakedevice.Device) error {
	want := fakedevice.AutosenseDefaults()
	want["autoMltEnabled"] = false
	return checkSubset(want, device.Autosense(), "")
}

func checkSubset(want, got map[string]any, prefix string) error {
	for name, wantValue := range want {
		gotValue := got[name]
		if wantObject, ok := wantValue.(map[string]any); ok {
			gotObject, ok := gotValue.(map[string]any)
			if !ok {
				return fmt.Errorf("auto-sense setting %s%s is %#v, want an object", prefix, name, gotValue)
			}
			if err := checkSubset(wantObject, gotObject, prefix+name+"."); err != nil {
				return err
			}
			continue
		}
		if !reflect.DeepEqual(gotValue, wantValue) {
			return fmt.Errorf("auto-sense setting %s%s is %#v after destroy, want %#v", prefix, name, gotValue, wantValue)
		}
	}
	return nil
}

// TestAccAutosenseResourceLifecycle covers create, update, drift and the
// destroy reset of the global settings, including nested objects that are
// only partly configured.
func TestAccAutosenseResourceLifecycle(t *testing.T) {
	device := fakedevice.New(t)
	device.AddISIDs(1000) // the onboarding I-SID must exist on the switch (F-18)
	config := func(body string) string {
		return acctest.ProviderConfig(device) + "resource \"fe_autosense\" \"test\" {\n" + body + "}\n"
	}
	first := config(`
  auto_mlt_enabled = true
  wait_interval    = 40
  fabric_attach = {
    msg_auth_enabled = false
    ovs = {
      status = "FORCE_AUTHORIZED"
    }
  }
  isis = {
    l1metric              = 100
    l1metric_auto_enabled = false
  }
`)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy:             func(*terraform.State) error { return checkAutosenseAfterDestroy(device) },
		Steps: []resource.TestStep{
			{
				Config: first,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_autosense.test", "auto_mlt_enabled", "true"),
					resource.TestCheckResourceAttr("fe_autosense.test", "wait_interval", "40"),
					resource.TestCheckResourceAttr("fe_autosense.test", "access_diffserv_enabled", "true"),
					// I-SIDs that are not configured are reported as 0, "not set".
					resource.TestCheckResourceAttr("fe_autosense.test", "data_isid", "0"),
					resource.TestCheckResourceAttr("fe_autosense.test", "fabric_attach.ovs.isid", "0"),
					resource.TestCheckResourceAttr("fe_autosense.test", "voice.isid", "0"),
					resource.TestCheckResourceAttr("fe_autosense.test", "fabric_attach.msg_auth_enabled", "false"),
					resource.TestCheckResourceAttr("fe_autosense.test", "fabric_attach.ovs.status", "FORCE_AUTHORIZED"),
					resource.TestCheckResourceAttr("fe_autosense.test", "fabric_attach.camera.dot1x_status", "AUTO"),
					checkSetting(device, true, "autoMltEnabled"),
					checkSetting(device, int64(40), "waitInterval"),
					checkSetting(device, false, "fabricAttach", "msgAuthEnabled"),
					checkSetting(device, "FORCE_AUTHORIZED", "fabricAttach", "ovs", "status"),
					resource.TestCheckResourceAttr("fe_autosense.test", "isis.l1metric", "100"),
					checkSetting(device, int64(100), "isis", "l1Metric"),
					checkSetting(device, false, "isis", "l1MetricAutoEnabled"),
				),
			},
			{
				Config: config(`
  auto_mlt_enabled      = false
  wait_interval         = 45
  dhcp_detection_enabled = false
  onboarding_isid       = 1000
  voice = {
    dot1x_lldp_auth_enabled = true
  }
  dot1x_multihost = {
    mac_max = 8
  }
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_autosense.test", plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_autosense.test", "wait_interval", "45"),
					resource.TestCheckResourceAttr("fe_autosense.test", "voice.dot1x_lldp_auth_enabled", "true"),
					checkSetting(device, false, "autoMltEnabled"),
					checkSetting(device, false, "dhcpDetectionEnabled"),
					checkSetting(device, true, "voice", "dot1xLldpAuthEnabled"),
					checkSetting(device, int64(1000), "onboardingIsid"),
					checkSetting(device, int64(8), "dot1xMultihost", "macMax"),
				),
			},
			{
				PreConfig: func() { device.PatchAutosense(map[string]any{"dhcpDetectionEnabled": true}) },
				Config: config(`
  auto_mlt_enabled      = false
  wait_interval         = 45
  dhcp_detection_enabled = false
  onboarding_isid       = 1000
  voice = {
    dot1x_lldp_auth_enabled = true
  }
  dot1x_multihost = {
    mac_max = 8
  }
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_autosense.test", plancheck.ResourceActionUpdate)},
				},
				Check: checkSetting(device, false, "dhcpDetectionEnabled"),
			},
		},
	})
}

// checkAutosensePatches compares the bodies of the global auto-sense PATCH
// requests sent since the last ResetRequests with want.
func checkAutosensePatches(device *fakedevice.Device, want ...map[string]any) resource.TestCheckFunc {
	return acctest.CheckDevice(func() error {
		var got []map[string]any
		for _, request := range device.Requests() {
			if request.Method != http.MethodPatch || request.Path != "/v0/configuration/autosense" {
				continue
			}
			var body map[string]any
			if err := json.Unmarshal(request.Body, &body); err != nil {
				return fmt.Errorf("decode PATCH body: %w", err)
			}
			got = append(got, body)
		}
		if len(got) != len(want) || (len(want) > 0 && !reflect.DeepEqual(got, want)) {
			return fmt.Errorf("auto-sense PATCH bodies were %v, want %v", got, want)
		}
		return nil
	})
}

// TestAccAutosenseResourceAdoptsExistingSettings checks that creating the
// singleton sends only the settings that differ from the device: none when
// everything already matches, and only the changed one otherwise.
func TestAccAutosenseResourceAdoptsExistingSettings(t *testing.T) {
	device := fakedevice.New(t)
	device.PatchAutosense(map[string]any{"waitInterval": int64(40)})
	config := func(body string) string {
		return acctest.ProviderConfig(device) + "resource \"fe_autosense\" \"test\" {\n" + body + "}\n"
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy:             func(*terraform.State) error { return checkAutosenseAfterDestroy(device) },
		Steps: []resource.TestStep{
			{
				// Every configured value is already on the device.
				PreConfig: device.ResetRequests,
				Config: config(`
  access_diffserv_enabled = true
  auto_mlt_enabled        = true
  wait_interval           = 40
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_autosense.test", "wait_interval", "40"),
					checkAutosensePatches(device),
				),
			},
		},
	})

	// The first destroy reset waitInterval to 35 and autoMltEnabled to false;
	// set waitInterval back so only autoMltEnabled differs.
	device.PatchAutosense(map[string]any{"waitInterval": int64(40)})
	device.ResetRequests()
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy:             func(*terraform.State) error { return checkAutosenseAfterDestroy(device) },
		Steps: []resource.TestStep{
			{
				// Only auto_mlt_enabled differs, so only it is sent.
				PreConfig: device.ResetRequests,
				Config: config(`
  auto_mlt_enabled = true
  wait_interval    = 40
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkSetting(device, true, "autoMltEnabled"),
					checkAutosensePatches(device, map[string]any{"autoMltEnabled": true}),
				),
			},
		},
	})
}

// TestAccAutosenseResourceRequiresOpenapi01121 checks auto_mlt_enabled and
// the Fabric Attach proxy fields on a device older than OpenAPI 0.1.12.1:
// setting auto_mlt_enabled is an error, they read as null, and destroy leaves
// them alone.
func TestAccAutosenseResourceRequiresOpenapi01121(t *testing.T) {
	device := fakedevice.New(t)
	// One version below 0.1.12.1, which auto MLT and the proxy fields need.
	device.SetApplicationVersion("0.1.12.0")
	config := func(body string) string {
		return acctest.ProviderConfig(device) + "resource \"fe_autosense\" \"test\" {\n" + body + "}\n"
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			want := fakedevice.AutosenseDefaults()
			if err := checkSubset(want, device.Autosense(), ""); err != nil {
				return err
			}
			return checkAutosensePatches(device, map[string]any{"waitInterval": float64(35)})(nil)
		},
		Steps: []resource.TestStep{
			{
				PreConfig: device.ResetRequests,
				Config: config(`
  auto_mlt_enabled = false
  wait_interval    = 40
`),
				ExpectError: regexp.MustCompile(`requires\s+OpenAPI\s+version\s+0\.1\.12\.1\s+or\s+later;\s+the\s+device\s+reports\s+"0\.1\.12\.0"`),
			},
			{
				PreConfig: device.ResetRequests,
				Config: config(`
  wait_interval = 40
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr("fe_autosense.test", "auto_mlt_enabled"),
					resource.TestCheckNoResourceAttr("fe_autosense.test", "fabric_attach.proxy.auth_force_enabled"),
					resource.TestCheckNoResourceAttr("fe_autosense.test", "fabric_attach.proxy.ring_mgmt_cvid"),
					resource.TestCheckNoResourceAttr("fe_autosense.test", "fabric_attach.proxy.ring_mgmt_isid"),
					checkSetting(device, true, "autoMltEnabled"),
					checkAutosensePatches(device, map[string]any{"waitInterval": float64(40)}),
				),
			},
			{
				// Destroy resets wait_interval and does not send auto MLT.
				PreConfig: device.ResetRequests,
				Config:    acctest.ProviderConfig(device),
			},
		},
	})
}

// checkKeyHashed checks a key is stored hashed on the simulated device, as the
// switch stores it, and not as the clear text that was configured.
func checkKeyHashed(device *fakedevice.Device, clearText string, path ...string) resource.TestCheckFunc {
	return acctest.CheckDevice(func() error {
		var got any = device.Autosense()
		for _, name := range path {
			object, ok := got.(map[string]any)
			if !ok {
				return fmt.Errorf("key %v is missing on the device", path)
			}
			got = object[name]
		}
		key, _ := got.(map[string]any)
		if key["isEncrypted"] != true || key["value"] == clearText || key["value"] == "" {
			return fmt.Errorf("key %v on the device is not hashed: %#v", path, key)
		}
		return nil
	})
}

// TestAccAutosenseResourceKeys checks the authentication keys: the device
// returns them hashed, yet apply, refresh and re-plan show no change; a change
// to the hello-auth key ID sends the whole hello-auth object; an encrypted key
// is rejected at plan time.
func TestAccAutosenseResourceKeys(t *testing.T) {
	device := fakedevice.New(t)
	config := func(keyID int, encrypted bool) string {
		return acctest.ProviderConfig(device) + fmt.Sprintf(`
resource "fe_autosense" "test" {
  fabric_attach = {
    auth_key = {
      is_encrypted = false
      value        = "fa-test-key"
    }
  }
  isis = {
    hello_auth = {
      key = {
        is_encrypted = %t
        value        = "isis-test-key"
      }
      key_id = %d
      type   = "HMAC_MD5"
    }
  }
}
`, encrypted, keyID)
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config(1, true),
				// "cannot be set as encrypted" (OpenAPI).
				ExpectError: regexp.MustCompile(`Encrypted key not supported`),
			},
			{
				PreConfig: device.ResetRequests,
				Config:    config(1, false),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_autosense.test", "fabric_attach.auth_key.value", "fa-test-key"),
					resource.TestCheckResourceAttr("fe_autosense.test", "fabric_attach.auth_key.is_encrypted", "false"),
					resource.TestCheckResourceAttr("fe_autosense.test", "isis.hello_auth.key.value", "isis-test-key"),
					checkKeyHashed(device, "fa-test-key", "fabricAttach", "authKey"),
					checkKeyHashed(device, "isis-test-key", "isis", "helloAuth", "key"),
				),
			},
			{
				// Only key_id changes; the OpenAPI says it is set together
				// with the type and key, so the whole object is sent.
				PreConfig: device.ResetRequests,
				Config:    config(2, false),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_autosense.test", plancheck.ResourceActionUpdate)},
				},
				Check: checkAutosensePatches(device, map[string]any{"isis": map[string]any{"helloAuth": map[string]any{
					"key":   map[string]any{"isEncrypted": false, "value": "isis-test-key"},
					"keyId": float64(2),
					"type":  "HMAC_MD5",
				}}}),
			},
			{
				// Import reads the hashes, so the key values differ from the
				// configuration; everything else must match.
				ResourceName:      "fe_autosense.test",
				ImportState:       true,
				ImportStateId:     "global",
				ImportStateVerify: true,
				// The singleton has no id attribute; any attribute with
				// the same value in both states identifies it.
				ImportStateVerifyIdentifierAttribute: "wait_interval",
				ImportStateVerifyIgnore:              []string{"fabric_attach.auth_key.is_encrypted", "fabric_attach.auth_key.value", "isis.hello_auth.key.is_encrypted", "isis.hello_auth.key.value"},
			},
		},
	})
}

// TestAccAutosenseResourceImport checks importing the settings of a device
// that already has custom settings, then managing them without a change.
func TestAccAutosenseResourceImport(t *testing.T) {
	device := fakedevice.New(t)
	device.PatchAutosense(map[string]any{"waitInterval": int64(50), "isis": map[string]any{"l1Metric": int64(20), "l1MetricAutoEnabled": false}})
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: acctest.ProviderConfig(device) + `
import {
  to = fe_autosense.test
  id = "global"
}

resource "fe_autosense" "test" {
  wait_interval = 50
  isis = {
    l1metric = 20
		l1metric_auto_enabled = false
  }
}
`,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_autosense.test", plancheck.ResourceActionNoop)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_autosense.test", "wait_interval", "50"),
					resource.TestCheckResourceAttr("fe_autosense.test", "isis.l1metric", "20"),
					resource.TestCheckResourceAttr("fe_autosense.test", "access_diffserv_enabled", "true"),
				),
			},
		},
	})
}

// TestAccAutosensePortResourceLifecycle covers create, update, drift, import
// and the destroy reset of one port.
func TestAccAutosensePortResourceLifecycle(t *testing.T) {
	device := fakedevice.New(t)
	config := func(body string) string {
		return acctest.ProviderConfig(device) + "resource \"fe_autosense_port\" \"test\" {\n  port = \"1:5\"\n" + body + "}\n"
	}
	checkPort := func(want map[string]any) resource.TestCheckFunc {
		return acctest.CheckDevice(func() error {
			got, ok := device.AutosensePort("1:5")
			if !ok || !reflect.DeepEqual(got, want) {
				return fmt.Errorf("port 1:5 auto-sense settings on the device are %#v, want %#v", got, want)
			}
			return nil
		})
	}
	updated := config(`
  enable        = false
  wait_interval = 50
  nsi           = 100
`)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			return checkPort(map[string]any{"enable": true, "waitInterval": int64(35), "nsi": int64(0)})(nil)
		},
		Steps: []resource.TestStep{
			{
				Config: config(`
  enable        = false
  wait_interval = 40
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_autosense_port.test", "enable", "false"),
					resource.TestCheckResourceAttr("fe_autosense_port.test", "wait_interval", "40"),
					// nsi is not configured; the device reports 0, "no I-SID".
					resource.TestCheckResourceAttr("fe_autosense_port.test", "nsi", "0"),
					checkPort(map[string]any{"enable": false, "nsi": int64(0), "waitInterval": int64(40)}),
				),
			},
			{
				Config: updated,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_autosense_port.test", plancheck.ResourceActionUpdate)},
				},
				Check: checkPort(map[string]any{"enable": false, "waitInterval": int64(50), "nsi": int64(100)}),
			},
			{
				PreConfig: func() { device.PatchAutosensePort("1:5", map[string]any{"enable": true}) },
				Config:    updated,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_autosense_port.test", plancheck.ResourceActionUpdate)},
				},
				Check: checkPort(map[string]any{"enable": false, "waitInterval": int64(50), "nsi": int64(100)}),
			},
			{
				ResourceName:                         "fe_autosense_port.test",
				ImportState:                          true,
				ImportStateId:                        "1:5",
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "port",
			},
		},
	})
}

// TestAccAutosensePortResourceUnknownPort checks a port the device does not
// have is reported as an error.
func TestAccAutosensePortResourceUnknownPort(t *testing.T) {
	device := fakedevice.New(t)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: acctest.ProviderConfig(device) + `
resource "fe_autosense_port" "test" {
	port   = "9:99"
  enable = false
}
`,
				ExpectError: regexp.MustCompile(`HTTP 404\):\s+Not\s+Found`),
			},
		},
	})
}

// TestAccAutosensePortResourceRequiresPort checks a port without port is rejected
// at plan time instead of sending a request to .../autosense/port/.
func TestAccAutosensePortResourceRequiresPort(t *testing.T) {
	device := fakedevice.New(t)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: acctest.ProviderConfig(device) + `
resource "fe_autosense_port" "test" {
  enable = false
}
`,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`The argument "port" is required`),
			},
		},
	})
}

// TestAccAutosensePortResourcePortChangeReplaces checks that changing port plans
// a replace, so the old port is reset instead of left configured.
func TestAccAutosensePortResourcePortChangeReplaces(t *testing.T) {
	device := fakedevice.New(t)
	config := func(port string) string {
		return acctest.ProviderConfig(device) + fmt.Sprintf(`
resource "fe_autosense_port" "test" {
  port   = %q
  enable = false
}
`, port)
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config("1:6")},
			{
				Config: config("1:7"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_autosense_port.test", plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: acctest.CheckDevice(func() error {
					if settings, _ := device.AutosensePort("1:6"); settings["enable"] != true {
						return fmt.Errorf("port 1:6 was not reset: %#v", settings)
					}
					return nil
				}),
			},
		},
	})
}

// TestAccAutosenseExamples applies the auto-sense resource and data source
// examples to the simulated device, so the documented examples stay valid.
func TestAccAutosenseExamples(t *testing.T) {
	device := fakedevice.New(t)
	resources := acctest.Example(t, "resources/fe_autosense/resource.tf") +
		acctest.Example(t, "resources/fe_autosense_port/resource.tf")
	variables := config.Variables{"fabric_attach_auth_key": config.StringVariable("example-key")}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:          acctest.ProviderConfig(device) + resources,
				ConfigVariables: variables,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_autosense.this", "wait_interval", "35"),
					resource.TestCheckResourceAttr("fe_autosense_port.uplink", "enable", "false"),
				),
			},
			{
				// The data sources read the settings the resources applied.
				Config: acctest.ProviderConfig(device) + resources +
					acctest.Example(t, "data-sources/fe_autosense/data-source.tf") +
					acctest.Example(t, "data-sources/fe_autosense_port/data-source.tf") +
					acctest.Example(t, "data-sources/fe_autosense_ports/data-source.tf") +
					acctest.Example(t, "data-sources/fe_autosense_port_states/data-source.tf"),
				ConfigVariables: variables,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckOutput("autosense_wait_interval", "35"),
					resource.TestCheckOutput("uplink_autosense_enabled", "false"),
					resource.TestCheckResourceAttr("data.fe_autosense_ports.all", "autosense_ports.#", "48"),
					resource.TestCheckResourceAttr("data.fe_autosense_port_states.all", "autosense_port_states.#", "48"),
				),
			},
		},
	})
}

// TestAccAutosenseResourceOnFabricEngine932 repeats device check #21 on a
// simulated 9.3.2 switch (Device_check_results.md F-19, F-20): the switch
// returns an empty IS-IS hello key and a masked Fabric Attach key, isis and
// fabric_attach are configured without keys, and the L1 metric is taken off
// auto. The plan after the apply must be empty, and destroy must turn the
// metric back to auto without sending it (the switch refuses that).
func TestAccAutosenseResourceOnFabricEngine932(t *testing.T) {
	device := fakedevice.New(t)
	device.SetApplicationVersion("0.1.12.4")
	device.PatchAutosense(map[string]any{
		"fabricAttach": map[string]any{"authKey": map[string]any{"isEncrypted": false, "value": "****"}},
	})
	config := acctest.ProviderConfig(device) + `
resource "fe_autosense" "test" {
  wait_interval = 40
  fabric_attach = {
    msg_auth_enabled = false
  }
  isis = {
    l1metric              = 100
    l1metric_auto_enabled = false
  }
  dot1x_multihost = {
    mac_max = 8
  }
}
`
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			if err := checkSetting(device, int64(10), "isis", "l1Metric")(nil); err != nil {
				return err
			}
			return checkSetting(device, true, "isis", "l1MetricAutoEnabled")(nil)
		},
		Steps: []resource.TestStep{
			{
				// The test framework fails the step if the plan after the
				// apply is not empty.
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_autosense.test", "isis.l1metric", "100"),
					resource.TestCheckResourceAttr("fe_autosense.test", "isis.hello_auth.type", "NONE"),
					resource.TestCheckResourceAttr("fe_autosense.test", "fabric_attach.auth_key.value", "****"),
					checkSetting(device, false, "isis", "l1MetricAutoEnabled"),
				),
			},
			{
				// A refresh and a new plan show no change either.
				Config:   config,
				PlanOnly: true,
			},
		},
	})
}

// TestAccAutosenseResourceL1MetricOnAuto checks that an L1 metric together with
// l1metric_auto_enabled = true is refused at plan time: the device sets the
// metric while it is on auto and refuses another value.
func TestAccAutosenseResourceL1MetricOnAuto(t *testing.T) {
	device := fakedevice.New(t)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: acctest.ProviderConfig(device) + `
resource "fe_autosense" "test" {
  isis = {
    l1metric              = 100
    l1metric_auto_enabled = true
  }
}
`,
			ExpectError: regexp.MustCompile(`l1metric with l1metric_auto_enabled`),
		}},
	})
}

// TestAccAutosenseResourceL1MetricUnknown checks that an L1 metric unknown at
// validation is not refused with l1metric_auto_enabled = true: here it comes
// from another resource and turns out null, which is a valid configuration,
// and the device keeps its auto metric.
func TestAccAutosenseResourceL1MetricUnknown(t *testing.T) {
	device := fakedevice.New(t)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: acctest.ProviderConfig(device) + `
resource "terraform_data" "metric" {
  input = null
}

resource "fe_autosense" "test" {
  isis = {
    l1metric              = terraform_data.metric.output
    l1metric_auto_enabled = true
  }
}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("fe_autosense.test", "isis.l1metric", "10"), // set by the device on auto
				resource.TestCheckResourceAttr("fe_autosense.test", "isis.l1metric_auto_enabled", "true"),
			),
		}},
	})
}

// TestAccAutosenseResourceUpdatePlanShowsOnlyChanges checks that an update plan
// keeps the current values of the settings left out of the configuration
// instead of showing them all as "known after apply" (Device_check_results.md
// F-21), and that the L1 metric stays unknown while the configuration turns
// the metric's auto mode on, because the device then sets it (F-19).
func TestAccAutosenseResourceUpdatePlanShowsOnlyChanges(t *testing.T) {
	device := fakedevice.New(t)
	config := func(waitInterval int, isis string) string {
		return acctest.ProviderConfig(device) + fmt.Sprintf(`
resource "fe_autosense" "test" {
  wait_interval = %d
  fabric_attach = {
    msg_auth_enabled = false
  }
  isis = {
    %s
  }
}
`, waitInterval, isis)
	}
	known := func(path tfjsonpath.Path, value knownvalue.Check) plancheck.PlanCheck {
		return plancheck.ExpectKnownValue("fe_autosense.test", path, value)
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config(40, "l1metric = 100\n    l1metric_auto_enabled = false")},
			{
				// Only wait_interval changes: everything else keeps its value.
				Config: config(45, "l1metric = 100\n    l1metric_auto_enabled = false"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("fe_autosense.test", plancheck.ResourceActionUpdate),
					known(tfjsonpath.New("wait_interval"), knownvalue.Int64Exact(45)),
					known(tfjsonpath.New("onboarding_isid"), knownvalue.Int64Exact(15999999)),
					known(tfjsonpath.New("auto_mlt_enabled"), knownvalue.Bool(true)),
					known(tfjsonpath.New("voice").AtMapKey("cvid"), knownvalue.Int64Exact(0)),
					known(tfjsonpath.New("dot1x_multihost").AtMapKey("mac_max"), knownvalue.Int64Exact(4)),
					known(tfjsonpath.New("fabric_attach").AtMapKey("camera").AtMapKey("dot1x_status"), knownvalue.StringExact("AUTO")),
					known(tfjsonpath.New("isis").AtMapKey("hello_auth").AtMapKey("type"), knownvalue.StringExact("NONE")),
				}},
			},
			{
				// Turning auto on: the device sets the metric, so it is
				// unknown; the other settings still keep their value.
				Config: config(45, "l1metric_auto_enabled = true"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectUnknownValue("fe_autosense.test", tfjsonpath.New("isis").AtMapKey("l1metric")),
					known(tfjsonpath.New("wait_interval"), knownvalue.Int64Exact(45)),
					known(tfjsonpath.New("onboarding_isid"), knownvalue.Int64Exact(15999999)),
				}},
				Check: resource.TestCheckResourceAttr("fe_autosense.test", "isis.l1metric", "10"),
			},
		},
	})
}

// TestAccAutosenseResourceIgnoreChanges checks that a setting in
// lifecycle.ignore_changes keeps its device value when another setting is
// updated, although the configuration gives another value.
func TestAccAutosenseResourceIgnoreChanges(t *testing.T) {
	device := fakedevice.New(t)
	config := func(waitInterval int, diffserv bool, ignore string) string {
		return acctest.ProviderConfig(device) + fmt.Sprintf(`
resource "fe_autosense" "test" {
  wait_interval           = %d
  access_diffserv_enabled = %t
  lifecycle {
    ignore_changes = [%s]
  }
}
`, waitInterval, diffserv, ignore)
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config(40, true, "")},
			{
				// wait_interval is ignored: only access_diffserv_enabled is
				// updated, and the device keeps 40.
				Config: config(45, false, "wait_interval"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_autosense.test", "wait_interval", "40"),
					resource.TestCheckResourceAttr("fe_autosense.test", "access_diffserv_enabled", "false"),
					checkSetting(device, int64(40), "waitInterval"),
					checkSetting(device, false, "accessDiffservEnabled"),
				),
			},
		},
	})
}

// TestAccAutosenseResourceISIDRules checks the switch's I-SID rules
// (Device_check_results.md F-18): onboarding_isid, data_isid and the Fabric
// Attach camera, OVS, WAP type-1 and no-auth I-SIDs must exist, and the
// device's refusal reaches the user; the voice and proxy management I-SIDs
// need a C-VID other than 0, which is checked at plan time, and are accepted
// with it although the I-SID does not exist.
func TestAccAutosenseResourceISIDRules(t *testing.T) {
	device := fakedevice.New(t)
	config := func(body string) string {
		return acctest.ProviderConfig(device) + "resource \"fe_autosense\" \"test\" {\n" + body + "\n}\n"
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      config("voice = {\n isid = 5000\n cvid = 0\n }"),
				ExpectError: regexp.MustCompile(`(?s)I-SID with C-VID 0.*voice.isid`),
			},
			{
				Config:      config("fabric_attach = {\n proxy = {\n ring_mgmt_isid = 5000\n ring_mgmt_cvid = 0\n }\n }"),
				ExpectError: regexp.MustCompile(`(?s)I-SID with C-VID 0.*ring_mgmt_isid`),
			},
			{
				Config:      config("data_isid = 1234"),
				ExpectError: regexp.MustCompile(`Invalid\s+i-sid,this\s+i-sid\s+does\s+not\s+exist`),
			},
			{
				PreConfig: func() { device.AddISIDs(1234) },
				Config:    config("data_isid = 1234\nvoice = {\n isid = 5000\n cvid = 3991\n }"),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkSetting(device, int64(1234), "dataIsid"),
					checkSetting(device, int64(5000), "voice", "isid"),
					checkSetting(device, int64(3991), "voice", "cvid"),
				),
			},
		},
	})
}
