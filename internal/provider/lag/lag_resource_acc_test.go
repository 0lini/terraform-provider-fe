// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package lag_test

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	acctest "terraform-provider-fe/internal/acceptance_tests"
	fakedevice "terraform-provider-fe/internal/acceptance_tests/fake_device"
)

const lagRequestPath = "/v0/configuration/lag"

// checkLAG compares a LAG on the simulated device with want. Member ports are
// compared as a set: the device does not keep their order.
func checkLAG(device *fakedevice.Device, want fakedevice.LAG) resource.TestCheckFunc {
	return acctest.CheckDevice(func() error {
		got, ok := device.LAG(want.ID)
		if !ok {
			return fmt.Errorf("LAG %s does not exist on the device", want.ID)
		}
		gotPorts, wantPorts := slices.Sorted(slices.Values(got.MemberPorts)), slices.Sorted(slices.Values(want.MemberPorts))
		if got.Name != want.Name || got.Mode != want.Mode || got.LACPKey != want.LACPKey ||
			got.FlexUni != want.FlexUni || !slices.Equal(gotPorts, wantPorts) {
			return fmt.Errorf("LAG %s on the device is %+v, want %+v", want.ID, got, want)
		}
		return nil
	})
}

func checkNoLAG(device *fakedevice.Device, id string) resource.TestCheckFunc {
	return acctest.CheckDevice(func() error {
		if _, ok := device.LAG(id); ok {
			return fmt.Errorf("LAG %s still exists on the device", id)
		}
		return nil
	})
}

