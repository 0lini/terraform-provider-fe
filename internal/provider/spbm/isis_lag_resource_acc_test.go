// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package spbm_test

import (
	"fmt"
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

// The settings are shared with fe_isis_port and covered in detail there.

const isisLagAddress = "fe_isis_lag.uplink"

func isisLagTest(t *testing.T, device *fakedevice.Device, steps ...resource.TestStep) {
	t.Helper()
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			if _, exists := device.IsisLag("10"); exists {
				return fmt.Errorf("IS-IS is still configured on LAG 10")
			}
			if _, exists := device.LAG("10"); exists {
				return fmt.Errorf("LAG 10 still exists")
			}
			return nil
		},
		Steps: steps,
	})
}

func checkIsisLag(device *fakedevice.Device, ports []string, metric int64, authType string) resource.TestCheckFunc {
	return acctest.CheckDevice(func() error {
		lag, _ := device.LAG("10")
		settings, exists := device.IsisLag("10")
		spbm, _ := settings["spbm"].(map[string]any)
		if !exists || !reflect.DeepEqual(lag.MemberPorts, ports) || spbm["l1Metric"] != metric || settings["authKeyType"] != authType {
			return fmt.Errorf("LAG 10 has ports %v and IS-IS settings %v, want ports %v, metric %d, authentication %s", lag.MemberPorts, settings, ports, metric, authType)
		}
		return nil
	})
}

func TestAccIsisLagLifecycle(t *testing.T) {
	device := fakedevice.New(t)
	example := acctest.ProviderConfig(device) + acctest.Example(t, "resources/fe_isis_lag/resource.tf")
	change := func(old, updated string) string {
		changed := strings.Replace(example, old, updated, 1)
		if changed == example {
			t.Fatalf("the example does not contain %q", old)
		}
		return changed
	}
	both := []string{"1:5", "1:6"}
	isisLagTest(t, device,
		resource.TestStep{Config: example, Check: checkIsisLag(device, both, 50, "NONE")},
		resource.TestStep{ResourceName: isisLagAddress, ImportState: true, ImportStateId: "10", ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "lag_id"},
		resource.TestStep{
			Config: change("l1metric = 50\n  }", "l1metric = 70\n  }\n  auth_key_type = \"HMAC_MD5\"\n  auth_key = { value = \"key\" }"),
			Check:  checkIsisLag(device, both, 70, "HMAC_MD5"),
		},
		resource.TestStep{ // drift
			PreConfig:        func() { device.PatchIsisLag("10", map[string]any{"spbm": map[string]any{"l1MetricAuto": true}}) },
			Config:           change("l1metric = 50\n  }", "l1metric = 70\n  }\n  auth_key_type = \"NONE\""),
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(isisLagAddress, plancheck.ResourceActionUpdate)}},
			Check:            checkIsisLag(device, both, 70, "NONE"),
		},
		resource.TestStep{ // new member ports replace the LAG, and IS-IS with it
			Config: change(`"1:6"`, `"1:7"`),
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction("fe_lag.uplink", plancheck.ResourceActionReplace),
				plancheck.ExpectResourceAction(isisLagAddress, plancheck.ResourceActionReplace),
			}},
			Check: checkIsisLag(device, []string{"1:5", "1:7"}, 50, "NONE"),
		},
	)
}

func TestAccIsisLagErrors(t *testing.T) {
	device := fakedevice.New(t)
	config := func(id string) string {
		return acctest.ProviderConfig(device) + fmt.Sprintf("resource \"fe_isis_lag\" \"uplink\" {\n  lag_id = %q\n  enabled = true\n  spbm = { id = 1 }\n}\n", id)
	}
	isisLagTest(t, device,
		resource.TestStep{PlanOnly: true, Config: config("513"), ExpectError: regexp.MustCompile(`LAG ID from 1 to 512`)},
		resource.TestStep{Config: config("11"), ExpectError: regexp.MustCompile(`Error creating fe_isis_lag`)},
		resource.TestStep{Config: acctest.ProviderConfig(device)},
	)
}

func TestAccIsisLagDataSources(t *testing.T) {
	device := fakedevice.New(t)
	config := acctest.ProviderConfig(device) + acctest.Example(t, "resources/fe_isis_lag/resource.tf")
	for _, name := range []string{"isis_lag", "isis_lags", "isis_lags_state"} {
		example := strings.Replace(acctest.Example(t, "data-sources/fe_"+name+"/data-source.tf"), "{}", "{\n  depends_on = [fe_isis_lag.uplink]\n}", 1)
		config += strings.Replace(example, `lag_id = "10"`, "lag_id = fe_isis_lag.uplink.lag_id", 1)
	}
	isisLagTest(t, device, resource.TestStep{
		Config: config,
		Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckTypeSetElemNestedAttrs("data.fe_isis_lag.uplink", "isis_lag.*", map[string]string{"area_type": "HOME", "enabled": "true", "spbm.l1metric": "50", "spbm.origin": "CONFIG"}),
			resource.TestCheckTypeSetElemNestedAttrs("data.fe_isis_lags.all", "isis_lags.*", map[string]string{"lag_id": "10", "l1hello_timer": "9000"}),
			resource.TestCheckTypeSetElemNestedAttrs("data.fe_isis_lags_state.all", "isis_lags_state.*", map[string]string{"lag_id": "10", "enabled_operational": "false", "adjacencies_up_num": "0"}),
		),
		ConfigStateChecks: []statecheck.StateCheck{
			statecheck.ExpectKnownOutputValue("uplink_lag_metrics", knownvalue.TupleExact([]knownvalue.Check{knownvalue.Int64Exact(50)})),
			statecheck.ExpectKnownOutputValue("isis_autosense_lags", knownvalue.TupleExact([]knownvalue.Check{})),
			statecheck.ExpectKnownOutputValue("isis_lags_without_adjacency", knownvalue.TupleExact([]knownvalue.Check{knownvalue.StringExact("10")})),
		},
	})
}
