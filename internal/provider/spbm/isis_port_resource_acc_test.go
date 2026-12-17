// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package spbm_test

import (
	"fmt"
	"net/http"
	"reflect"
	"regexp"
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

const (
	isisPortAddress  = "fe_isis_port.uplink"
	isisPortEndpoint = "/v0/configuration/spbm/isis/ports/1:5/areas/HOME"
)

func isisPortTest(t *testing.T, device *fakedevice.Device, steps ...resource.TestStep) {
	t.Helper()
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			if settings, exists := device.IsisPort("1:5"); exists {
				return fmt.Errorf("IS-IS is still configured on 1:5: %v", settings)
			}
			return nil
		},
		Steps: steps,
	})
}

// isisPortConfig returns a port with auto-sense off and the given settings.
func isisPortConfig(device *fakedevice.Device, spbm string, settings ...string) string {
	return acctest.ProviderConfig(device) + fmt.Sprintf(`
resource "fe_autosense_port" "uplink" {
  port   = "1:5"
  enable = false
}
resource "fe_isis_port" "uplink" {
  port = fe_autosense_port.uplink.port
  spbm = { %s }
  %s
}
`, spbm, strings.Join(settings, "\n  "))
}

// checkIsisPort compares settings of 1:5 on the device; "spbm." and "authKey"
// values are compared inside their object.
func checkIsisPort(device *fakedevice.Device, want map[string]any) resource.TestCheckFunc {
	return acctest.CheckDevice(func() error {
		settings, exists := device.IsisPort("1:5")
		if !exists {
			return fmt.Errorf("IS-IS is not configured on 1:5")
		}
		for name, value := range want {
			got := settings[name]
			if parent, child, nested := strings.Cut(name, "."); nested {
				object, _ := settings[parent].(map[string]any)
				got = object[child]
			}
			if !reflect.DeepEqual(got, value) {
				return fmt.Errorf("%s is %v on the device, want %v", name, got, value)
			}
		}
		return nil
	})
}

func isisPortAction(action plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(isisPortAddress, action)}}
}

func isisPortAuth(kind string, id int, key string) string {
	return fmt.Sprintf("auth_key_type = %q\n  auth_key_id = %d\n  auth_key = { value = %q }", kind, id, key)
}

func TestAccIsisPortLifecycle(t *testing.T) {
	device := fakedevice.New(t)
	const on = "enabled = true"
	isisPortTest(t, device,
		resource.TestStep{
			Config: isisPortConfig(device, "id = 1", on),
			Check: resource.ComposeAggregateTestCheckFunc(
				checkIsisPort(device, map[string]any{"enabled": true, "spbm.l1Metric": int64(10), "spbm.l1MetricAuto": false, "authKeyType": "NONE"}),
				resource.TestCheckResourceAttr(isisPortAddress, "l1hello_timer", "9000"),
				resource.TestCheckResourceAttr(isisPortAddress, "auth_key_type", "NONE"),
				resource.TestCheckNoResourceAttr(isisPortAddress, "auth_key.value"),
			),
		},
		resource.TestStep{ResourceName: isisPortAddress, ImportState: true, ImportStateId: "1:5", ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "port"},
		resource.TestStep{
			Config:           isisPortConfig(device, "id = 1\n l1metric = 100", on, "l1hello_timer = 5000", "l1hello_multiplier = 5"),
			ConfigPlanChecks: isisPortAction(plancheck.ResourceActionUpdate),
			Check:            checkIsisPort(device, map[string]any{"l1HelloTimer": int64(5000), "l1HelloMultiplier": int64(5), "spbm.l1Metric": int64(100)}),
		},
		resource.TestStep{ // left out settings are kept
			Config:           isisPortConfig(device, "id = 1", "enabled = false"),
			ConfigPlanChecks: isisPortAction(plancheck.ResourceActionUpdate),
			Check:            checkIsisPort(device, map[string]any{"enabled": false, "l1HelloTimer": int64(5000), "spbm.l1Metric": int64(100)}),
		},
		resource.TestStep{ // drift
			PreConfig:        func() { device.PatchIsisPort("1:5", map[string]any{"enabled": false, "l1HelloTimer": int64(7000)}) },
			Config:           isisPortConfig(device, "id = 1", on, "l1hello_timer = 5000"),
			ConfigPlanChecks: isisPortAction(plancheck.ResourceActionUpdate),
			Check:            checkIsisPort(device, map[string]any{"enabled": true, "l1HelloTimer": int64(5000)}),
		},
		resource.TestStep{ // removed on the device, for example by enabling auto-sense
			PreConfig:        func() { device.DeleteIsisPort("1:5") },
			Config:           isisPortConfig(device, "id = 1", on),
			ConfigPlanChecks: isisPortAction(plancheck.ResourceActionCreate),
			Check:            checkIsisPort(device, map[string]any{"enabled": true}),
		},
	)
}