// TestAccLagResourceLifecycle covers create, in-place updates, flex-uni,
// a membership change planned as replacement,
// import and destroy. Every step is followed by the framework's check that a
// second plan is empty.
func TestAccLagResourceLifecycle(t *testing.T) {
	device := fakedevice.New(t)
	config := func(body string) string {
		return acctest.ProviderConfig(device) + "resource \"fe_lag\" \"test\" {\n" + body + "}\n"
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy:             checkNoLAG(device, "10"),
		Steps: []resource.TestStep{
			{
				// Members are configured out of port order; the device returns
				// them sorted and the configured order must be kept.
				Config: config(`
  id           = "10"
  name         = "tf-acc"
  mode         = "LACP"
  lacp_key     = "100"
  member_ports = ["1:4", "1:3"]
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_lag.test", "id", "10"),
					resource.TestCheckResourceAttr("fe_lag.test", "member_ports.0", "1:4"),
					resource.TestCheckResourceAttr("fe_lag.test", "member_ports.1", "1:3"),
					resource.TestCheckResourceAttr("fe_lag.test", "load_balance_algo", "CUSTOM"),
					resource.TestCheckResourceAttr("fe_lag.test", "flex_uni", "false"),
					resource.TestCheckResourceAttr("fe_lag.test", "dynamic", "false"),
					resource.TestCheckResourceAttr("fe_lag.test", "origin", "CONFIG"),
					checkLAG(device, fakedevice.LAG{ID: "10", Name: "tf-acc", Mode: "LACP", LACPKey: "100", MemberPorts: []string{"1:3", "1:4"}}),
				),
			},
			{
				PreConfig: device.ResetRequests,
				Config: config(`
  id           = "10"
  name         = "tf-acc-renamed"
  mode         = "LACP"
  lacp_key     = "101"
  member_ports = ["1:4", "1:3"]
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_lag.test", plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_lag.test", "name", "tf-acc-renamed"),
					resource.TestCheckResourceAttr("fe_lag.test", "lacp_key", "101"),
					checkLAG(device, fakedevice.LAG{ID: "10", Name: "tf-acc-renamed", Mode: "LACP", LACPKey: "101", MemberPorts: []string{"1:3", "1:4"}}),
					acctest.CheckRequestCount(device, http.MethodPatch, lagRequestPath+"/10", 1),
					acctest.CheckRequestCount(device, http.MethodDelete, lagRequestPath+"/10", 0),
				),
			},
			{
				Config: config(`
  id           = "10"
  name         = "tf-acc-renamed"
  mode         = "LACP"
  lacp_key     = "101"
  member_ports = ["1:4", "1:3"]
  flex_uni     = true
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_lag.test", "flex_uni", "true"),
					checkLAG(device, fakedevice.LAG{ID: "10", Name: "tf-acc-renamed", Mode: "LACP", LACPKey: "101", MemberPorts: []string{"1:3", "1:4"}, FlexUni: true}),
				),
			},
			{
				// flex_uni is no longer configured, so it keeps its value; the
				// rename must not switch it off (VOSS resets an omitted flexUni).
				Config: config(`
  id           = "10"
  name         = "tf-acc-flex"
  mode         = "LACP"
  lacp_key     = "101"
  member_ports = ["1:4", "1:3"]
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_lag.test", "flex_uni", "true"),
					checkLAG(device, fakedevice.LAG{ID: "10", Name: "tf-acc-flex", Mode: "LACP", LACPKey: "101", MemberPorts: []string{"1:3", "1:4"}, FlexUni: true}),
				),
			},
			{
				// A membership change re-creates the LAG on the device and must
				// carry over the other settings, flex-uni included.
				PreConfig: device.ResetRequests,
				Config: config(`
  id           = "10"
  name         = "tf-acc-flex"
  mode         = "LACP"
  lacp_key     = "101"
  member_ports = ["1:3", "1:5"]
  flex_uni     = true
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_lag.test", plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_lag.test", "member_ports.#", "2"),
					resource.TestCheckResourceAttr("fe_lag.test", "member_ports.1", "1:5"),
					checkLAG(device, fakedevice.LAG{ID: "10", Name: "tf-acc-flex", Mode: "LACP", LACPKey: "101", MemberPorts: []string{"1:3", "1:5"}, FlexUni: true}),
					acctest.CheckRequestCount(device, http.MethodDelete, lagRequestPath+"/10", 1),
					acctest.CheckRequestCount(device, http.MethodPost, lagRequestPath, 1),
				),
			},
			{
				ResourceName:      "fe_lag.test",
				ImportState:       true,
				ImportStateId:     "10",
				ImportStateVerify: true,
			},
		},
	})
}

// TestAccLagResourceStaticDefaults checks a STATIC LAG with only the required
// settings: the device-computed values are stored and cause no diff.
func TestAccLagResourceStaticDefaults(t *testing.T) {
	device := fakedevice.New(t)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy:             checkNoLAG(device, "20"),
		Steps: []resource.TestStep{
			{
				Config: acctest.ProviderConfig(device) + `
resource "fe_lag" "test" {
  id   = "20"
  mode = "STATIC"
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_lag.test", "name", "MLT-20"),
					resource.TestCheckResourceAttr("fe_lag.test", "lacp_key", "0"),
					resource.TestCheckResourceAttr("fe_lag.test", "member_ports.#", "0"),
					resource.TestCheckResourceAttr("fe_lag.test", "flex_uni", "false"),
				),
			},
		},
	})
}

// TestAccLagResourceDrift checks out-of-band changes: a modified LAG is
// planned as an update and corrected, a deleted LAG is planned as a create.
func TestAccLagResourceDrift(t *testing.T) {
	device := fakedevice.New(t)
	config := acctest.ProviderConfig(device) + `
resource "fe_lag" "test" {
  id           = "21"
  name         = "tf-acc-drift"
  mode         = "LACP"
  lacp_key     = "121"
  member_ports = ["1:10"]
}
`
	want := fakedevice.LAG{ID: "21", Name: "tf-acc-drift", Mode: "LACP", LACPKey: "121", MemberPorts: []string{"1:10"}}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy:             checkNoLAG(device, "21"),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check:  checkLAG(device, want),
			},
			{
				PreConfig: func() {
					lag, _ := device.LAG("21")
					lag.Name = "changed-on-device"
					lag.LACPKey = "122"
					device.SetLAG(lag)
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_lag.test", plancheck.ResourceActionUpdate)},
				},
				Check: checkLAG(device, want),
			},
			{
				PreConfig: func() { device.DeleteLAG("21") },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_lag.test", plancheck.ResourceActionCreate)},
				},
				Check: checkLAG(device, want),
			},
		},
	})
}

// TestAccLagResourceIDChangeReplaces checks that changing id plans a replace
// and moves the LAG on the device.
func TestAccLagResourceIDChangeReplaces(t *testing.T) {
	device := fakedevice.New(t)
	config := func(id string) string {
		return acctest.ProviderConfig(device) + fmt.Sprintf(`
resource "fe_lag" "test" {
  id   = %q
  mode = "STATIC"
}
`, id)
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy:             checkNoLAG(device, "31"),
		Steps: []resource.TestStep{
			{Config: config("30")},
			{
				Config: config("31"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_lag.test", plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkNoLAG(device, "30"),
					checkLAG(device, fakedevice.LAG{ID: "31", Name: "MLT-31", Mode: "STATIC", LACPKey: "0"}),
				),
			},
		},
	})
}

// TestAccLagResourceAdoptsMatchingLAG checks that creating a LAG that already
// exists with the configured settings adopts it without writes.
func TestAccLagResourceAdoptsMatchingLAG(t *testing.T) {
	device := fakedevice.New(t)
	device.SetLAG(fakedevice.LAG{ID: "40", Name: "existing", Mode: "LACP", LACPKey: "140", MemberPorts: []string{"1:20"}})
	device.SetLAG(fakedevice.LAG{ID: "41", Name: "existing", Mode: "LACP", LACPKey: "141", MemberPorts: []string{"1:21"}})
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: acctest.ProviderConfig(device) + `
resource "fe_lag" "same" {
  id           = "40"
  name         = "existing"
  mode         = "LACP"
  lacp_key     = "140"
  member_ports = ["1:20"]
}

resource "fe_lag" "renamed" {
  id           = "41"
	name         = "existing"
  mode         = "LACP"
  lacp_key     = "141"
  member_ports = ["1:21"]
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					acctest.CheckRequestCount(device, http.MethodPost, lagRequestPath, 0),
					acctest.CheckRequestCount(device, http.MethodPatch, lagRequestPath+"/40", 0),
					acctest.CheckRequestCount(device, http.MethodPatch, lagRequestPath+"/41", 0),
					checkLAG(device, fakedevice.LAG{ID: "41", Name: "existing", Mode: "LACP", LACPKey: "141", MemberPorts: []string{"1:21"}}),
				),
			},
		},
	})
}

func TestAccLagResourceRejectsMismatchingAdoption(t *testing.T) {
	device := fakedevice.New(t)
	original := fakedevice.LAG{ID: "42", Name: "existing", Mode: "LACP", LACPKey: "142", MemberPorts: []string{"1:22"}}
	device.SetLAG(original)
	config := acctest.ProviderConfig(device) + `
resource "fe_lag" "test" {
  id           = "42"
  name         = "wanted"
  mode         = "LACP"
  lacp_key     = "142"
  member_ports = ["1:22"]
}
`
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy:             checkNoLAG(device, "42"),
		Steps: []resource.TestStep{
			{
				Config:      config,
				ExpectError: regexp.MustCompile(`Existing LAG configuration mismatch`),
			},
			{
				Config: acctest.ProviderConfig(device),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkLAG(device, original),
					acctest.CheckRequestCount(device, http.MethodPost, lagRequestPath, 0),
					acctest.CheckRequestCount(device, http.MethodPatch, lagRequestPath+"/42", 0),
					acctest.CheckRequestCount(device, http.MethodDelete, lagRequestPath+"/42", 0),
				),
			},
			{
				Config:             config,
				ResourceName:       "fe_lag.test",
				ImportState:        true,
				ImportStateId:      "42",
				ImportStatePersist: true,
			},
			{
				PreConfig: device.ResetRequests,
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_lag.test", plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_lag.test", "name", "wanted"),
					acctest.CheckRequestCount(device, http.MethodPatch, lagRequestPath+"/42", 1),
					acctest.CheckRequestCount(device, http.MethodPost, lagRequestPath, 0),
					acctest.CheckRequestCount(device, http.MethodDelete, lagRequestPath+"/42", 0),
				),
			},
		},
	})
}

func TestAccLagResourceTransientFailures(t *testing.T) {
	device := fakedevice.New(t)
	config := acctest.ProviderConfig(device) + `
resource "fe_lag" "test" {
  id   = "50"
  mode = "STATIC"
}
`
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy:             checkNoLAG(device, "50"),
		Steps: []resource.TestStep{
			{
				PreConfig:   func() { device.FailNext(http.MethodPost, lagRequestPath, http.StatusServiceUnavailable, 1) },
				Config:      config,
				ExpectError: regexp.MustCompile(`HTTP 503`),
			},
			{
				PreConfig: func() {
					if got := device.CountRequests(http.MethodPost, lagRequestPath); got != 1 {
						t.Errorf("the failed POST was sent %d times, want 1", got)
					}
					device.ResetRequests()
					device.FailNext(http.MethodGet, lagRequestPath+"/50", http.StatusServiceUnavailable, 1)
				},
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					acctest.CheckRequestCount(device, http.MethodPost, lagRequestPath, 1),
					checkLAG(device, fakedevice.LAG{ID: "50", Name: "MLT-50", Mode: "STATIC", LACPKey: "0"}),
				),
			},
		},
	})
}

// TestAccLagResourceInvalidConfig checks the VOSS rules are reported at plan
// time, before anything is sent to the device.
func TestAccLagResourceInvalidConfig(t *testing.T) {
	device := fakedevice.New(t)
	for name, tc := range map[string]struct {
		body string
		err  string
	}{
		"static with key":   {`mode = "STATIC"` + "\n" + `lacp_key = "5"`, `Invalid LACP key for a static LAG`},
		"lacp with key 0":   {`mode = "LACP"` + "\n" + `lacp_key = "0"`, `Invalid zero LACP key`},
		"non-numeric key":   {`mode = "LACP"` + "\n" + `lacp_key = "abc"`, `Invalid VOSS LACP key`},
		"load balancing":    {`mode = "STATIC"` + "\n" + `load_balance_algo = "L2"`, `Unsupported VOSS load balancing`},
		"vlacp empty list":  {`mode = "VLACP"` + "\n" + `lacp_key = "7"` + "\n" + `member_ports = []`, `VLACP requires a member port`},
		"flex-uni static":   {`mode = "STATIC"` + "\n" + `flex_uni = true`, `Flex-uni cannot be enabled`},
		"id missing":        {`mode = "STATIC"`, `The argument "id" is required`},
		"id zero":           {`id = "0"` + "\n" + `mode = "STATIC"`, `Invalid LAG id`},
		"id above maximum":  {`id = "513"` + "\n" + `mode = "STATIC"`, `Invalid LAG id`},
		"id nonnumeric":     {`id = "not-a-number"` + "\n" + `mode = "STATIC"`, `Invalid LAG id`},
		"id too long":       {`id = "123456789012345678901234567890123"` + "\n" + `mode = "STATIC"`, `string length must be between 1 and 32`},
		"unknown mode name": {`mode = "TRUNK"`, `value must be one of`},
		"lacp without key":  {`mode = "LACP"`, `Missing LACP key`},
		"vlacp without key": {`mode = "VLACP"` + "\n" + `member_ports = ["1:1"]`, `Missing LACP key`},
	} {
		t.Run(name, func(t *testing.T) {
			body := tc.body
			if !regexp.MustCompile(`(?m)^id =`).MatchString(body) && name != "id missing" {
				body = `id = "60"` + "\n" + body
			}
			resource.Test(t, resource.TestCase{
				PreCheck:                 func() { acctest.PreCheck(t) },
				ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config:      acctest.ProviderConfig(device) + "resource \"fe_lag\" \"test\" {\n" + body + "\n}\n",
						PlanOnly:    true,
						ExpectError: regexp.MustCompile(tc.err),
					},
				},
			})
		})
	}
	if requests := device.Requests(); len(requests) != 0 {
		t.Errorf("invalid configurations sent %d requests to the device, want none", len(requests))
	}
}

func TestAccLagResourceRejectsNullMemberBeforeReplacement(t *testing.T) {
	device := fakedevice.New(t)
	config := func(ports string) string {
		return acctest.ProviderConfig(device) + fmt.Sprintf(`
resource "fe_lag" "test" {
  id           = "63"
  name         = "null-member-regression"
  mode         = "LACP"
  lacp_key     = "163"
  member_ports = %s
}
`, ports)
	}
	original := fakedevice.LAG{
		ID: "63", Name: "null-member-regression", Mode: "LACP", LACPKey: "163", MemberPorts: []string{"1:1", "1:2"},
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy:             checkNoLAG(device, "63"),
		Steps: []resource.TestStep{
			{
				Config: config(`["1:1", "1:2"]`),
				Check:  checkLAG(device, original),
			},
			{
				PreConfig:   device.ResetRequests,
				Config:      config(`["1:1", null]`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Null LAG member port`),
			},
			{
				Config: config(`["1:1", "1:2"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkLAG(device, original),
					resource.TestCheckResourceAttr("fe_lag.test", "member_ports.#", "2"),
					resource.TestCheckResourceAttr("fe_lag.test", "member_ports.1", "1:2"),
					acctest.CheckRequestCount(device, http.MethodDelete, lagRequestPath+"/63", 0),
					acctest.CheckRequestCount(device, http.MethodPost, lagRequestPath, 0),
					acctest.CheckRequestCount(device, http.MethodPatch, lagRequestPath+"/63", 0),
				),
			},
		},
	})
}

func TestAccLagResourceVLACPWithoutMembers(t *testing.T) {
	device := fakedevice.New(t)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: acctest.ProviderConfig(device) + `
resource "fe_lag" "test" {
  id       = "61"
  mode     = "VLACP"
  lacp_key = "7"
}
`,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`VLACP requires a member port`),
			},
		},
	})
	if got := len(device.Requests()); got != 0 {
		t.Errorf("invalid plan sent %d requests to the device, want 0", got)
	}
}

func TestAccLagResourcePlanUsesState(t *testing.T) {
	device := fakedevice.New(t)
	config := func(body string) string {
		return acctest.ProviderConfig(device) + "resource \"fe_lag\" \"test\" {\n id = \"62\"\n" + body + "\n}\n"
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy:             checkNoLAG(device, "62"),
		Steps: []resource.TestStep{
			{
				Config: config("mode = \"VLACP\"\nname = \"initial\"\nlacp_key = \"162\"\nmember_ports = [\"1:42\"]"),
				Check:  checkLAG(device, fakedevice.LAG{ID: "62", Name: "initial", Mode: "VLACP", LACPKey: "162", MemberPorts: []string{"1:42"}}),
			},
			{
				PreConfig: device.ResetRequests,
				Config:    config("mode = \"VLACP\"\nname = \"renamed\""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_lag.test", plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_lag.test", "lacp_key", "162"),
					resource.TestCheckResourceAttr("fe_lag.test", "member_ports.0", "1:42"),
					checkLAG(device, fakedevice.LAG{ID: "62", Name: "renamed", Mode: "VLACP", LACPKey: "162", MemberPorts: []string{"1:42"}}),
					acctest.CheckRequestCount(device, http.MethodPatch, lagRequestPath+"/62", 1),
					acctest.CheckRequestCount(device, http.MethodPost, lagRequestPath, 0),
				),
			},
			{
				PreConfig:   device.ResetRequests,
				Config:      config("mode = \"LACP\"\nname = \"renamed\""),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Missing LACP key`),
			},
			{
				Config: config("mode = \"VLACP\"\nname = \"renamed\""),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkLAG(device, fakedevice.LAG{ID: "62", Name: "renamed", Mode: "VLACP", LACPKey: "162", MemberPorts: []string{"1:42"}}),
					acctest.CheckRequestCount(device, http.MethodDelete, lagRequestPath+"/62", 0),
					acctest.CheckRequestCount(device, http.MethodPost, lagRequestPath, 0),
				),
			},
		},
	})
}