func TestAccIsisPortMetric(t *testing.T) {
	device := fakedevice.New(t)
	const on = "enabled = true"
	metric := func(value int64, auto bool) resource.TestCheckFunc {
		return checkIsisPort(device, map[string]any{"spbm.l1Metric": value, "spbm.l1MetricAuto": auto})
	}
	isisPortTest(t, device,
		resource.TestStep{Config: isisPortConfig(device, "id = 1\n l1metric = 100", on), Check: metric(100, false)},
		resource.TestStep{Config: isisPortConfig(device, "id = 1\n l1metric_auto = true", on), Check: metric(100, true)},
		resource.TestStep{ // the switch changes the automatic metric: no change planned
			PreConfig: func() { device.PatchIsisPort("1:5", map[string]any{"spbm": map[string]any{"l1Metric": int64(2000)}}) },
			Config:    isisPortConfig(device, "id = 1\n l1metric_auto = true", on), ConfigPlanChecks: isisPortAction(plancheck.ResourceActionNoop),
		},
		resource.TestStep{Config: isisPortConfig(device, "id = 1\n l1metric = 300", on), Check: metric(300, false)},
		// The switch resets the metric when the automatic one is turned off.
		resource.TestStep{ // drift to automatic, with the metric still 300
			PreConfig: func() { device.PatchIsisPort("1:5", map[string]any{"spbm": map[string]any{"l1MetricAuto": true}}) },
			Config:    isisPortConfig(device, "id = 1\n l1metric = 300", on), Check: metric(300, false),
		},
	)
}

func TestAccIsisPortAuthentication(t *testing.T) {
	device := fakedevice.New(t)
	const on = "enabled = true"
	config := func(auth string) string { return isisPortConfig(device, "id = 1", on, auth) }
	auth := func(kind string, id int64, key string) resource.TestCheckFunc {
		return checkIsisPort(device, map[string]any{"authKeyType": kind, "authKeyId": id, "authKey.value": key})
	}
	patches := func(want int) resource.TestCheckFunc {
		return acctest.CheckRequestCount(device, http.MethodPatch, isisPortEndpoint, want)
	}
	isisPortTest(t, device,
		resource.TestStep{
			Config: acctest.ProviderConfig(device) + strings.Replace(acctest.Example(t, "resources/fe_isis_port/resource.tf"), "sensitive = true", "sensitive = true\n  default = \"first-key\"", 1),
			Check:  auth("HMAC_SHA_256", 1, "first-key"),
		},
		// A new key: the old one has to be removed first.
		resource.TestStep{PreConfig: device.ResetRequests, Config: config(isisPortAuth("HMAC_SHA_256", 1, "second-key")), Check: resource.ComposeAggregateTestCheckFunc(auth("HMAC_SHA_256", 1, "second-key"), patches(2))},
		resource.TestStep{Config: config(isisPortAuth("HMAC_MD5", 7, "second-key")), Check: auth("HMAC_MD5", 7, "second-key")},
		resource.TestStep{ // authentication removed on the device
			PreConfig: func() { device.PatchIsisPort("1:5", map[string]any{"authKeyType": "NONE", "authKeyId": int64(0)}) },
			Config:    config(isisPortAuth("HMAC_MD5", 7, "second-key")), ConfigPlanChecks: isisPortAction(plancheck.ResourceActionUpdate), Check: auth("HMAC_MD5", 7, "second-key"),
		},
		// Left out completely: kept on the device.
		resource.TestStep{PreConfig: device.ResetRequests, Config: config(""), Check: resource.ComposeAggregateTestCheckFunc(auth("HMAC_MD5", 7, "second-key"), patches(0))},
		resource.TestStep{Config: config(`auth_key_type = "NONE"`), Check: checkIsisPort(device, map[string]any{"authKeyType": "NONE", "authKeyId": int64(0)})},
		resource.TestStep{Config: config("auth_key_type = \"SIMPLE\"\n  auth_key = { value = \"third\" }"), Check: auth("SIMPLE", 0, "third")},
	)
}