// TestAccLagResourceModeChange checks Terraform replaces a LAG for mode changes.
func TestAccLagResourceModeChange(t *testing.T) {
	device := fakedevice.New(t)
	config := func(body string) string {
		return acctest.ProviderConfig(device) + "resource \"fe_lag\" \"test\" {\n  id           = \"80\"\n  member_ports = [\"1:40\"]\n" + body + "}\n"
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy:             checkNoLAG(device, "80"),
		Steps: []resource.TestStep{
			{
				Config: config(`  mode = "STATIC"` + "\n"),
				Check:  checkLAG(device, fakedevice.LAG{ID: "80", Name: "MLT-80", Mode: "STATIC", LACPKey: "0", MemberPorts: []string{"1:40"}}),
			},
			{
				PreConfig: device.ResetRequests,
				Config:    config(`  mode = "LACP"` + "\n" + `  lacp_key = "180"` + "\n" + `  flex_uni = true` + "\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_lag.test", plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_lag.test", "mode", "LACP"),
					resource.TestCheckResourceAttr("fe_lag.test", "lacp_key", "180"),
					resource.TestCheckResourceAttr("fe_lag.test", "flex_uni", "true"),
					checkLAG(device, fakedevice.LAG{ID: "80", Name: "MLT-80", Mode: "LACP", LACPKey: "180", MemberPorts: []string{"1:40"}, FlexUni: true}),
					acctest.CheckRequestCount(device, http.MethodDelete, lagRequestPath+"/80", 1),
					acctest.CheckRequestCount(device, http.MethodPost, lagRequestPath, 1),
				),
			},
			{
				// Back to STATIC with lacp_key omitted: key 180 is not valid for
				// STATIC, so it is not carried over and the device reports "0".
				PreConfig: device.ResetRequests,
				Config:    config(`  mode = "STATIC"` + "\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_lag.test", plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_lag.test", "lacp_key", "0"),
					resource.TestCheckResourceAttr("fe_lag.test", "flex_uni", "false"),
					checkLAG(device, fakedevice.LAG{ID: "80", Name: "MLT-80", Mode: "STATIC", LACPKey: "0", MemberPorts: []string{"1:40"}}),
					acctest.CheckRequestCount(device, http.MethodDelete, lagRequestPath+"/80", 1),
					acctest.CheckRequestCount(device, http.MethodPost, lagRequestPath, 1),
				),
			},
		},
	})
}

func TestAccLagResourceReplacementFailure(t *testing.T) {
	device := fakedevice.New(t)
	config := func(ports string) string {
		return acctest.ProviderConfig(device) + fmt.Sprintf(`
resource "fe_lag" "test" {
  id           = "81"
  name         = "tf-acc-rollback"
  mode         = "LACP"
  lacp_key     = "181"
  member_ports = %s
}
`, ports)
	}
	original := fakedevice.LAG{ID: "81", Name: "tf-acc-rollback", Mode: "LACP", LACPKey: "181", MemberPorts: []string{"1:41"}}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy:             checkNoLAG(device, "81"),
		Steps: []resource.TestStep{
			{
				Config: config(`["1:41"]`),
				Check:  checkLAG(device, original),
			},
			{
				PreConfig: func() {
					device.ResetRequests()
					device.FailNext(http.MethodPost, lagRequestPath, http.StatusBadRequest, 1)
				},
				Config: config(`["1:41", "1:42"]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_lag.test", plancheck.ResourceActionDestroyBeforeCreate)},
				},
				ExpectError: regexp.MustCompile(`Error creating LAG`),
			},
			{
				PreConfig: func() {
					if got := device.CountRequests(http.MethodPost, lagRequestPath); got != 1 {
						t.Errorf("POST was sent %d times during the failed replacement, want 1 without rollback", got)
					}
					if _, exists := device.LAG("81"); exists {
						t.Error("failed replacement must not restore the old LAG")
					}
				},
				Config: config(`["1:41"]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_lag.test", plancheck.ResourceActionCreate)},
				},
				Check: checkLAG(device, original),
			},
		},
	})
}