func TestAccIsisPortErrors(t *testing.T) {
	device := fakedevice.New(t)
	noAutosense := func(port string) string {
		return acctest.ProviderConfig(device) + fmt.Sprintf("resource \"fe_isis_port\" \"uplink\" {\n  port = %q\n  enabled = true\n  spbm = { id = 1 }\n}\n", port)
	}
	const on = "enabled = true"
	expect := func(config, message string) resource.TestStep {
		return resource.TestStep{Config: config, ExpectError: regexp.MustCompile(strings.ReplaceAll(message, " ", `\s+`))}
	}
	isisPortTest(t, device,
		expect(noAutosense("1:5"), "Manual configuration not allowed on Auto-Sense port"),
		expect(noAutosense("1:99"), "Not Found"),
		expect(isisPortConfig(device, "id = 2", on), "SPBM instance does not exist"),
		expect(isisPortConfig(device, "id = 1\n l1metric = 5\n l1metric_auto = true", on), "l1metric with l1metric_auto"),
		expect(isisPortConfig(device, "id = 1", on, `auth_key_type = "HMAC_MD5"`), "Missing authentication key"),
		expect(isisPortConfig(device, "id = 1", on, `auth_key = { value = "x" }`), "Authentication key without type"),
		expect(isisPortConfig(device, "id = 1", on, `auth_key_id = 4`), "Authentication key ID without key"),
		expect(isisPortConfig(device, "id = 1", on, isisPortAuth("HMAC_MD5", 7, strings.Repeat("k", 17))), "between 1 and 16"),
		resource.TestStep{Config: isisPortConfig(device, "id = 1", on)},
	)
}

func TestAccIsisPortExisting(t *testing.T) {
	device := fakedevice.New(t)
	config := isisPortConfig(device, "id = 1", "enabled = true")
	isisPortTest(t, device,
		resource.TestStep{Config: config},
		resource.TestStep{
			Config:      config + "resource \"fe_isis_port\" \"again\" {\n  port = \"1:5\"\n  enabled = true\n  spbm = { id = 1 }\n  depends_on = [fe_isis_port.uplink]\n}\n",
			ExpectError: regexp.MustCompile(`IS-IS is already configured on the port`),
		},
	)
}

func TestAccIsisPortDataSources(t *testing.T) {
	device := fakedevice.New(t)
	config := isisPortConfig(device, "id = 1\n l1metric = 100", "enabled = true")
	for _, name := range []string{"isis_port", "isis_ports", "isis_ports_state"} {
		config += strings.Replace(acctest.Example(t, "data-sources/fe_"+name+"/data-source.tf"), "{}", "{\n  depends_on = [fe_isis_port.uplink]\n}", 1)
	}
	config = strings.Replace(config, "data \"fe_isis_port\" \"uplink\" {\n  port = \"1:5\"", "data \"fe_isis_port\" \"uplink\" {\n  port = fe_isis_port.uplink.port", 1)
	config += "data \"fe_isis_port\" \"none\" {\n  port = \"1:6\"\n}\n"
	five := knownvalue.TupleExact([]knownvalue.Check{knownvalue.StringExact("1:5")})
	isisPortTest(t, device, resource.TestStep{
		Config: config,
		Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckTypeSetElemNestedAttrs("data.fe_isis_port.uplink", "isis_port.*", map[string]string{
				"area_type": "HOME", "enabled": "true", "l1hello_multiplier": "3", "l1hello_timer": "9000", "l1ispriority": "0",
				"auth_key_type": "NONE", "auth_key_id": "0",
				"spbm.id": "1", "spbm.enabled": "true", "spbm.interface_type": "POINT_TO_POINT", "spbm.origin": "CONFIG",
				"spbm.l1metric": "100", "spbm.l1metric_auto": "false", "spbm.l1metric_operational": "100",
			}),
			resource.TestCheckResourceAttr("data.fe_isis_port.none", "isis_port.#", "0"),
			resource.TestCheckTypeSetElemNestedAttrs("data.fe_isis_ports.all", "isis_ports.*", map[string]string{"port": "1:5", "spbm.l1metric": "100"}),
			resource.TestCheckTypeSetElemNestedAttrs("data.fe_isis_ports_state.all", "isis_ports_state.*", map[string]string{
				"port": "1:5", "area_type": "HOME", "enabled_operational": "false", "adjacencies_num": "0", "adjacencies_up_num": "0",
			}),
		),
		ConfigStateChecks: []statecheck.StateCheck{ // the outputs of the documented examples
			statecheck.ExpectKnownOutputValue("uplink_metrics", knownvalue.TupleExact([]knownvalue.Check{knownvalue.Int64Exact(100)})),
			statecheck.ExpectKnownOutputValue("isis_ports_without_auth", five),
			statecheck.ExpectKnownOutputValue("isis_ports_without_adjacency", five),
		},
	})
}