// TestAccLagResourceVLACP checks a VLACP LAG with members can be created and
// renamed in place.
func TestAccLagResourceVLACP(t *testing.T) {
	device := fakedevice.New(t)
	config := func(name string) string {
		return acctest.ProviderConfig(device) + fmt.Sprintf(`
resource "fe_lag" "test" {
  id           = "82"
  name         = %q
  mode         = "VLACP"
  lacp_key     = "182"
  member_ports = ["1:44", "1:45"]
}
`, name)
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy:             checkNoLAG(device, "82"),
		Steps: []resource.TestStep{
			{
				Config: config("tf-acc-vlacp"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_lag.test", "mode", "VLACP"),
					checkLAG(device, fakedevice.LAG{ID: "82", Name: "tf-acc-vlacp", Mode: "VLACP", LACPKey: "182", MemberPorts: []string{"1:44", "1:45"}}),
				),
			},
			{
				PreConfig: device.ResetRequests,
				Config:    config("tf-acc-vlacp-renamed"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_lag.test", plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkLAG(device, fakedevice.LAG{ID: "82", Name: "tf-acc-vlacp-renamed", Mode: "VLACP", LACPKey: "182", MemberPorts: []string{"1:44", "1:45"}}),
					acctest.CheckRequestCount(device, http.MethodDelete, lagRequestPath+"/82", 0),
				),
			},
		},
	})
}

// TestAccLagResourcePortInAnotherLAG checks a port that already belongs to a
// LAG is rejected by the device and reported with its message (device check
// #9: HTTP 422, "MLT port already in another MLT").
func TestAccLagResourcePortInAnotherLAG(t *testing.T) {
	device := fakedevice.New(t)
	device.SetLAG(fakedevice.LAG{ID: "90", MemberPorts: []string{"1:30"}})
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy:             checkNoLAG(device, "91"),
		Steps: []resource.TestStep{
			{
				Config: acctest.ProviderConfig(device) + `
resource "fe_lag" "test" {
  id           = "91"
  mode         = "STATIC"
  member_ports = ["1:30"]
}
`,
				ExpectError: regexp.MustCompile(`HTTP 422\):\s+MLT\s+port\s+already\s+in\s+another\s+MLT`),
			},
		},
	})
}

// TestAccLagDataSourceMissing checks reading a LAG that does not exist is an
// error, not an empty result.
func TestAccLagDataSourceMissing(t *testing.T) {
	device := fakedevice.New(t)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      acctest.ProviderConfig(device) + `data "fe_lag" "missing" { id = "99" }`,
				ExpectError: regexp.MustCompile(`HTTP 404\):\s+LAG\s+not\s+found`),
			},
		},
	})
}

// TestAccLagExamples applies the LAG resource and data source examples to the
// simulated device, and imports the LAG with the documented import ID.
func TestAccLagExamples(t *testing.T) {
	device := fakedevice.New(t)
	lag := acctest.Example(t, "resources/fe_lag/resource.tf")
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy:             checkNoLAG(device, "25"),
		Steps: []resource.TestStep{
			{
				Config: acctest.ProviderConfig(device) + lag,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_lag.uplink", "id", "25"),
					resource.TestCheckResourceAttr("fe_lag.uplink", "member_ports.#", "2"),
				),
			},
			{
				// The data sources read the LAG the resource created.
				Config: acctest.ProviderConfig(device) + lag +
					acctest.Example(t, "data-sources/fe_lag/data-source.tf") +
					acctest.Example(t, "data-sources/fe_lags/data-source.tf") +
					acctest.Example(t, "data-sources/fe_lag_state/data-source.tf") +
					acctest.Example(t, "data-sources/fe_lag_states/data-source.tf"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.fe_lag.uplink", "member_ports.#", "2"),
					resource.TestCheckResourceAttr("data.fe_lags.all", "lags.#", "1"),
					resource.TestCheckResourceAttr("data.fe_lags.all", "lags.0.lag_id", "25"),
					resource.TestCheckResourceAttr("data.fe_lags.all", "lags.0.mode", "LACP"),
					resource.TestCheckResourceAttr("data.fe_lag_state.uplink", "member_ports.#", "2"),
					resource.TestCheckResourceAttr("data.fe_lag_states.all", "lag_states.#", "1"),
				),
			},
			{
				ResourceName:      "fe_lag.uplink",
				ImportState:       true,
				ImportStateId:     "25",
				ImportStateVerify: true,
			},
		},
	})
}
