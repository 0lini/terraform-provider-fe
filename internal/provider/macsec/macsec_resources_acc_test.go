// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package macsec_test

import (
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/config"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	acctest "terraform-provider-fe/internal/acceptance_tests"
	fakedevice "terraform-provider-fe/internal/acceptance_tests/fake_device"
)

// The acceptance tests run against the simulated device only. Its answers
// for a switch with a MACsec license are assumed (see fake_device/macsec.go):
// these tests show that the provider and that model fit together, not that
// the provider works on a licensed switch.

// The keys are test values, not secrets.
const (
	testKey      = "0123456789abcdef0123456789abcdef"
	otherTestKey = "ffffffffffffffffffffffffffffffff"
)

// message matches text in a diagnostic, which Terraform wraps at any space.
func message(text string) *regexp.Regexp {
	return regexp.MustCompile(strings.ReplaceAll(regexp.QuoteMeta(text), " ", `\s+`))
}

// licenseError is the answer of the measured switch, which must reach the user.
var licenseError = message("Operation not allowed without a proper license file installed")

func testCase(t *testing.T, destroyed func() error, steps ...resource.TestStep) {
	t.Helper()
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy:             func(*terraform.State) error { return destroyed() },
		Steps:                    steps,
	})
}

func want[T any](what string, got func() T, expected T) func() error {
	return func() error {
		if value := got(); !reflect.DeepEqual(value, expected) {
			return fmt.Errorf("%s is %v on the device, want %v", what, value, expected)
		}
		return nil
	}
}

func all(checks ...func() error) func() error {
	return func() error {
		for _, check := range checks {
			if err := check(); err != nil {
				return err
			}
		}
		return nil
	}
}

func expectAction(address string, action plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, action)}}
}

var emptyPlan = resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}

// bodies returns the bodies of the requests the device received for method and path.
func bodies(device *fakedevice.Device, method, path string) []string {
	var result []string
	for _, request := range device.Requests() {
		if request.Method == method && request.Path == path {
			result = append(result, string(request.Body))
		}
	}
	return result
}

func TestAccMacsecGlobalSettingsLifecycle(t *testing.T) {
	device := fakedevice.New(t)
	const address = "fe_macsec_global_settings.this"
	enabled := func(value bool) func() error { return want("MACsec", device.MacsecEnabled, value) }
	config := func(value bool) string {
		return acctest.ProviderConfig(device) + fmt.Sprintf("resource \"fe_macsec_global_settings\" \"this\" {\n  enabled = %t\n}\n", value)
	}
	device.SetMacsecEnabled(false)
	// Destroy leaves the setting as the last step set it.
	testCase(t, all(enabled(false), want("requests to change MACsec on destroy", func() int {
		return device.CountRequests(http.MethodPatch, "/v0/configuration/macsec/global")
	}, 0)),
		resource.TestStep{
			Config: acctest.ProviderConfig(device) + acctest.Example(t, "resources/fe_macsec_global_settings/resource.tf"),
			Check:  acctest.CheckDevice(enabled(true)),
		},
		resource.TestStep{ResourceName: address, ImportState: true, ImportStateId: "global", ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "enabled"},
		resource.TestStep{
			PreConfig:        func() { device.SetMacsecEnabled(false) }, // drift
			Config:           config(true),
			ConfigPlanChecks: expectAction(address, plancheck.ResourceActionUpdate),
			Check:            acctest.CheckDevice(enabled(true)),
		},
		resource.TestStep{Config: config(false), Check: resource.ComposeAggregateTestCheckFunc(
			acctest.CheckDevice(enabled(false)),
			func(*terraform.State) error { device.ResetRequests(); return nil },
		)},
	)
}

// TestAccMacsecGlobalSettingsReadBack: the measured switch (without license)
// accepts enabled = false without changing the setting, and refuses true.
// Both must be errors, not a difference that every plan shows again.
func TestAccMacsecGlobalSettingsReadBack(t *testing.T) {
	device := fakedevice.New(t)
	device.SetMacsecLicense(false)
	config := func(value bool) string {
		return acctest.ProviderConfig(device) + fmt.Sprintf("resource \"fe_macsec_global_settings\" \"this\" {\n  enabled = %t\n}\n", value)
	}
	testCase(t, want("MACsec", device.MacsecEnabled, true),
		resource.TestStep{Config: config(false), ExpectError: message("still reports enabled = true")},
		resource.TestStep{Config: config(true), ExpectError: message("MACsec flag cannot be enabled when PTP is enabled.")},
	)
}

func TestAccMacsecConnectivityAssociationLifecycle(t *testing.T) {
	device := fakedevice.New(t)
	const address = "fe_macsec_connectivity_association.uplink"
	association := func(name string, expected map[string]any) func() error {
		return want("connectivity association "+name, func() map[string]any {
			found, _ := device.MacsecAssociation(name)
			return found
		}, expected)
	}
	stored := func(name, key string, parity any) map[string]any {
		return map[string]any{"name": name, "value": key, "parity": parity, "encrypted": nil, "ports": []string{}}
	}
	configuration := func(name, settings, lifecycle string) string {
		return acctest.ProviderConfig(device) + fmt.Sprintf(`
resource "fe_macsec_connectivity_association" "uplink" {
  name = %q
  key = {
    value = var.macsec_uplink_key
    %s
  }
  %s
}

variable "macsec_uplink_key" {
  type      = string
  sensitive = true
}
`, name, settings, lifecycle)
	}
	key := func(value string) config.Variables {
		return config.Variables{"macsec_uplink_key": config.StringVariable(value)}
	}
	testCase(t, all(association("uplink-ca", nil), association("access-ca", nil)),
		resource.TestStep{
			Config:          acctest.ProviderConfig(device) + acctest.Example(t, "resources/fe_macsec_connectivity_association/resource.tf"),
			ConfigVariables: key(testKey),
			Check: resource.ComposeAggregateTestCheckFunc(
				acctest.CheckDevice(association("uplink-ca", stored("uplink-ca", testKey, nil))),
				// The state has the configured key, not the masked one the device returns.
				resource.TestCheckResourceAttr(address, "key.value", testKey),
				resource.TestCheckNoResourceAttr(address, "key.parity"),
				resource.TestCheckNoResourceAttr(address, "key.encrypted"),
				resource.TestCheckResourceAttr(address, "ports.#", "0"),
			),
		},
		// The key cannot be imported.
		resource.TestStep{
			ResourceName: address, ImportState: true, ImportStateId: "uplink-ca", ConfigVariables: key(testKey),
			ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "name", ImportStateVerifyIgnore: []string{"key"},
		},
		// A key changed on the device is not detected: the device masks it.
		resource.TestStep{
			PreConfig:        func() { device.SetMacsecAssociation("uplink-ca", otherTestKey) },
			Config:           configuration("uplink-ca", "", ""),
			ConfigVariables:  key(testKey),
			ConfigPlanChecks: emptyPlan,
		},
		// No update exists: a new key replaces the association.
		resource.TestStep{
			PreConfig:        device.ResetRequests,
			Config:           configuration("uplink-ca", "", ""),
			ConfigVariables:  key(otherTestKey),
			ConfigPlanChecks: expectAction(address, plancheck.ResourceActionReplace),
			Check: resource.ComposeAggregateTestCheckFunc(
				acctest.CheckDevice(association("uplink-ca", stored("uplink-ca", otherTestKey, nil))),
				acctest.CheckRequestCount(device, http.MethodDelete, "/v0/configuration/macsec/connectivity-associations/uplink-ca", 1),
				acctest.CheckRequestCount(device, http.MethodPost, "/v0/configuration/macsec/connectivity-associations", 1),
			),
		},
		resource.TestStep{
			Config:           configuration("uplink-ca", `parity = "ODD"`, ""),
			ConfigVariables:  key(otherTestKey),
			ConfigPlanChecks: expectAction(address, plancheck.ResourceActionReplace),
			Check: resource.ComposeAggregateTestCheckFunc(
				acctest.CheckDevice(association("uplink-ca", stored("uplink-ca", otherTestKey, "ODD"))),
				resource.TestCheckResourceAttr(address, "key.parity", "ODD"),
			),
		},
		resource.TestStep{
			PreConfig:        func() { device.DeleteMacsecAssociation("uplink-ca") }, // drift
			Config:           configuration("uplink-ca", `parity = "ODD"`, ""),
			ConfigVariables:  key(otherTestKey),
			ConfigPlanChecks: expectAction(address, plancheck.ResourceActionCreate),
			Check:            acctest.CheckDevice(association("uplink-ca", stored("uplink-ca", otherTestKey, "ODD"))),
		},
		resource.TestStep{
			Config:           configuration("access-ca", "", ""),
			ConfigVariables:  key(testKey),
			ConfigPlanChecks: expectAction(address, plancheck.ResourceActionReplace),
			Check: acctest.CheckDevice(all(
				association("uplink-ca", nil),
				association("access-ca", stored("access-ca", testKey, nil)),
			)),
		},
	)
}

// TestAccMacsecConnectivityAssociationImport: after an import the key is
// empty in the state. With ignore_changes nothing is planned; without, the
// association is replaced.
func TestAccMacsecConnectivityAssociationImport(t *testing.T) {
	device := fakedevice.New(t)
	device.SetMacsecAssociation("access-ca", testKey)
	const address = "fe_macsec_connectivity_association.uplink"
	value := func() any {
		found, _ := device.MacsecAssociation("access-ca")
		return found["value"]
	}
	configuration := func(lifecycle string) string {
		return acctest.ProviderConfig(device) + fmt.Sprintf(`
resource "fe_macsec_connectivity_association" "uplink" {
  name = "access-ca"
  key = {
    value = var.macsec_uplink_key
  }
  %s
}

variable "macsec_uplink_key" {
  type      = string
  sensitive = true
}
`, lifecycle)
	}
	variables := config.Variables{"macsec_uplink_key": config.StringVariable(otherTestKey)}
	const ignoreKey = "lifecycle {\n    ignore_changes = [key]\n  }"
	testCase(t, want("the key of access-ca", value, nil),
		resource.TestStep{
			ResourceName: address, ImportState: true, ImportStateId: "access-ca", ImportStatePersist: true,
			Config: configuration(ignoreKey), ConfigVariables: variables,
		},
		resource.TestStep{
			Config:           configuration(ignoreKey),
			ConfigVariables:  variables,
			ConfigPlanChecks: emptyPlan,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckNoResourceAttr(address, "key.value"),
				acctest.CheckDevice(want("the key of access-ca", value, any(testKey))),
			),
		},
		resource.TestStep{
			Config:           configuration(""),
			ConfigVariables:  variables,
			ConfigPlanChecks: expectAction(address, plancheck.ResourceActionReplace),
			Check:            acctest.CheckDevice(want("the key of access-ca", value, any(otherTestKey))),
		},
	)
}

func TestAccMacsecConnectivityAssociationErrors(t *testing.T) {
	device := fakedevice.New(t)
	configuration := func(name, key string) string {
		return acctest.ProviderConfig(device) + fmt.Sprintf("resource \"fe_macsec_connectivity_association\" \"this\" {\n  name = %q\n  key = {\n    %s\n  }\n}\n", name, key)
	}
	value := fmt.Sprintf("value = %q", testKey)
	testCase(t, func() error { return nil },
		resource.TestStep{PlanOnly: true, Config: configuration("abcd", value), ExpectError: regexp.MustCompile(`between 5 and 32`)},
		resource.TestStep{PlanOnly: true, Config: configuration(strings.Repeat("n", 33), value), ExpectError: regexp.MustCompile(`between 5 and 32`)},
		resource.TestStep{PlanOnly: true, Config: configuration("uplink-ca", `value = ""`), ExpectError: regexp.MustCompile(`string length must be at least 1`)},
		resource.TestStep{PlanOnly: true, Config: configuration("uplink-ca", value+"\n    parity = \"BOTH\""), ExpectError: regexp.MustCompile(`value must be one of`)},
		resource.TestStep{PlanOnly: true, Config: configuration("uplink-ca", `parity = "ODD"`), ExpectError: regexp.MustCompile(`"value" is required`)},
		// The license error of the device is passed through.
		resource.TestStep{PreConfig: func() { device.SetMacsecLicense(false) }, Config: configuration("uplink-ca", value), ExpectError: licenseError},
	)
}

// TestAccMacsecConnectivityAssociationKeyInError: a device that quotes the
// key it refuses must not get the key into the diagnostic.
func TestAccMacsecConnectivityAssociationKeyInError(t *testing.T) {
	device := fakedevice.New(t)
	device.SetMacsecEchoKeyInErrors(true)
	configuration := acctest.ProviderConfig(device) + fmt.Sprintf(
		"resource \"fe_macsec_connectivity_association\" \"this\" {\n  name = \"uplink-ca\"\n  key = {\n    value = %q\n  }\n}\n", testKey)
	// The message with the key removed; a message with the key in it does
	// not match, since the key is where the mask has to be.
	masked := regexp.MustCompile(`\(HTTP 422\):\s+Invalid\s+key\s+value\s+'\*\*\*'`)
	if masked.MatchString("(HTTP 422): Invalid key value '" + testKey + "'") {
		t.Fatal("the pattern must not match an unmasked message")
	}
	testCase(t, func() error { return nil },
		resource.TestStep{Config: configuration, ExpectError: masked},
	)
	// The device did get the key: the request is unchanged.
	sent := bodies(device, http.MethodPost, "/v0/configuration/macsec/connectivity-associations")
	if len(sent) == 0 || !strings.Contains(sent[0], testKey) {
		t.Fatalf("the create request did not carry the key: %q", sent)
	}
}

func TestAccMacsecMkaProfileLifecycle(t *testing.T) {
	device := fakedevice.New(t)
	const (
		address  = "fe_macsec_mka_profile.uplink"
		endpoint = "/v0/configuration/macsec/mka/profiles/1"
	)
	profile := func(id int64, name string, sci bool, offset string, replay bool, window int64) func() error {
		return want(fmt.Sprintf("MKA profile %d", id), func() map[string]any {
			found, _ := device.MacsecProfile(id)
			return found
		}, map[string]any{"id": id, "name": name, "cipherSuite": "GCM_AES_128", "includeSCIEnabled": sci, "offsetValue": offset,
			"replayProtectEnabled": replay, "replayProtectWindow": window})
	}
	gone := func(id int64) func() error {
		return want(fmt.Sprintf("MKA profile %d exists", id), func() bool {
			_, exists := device.MacsecProfile(id)
			return exists
		}, false)
	}
	configuration := func(id int, name, settings string) string {
		return acctest.ProviderConfig(device) + fmt.Sprintf("resource \"fe_macsec_mka_profile\" \"uplink\" {\n  id = %d\n  name = %q\n%s\n}\n", id, name, settings)
	}
	const changed = "  offset_value = \"IPv4_OFFSET\"\n  replay_protect_window = 50"
	testCase(t, all(gone(1), gone(7)),
		resource.TestStep{
			Config: acctest.ProviderConfig(device) + acctest.Example(t, "resources/fe_macsec_mka_profile/resource.tf"),
			Check: resource.ComposeAggregateTestCheckFunc(
				acctest.CheckDevice(profile(1, "uplink", true, "NONE", true, 100)),
				// Settings left out are read from the device.
				resource.TestCheckResourceAttr(address, "include_sci_enabled", "true"),
				resource.TestCheckResourceAttr(address, "offset_value", "NONE"),
				resource.TestCheckResourceAttr(address, "cipher_suite", "GCM_AES_128"),
				resource.TestCheckResourceAttr(address, "ports.#", "0"),
			),
		},
		resource.TestStep{ResourceName: address, ImportState: true, ImportStateId: "1", ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "id"},
		// Only the changed settings are sent; left out settings are kept.
		resource.TestStep{
			PreConfig:        device.ResetRequests,
			Config:           configuration(1, "uplink", changed),
			ConfigPlanChecks: expectAction(address, plancheck.ResourceActionUpdate),
			Check: resource.ComposeAggregateTestCheckFunc(
				acctest.CheckDevice(profile(1, "uplink", true, "IPv4_OFFSET", true, 50)),
				acctest.CheckDevice(want("update requests", func() []string { return bodies(device, http.MethodPatch, endpoint) },
					[]string{`{"offsetValue":"IPv4_OFFSET","replayProtectWindow":50}`})),
			),
		},
		resource.TestStep{
			PreConfig: func() { // drift
				device.SetMacsecProfile(1, "", map[string]any{"replayProtectWindow": int64(5), "includeSCIEnabled": false})
			},
			Config:           configuration(1, "uplink", changed),
			ConfigPlanChecks: expectAction(address, plancheck.ResourceActionUpdate),
			// include_sci_enabled is not configured: its new value is kept.
			Check: acctest.CheckDevice(profile(1, "uplink", false, "IPv4_OFFSET", true, 50)),
		},
		resource.TestStep{
			PreConfig:        func() { device.DeleteMacsecProfile(1) }, // drift
			Config:           configuration(1, "uplink", changed),
			ConfigPlanChecks: expectAction(address, plancheck.ResourceActionCreate),
			Check:            acctest.CheckDevice(profile(1, "uplink", true, "IPv4_OFFSET", false, 50)),
		},
		// The name and the ID cannot be changed on the device.
		resource.TestStep{
			PreConfig:        device.ResetRequests,
			Config:           configuration(1, "core", changed),
			ConfigPlanChecks: expectAction(address, plancheck.ResourceActionReplace),
			Check: resource.ComposeAggregateTestCheckFunc(
				acctest.CheckDevice(profile(1, "core", true, "IPv4_OFFSET", false, 50)),
				acctest.CheckRequestCount(device, http.MethodPatch, endpoint, 0),
			),
		},
		resource.TestStep{
			Config:           configuration(7, "core", "  replay_protect_window = 0"),
			ConfigPlanChecks: expectAction(address, plancheck.ResourceActionReplace),
			Check:            acctest.CheckDevice(all(gone(1), profile(7, "core", true, "NONE", false, 0))),
		},
	)
}

func TestAccMacsecMkaProfileErrors(t *testing.T) {
	device := fakedevice.New(t)
	configuration := func(id int, name, settings string) string {
		return acctest.ProviderConfig(device) + fmt.Sprintf("resource \"fe_macsec_mka_profile\" \"this\" {\n  id = %d\n  name = %q\n  %s\n}\n", id, name, settings)
	}
	testCase(t, func() error { return nil },
		resource.TestStep{PlanOnly: true, Config: configuration(1, "p1", "replay_protect_window = 3"), ExpectError: regexp.MustCompile(`replay_protect_window`)},
		resource.TestStep{PlanOnly: true, Config: configuration(1, "p1", "replay_protect_window = 501"), ExpectError: regexp.MustCompile(`replay_protect_window`)},
		resource.TestStep{PlanOnly: true, Config: configuration(513, "p1", ""), ExpectError: regexp.MustCompile(`between 1 and 512`)},
		resource.TestStep{PlanOnly: true, Config: configuration(0, "p1", ""), ExpectError: regexp.MustCompile(`between 1 and 512`)},
		resource.TestStep{PlanOnly: true, Config: configuration(1, strings.Repeat("n", 17), ""), ExpectError: regexp.MustCompile(`between 1 and 16`)},
		resource.TestStep{PlanOnly: true, Config: configuration(1, "p1", `offset_value = "IPv5_OFFSET"`), ExpectError: regexp.MustCompile(`value must be one of`)},
		// The device refuses cipherSuite in a profile: it is read-only here.
		resource.TestStep{PlanOnly: true, Config: configuration(1, "p1", `cipher_suite = "GCM_AES_256"`), ExpectError: regexp.MustCompile(`(?i)read-only`)},
		resource.TestStep{PreConfig: func() { device.SetMacsecLicense(false) }, Config: configuration(1, "p1", ""), ExpectError: licenseError},
	)
}

func TestAccMacsecPortLifecycle(t *testing.T) {
	device := fakedevice.New(t)
	const (
		static   = "fe_macsec_port.static"
		mka      = "fe_macsec_port.mka"
		endpoint = "/v0/configuration/macsec/ports/1:1"
	)
	port := func(name string, expected map[string]any) func() error {
		return want("MACsec of port "+name, func() map[string]any { return device.MacsecPort(name) }, expected)
	}
	staticPort := func(enabled, encryption bool, suite string) map[string]any {
		return map[string]any{"macsecType": "STATIC", "connectivityAssociation": "core-ca", "enabled": enabled,
			"encryptionEnabled": encryption, "cipherSuite": suite, "offsetValue": "NONE"}
	}
	mkaPort := func(priority int64) map[string]any {
		return map[string]any{"macsecType": "MKA", "connectivityAssociation": "core-ca", "mkaProfile": "core",
			"mkaEnabled": true, "actorPriority": priority, "cipherSuite": "GCM_AES_128"}
	}
	none := map[string]any{}
	gone := want("MACsec objects left on the device", func() []bool {
		_, association := device.MacsecAssociation("core-ca")
		_, profile := device.MacsecProfile(2)
		return []bool{association, profile}
	}, []bool{false, false})
	variables := config.Variables{"macsec_core_key": config.StringVariable(testKey)}
	// The example without its two port resources.
	example := acctest.Example(t, "resources/fe_macsec_port/resource.tf")
	start, end := strings.Index(example, "# Static keys"), strings.Index(example, "# The pre-shared key")
	if start < 0 || end < start {
		t.Fatal("the fe_macsec_port example changed: adjust this test")
	}
	base := acctest.ProviderConfig(device) + example[:start] + example[end:]
	configuration := func(resources string) string { return base + resources }
	const (
		references = "  connectivity_association = fe_macsec_connectivity_association.core.name\n"
		staticOff  = "resource \"fe_macsec_port\" \"static\" {\n  port = \"1:1\"\n  macsec_type = \"STATIC\"\n" + references + "  enabled = false\n}\n"
		asMka      = "resource \"fe_macsec_port\" \"static\" {\n  port = \"%s\"\n  macsec_type = \"MKA\"\n" + references +
			"  mka_profile = fe_macsec_mka_profile.core.name\n  mka_enabled = true\n}\n"
	)
	// The device refuses to delete an association or a profile that a port
	// uses: destroy only succeeds if the ports are released first.
	testCase(t, all(port("1:1", none), port("1:2", none), port("1:3", none), gone),
		resource.TestStep{
			Config:          acctest.ProviderConfig(device) + example,
			ConfigVariables: variables,
			Check: resource.ComposeAggregateTestCheckFunc(
				acctest.CheckDevice(port("1:1", staticPort(true, true, "GCM_AES_256"))),
				acctest.CheckDevice(port("1:2", mkaPort(32))),
				// Settings left out are read from the device; those of the other type are null.
				resource.TestCheckResourceAttr(static, "offset_value", "NONE"),
				resource.TestCheckNoResourceAttr(static, "mka_enabled"),
				resource.TestCheckNoResourceAttr(static, "actor_priority"),
				resource.TestCheckResourceAttr(mka, "cipher_suite", "GCM_AES_128"),
				resource.TestCheckNoResourceAttr(mka, "enabled"),
				resource.TestCheckNoResourceAttr(mka, "offset_value"),
			),
		},
		resource.TestStep{Config: acctest.ProviderConfig(device) + example, ConfigVariables: variables, ConfigPlanChecks: emptyPlan},
		resource.TestStep{ResourceName: static, ImportState: true, ImportStateId: "1:1", ConfigVariables: variables, ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "port"},
		resource.TestStep{ResourceName: mka, ImportState: true, ImportStateId: "1:2", ConfigVariables: variables, ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "port"},
		// PUT replaces every setting, so the settings left out of the
		// configuration are sent with their value from the state.
		resource.TestStep{
			PreConfig:        device.ResetRequests,
			Config:           configuration(staticOff),
			ConfigVariables:  variables,
			ConfigPlanChecks: expectAction(static, plancheck.ResourceActionUpdate),
			Check: resource.ComposeAggregateTestCheckFunc(
				acctest.CheckDevice(port("1:1", staticPort(false, true, "GCM_AES_256"))),
				acctest.CheckDevice(port("1:2", none)), // the MKA port was removed from the configuration
				acctest.CheckDevice(want("update requests", func() []string { return bodies(device, http.MethodPut, endpoint) }, []string{
					`{"macsecType":"STATIC","connectivityAssociation":"core-ca","cipherSuite":"GCM_AES_256","enabled":false,"encryptionEnabled":true,"offsetValue":"NONE"}`,
				})),
			),
		},
		// Drift: the MACsec settings were removed from the port, which reads as {}.
		resource.TestStep{
			PreConfig:        func() { device.SetMacsecPort("1:1", nil) },
			Config:           configuration(staticOff),
			ConfigVariables:  variables,
			ConfigPlanChecks: expectAction(static, plancheck.ResourceActionUpdate),
			Check:            acctest.CheckDevice(port("1:1", staticPort(false, false, "GCM_AES_128"))),
		},
		resource.TestStep{
			PreConfig: func() { // drift of one setting
				device.SetMacsecPort("1:1", staticPort(true, false, "GCM_AES_128"))
			},
			Config:           configuration(staticOff),
			ConfigVariables:  variables,
			ConfigPlanChecks: expectAction(static, plancheck.ResourceActionUpdate),
			Check:            acctest.CheckDevice(port("1:1", staticPort(false, false, "GCM_AES_128"))),
		},
		// Another type replaces the resource: the old type is disabled first.
		resource.TestStep{
			PreConfig:        device.ResetRequests,
			Config:           configuration(fmt.Sprintf(asMka, "1:1")),
			ConfigVariables:  variables,
			ConfigPlanChecks: expectAction(static, plancheck.ResourceActionReplace),
			Check: resource.ComposeAggregateTestCheckFunc(
				acctest.CheckDevice(port("1:1", mkaPort(16))),
				acctest.CheckDevice(want("replacement requests", func() []string { return bodies(device, http.MethodPut, endpoint) }, []string{
					`{"macsecType":"STATIC","enabled":false}`,
					`{"macsecType":"MKA","connectivityAssociation":"core-ca","mkaProfile":"core","mkaEnabled":true}`,
				})),
				resource.TestCheckResourceAttr(static, "actor_priority", "16"),
				resource.TestCheckNoResourceAttr(static, "enabled"),
			),
		},
		resource.TestStep{
			Config:           configuration(fmt.Sprintf(asMka, "1:3")),
			ConfigVariables:  variables,
			ConfigPlanChecks: expectAction(static, plancheck.ResourceActionReplace),
			Check:            acctest.CheckDevice(all(port("1:1", none), port("1:3", mkaPort(16)))),
		},
	)
}

func TestAccMacsecPortErrors(t *testing.T) {
	device := fakedevice.New(t)
	configuration := func(port, macsecType, settings string) string {
		return acctest.ProviderConfig(device) + fmt.Sprintf("resource \"fe_macsec_port\" \"this\" {\n  port = %q\n  macsec_type = %q\n  %s\n}\n", port, macsecType, settings)
	}
	otherType := regexp.MustCompile(`Setting of the other MACsec type`)
	testCase(t, func() error { return nil },
		resource.TestStep{PlanOnly: true, Config: configuration("1:1", "STATIC", "mka_enabled = false"), ExpectError: otherType},
		resource.TestStep{PlanOnly: true, Config: configuration("1:1", "STATIC", `mka_profile = "core"`), ExpectError: otherType},
		resource.TestStep{PlanOnly: true, Config: configuration("1:1", "STATIC", "actor_priority = 16"), ExpectError: otherType},
		resource.TestStep{PlanOnly: true, Config: configuration("1:1", "MKA", "enabled = true"), ExpectError: otherType},
		resource.TestStep{PlanOnly: true, Config: configuration("1:1", "MKA", "encryption_enabled = true"), ExpectError: otherType},
		resource.TestStep{PlanOnly: true, Config: configuration("1:1", "MKA", `offset_value = "NONE"`), ExpectError: otherType},
		resource.TestStep{PlanOnly: true, Config: configuration("1:1", "AUTO", ""), ExpectError: regexp.MustCompile(`value must be one of`)},
		resource.TestStep{PlanOnly: true, Config: configuration("1:1", "MKA", "actor_priority = 256"), ExpectError: regexp.MustCompile(`between 0 and 255`)},
		resource.TestStep{PlanOnly: true, Config: configuration("1:1", "STATIC", `cipher_suite = "GCM_AES_512"`), ExpectError: regexp.MustCompile(`value must be one of`)},
		resource.TestStep{PlanOnly: true, Config: configuration("1/1", "STATIC", ""), ExpectError: regexp.MustCompile(`must be a port name`)},
		resource.TestStep{Config: configuration("1:99", "STATIC", "enabled = false"), ExpectError: regexp.MustCompile(`1:99\s+does\s+not\s+exist`)},
	)
}

// TestAccMacsecPortWithoutLicense repeats what was measured on the switch
// without license: disabling MACsec on a port without settings is accepted
// and the port keeps reading as {}, which must not leave a difference;
// assigning a connectivity association is refused.
func TestAccMacsecPortWithoutLicense(t *testing.T) {
	device := fakedevice.New(t)
	device.SetMacsecLicense(false)
	const address = "fe_macsec_port.this"
	configuration := func(macsecType, settings string) string {
		return acctest.ProviderConfig(device) + fmt.Sprintf("resource \"fe_macsec_port\" \"this\" {\n  port = \"1:21\"\n  macsec_type = %q\n  %s\n}\n", macsecType, settings)
	}
	unconfigured := want("MACsec of port 1:21", func() map[string]any { return device.MacsecPort("1:21") }, map[string]any{})
	testCase(t, unconfigured,
		resource.TestStep{
			Config: configuration("STATIC", "enabled = false"),
			Check: resource.ComposeAggregateTestCheckFunc(
				acctest.CheckDevice(unconfigured),
				resource.TestCheckResourceAttr(address, "enabled", "false"),
				resource.TestCheckNoResourceAttr(address, "cipher_suite"),
			),
		},
		resource.TestStep{Config: configuration("STATIC", "enabled = false"), ConfigPlanChecks: emptyPlan},
		resource.TestStep{
			Config:           configuration("MKA", ""),
			ConfigPlanChecks: expectAction(address, plancheck.ResourceActionReplace),
			Check:            resource.TestCheckResourceAttr(address, "mka_enabled", "false"),
		},
		resource.TestStep{Config: configuration("MKA", `connectivity_association = "uplink-ca"`), ExpectError: licenseError},
	)
}

// TestAccMacsecPortImportWithoutSettings: a port without MACsec settings
// reads as {} and has no type after an import. The next apply sets the type
// in place: there is nothing to replace, and no request to disable anything.
func TestAccMacsecPortImportWithoutSettings(t *testing.T) {
	device := fakedevice.New(t)
	const (
		address       = "fe_macsec_port.this"
		configuration = "resource \"fe_macsec_port\" \"this\" {\n  port = \"1:21\"\n  macsec_type = \"STATIC\"\n  enabled = false\n}\n"
	)
	testCase(t, func() error { return nil },
		resource.TestStep{
			ResourceName: address, ImportState: true, ImportStateId: "1:21", ImportStatePersist: true,
			Config: acctest.ProviderConfig(device) + configuration,
		},
		resource.TestStep{
			PreConfig:        device.ResetRequests,
			Config:           acctest.ProviderConfig(device) + configuration,
			ConfigPlanChecks: expectAction(address, plancheck.ResourceActionUpdate),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(address, "macsec_type", "STATIC"),
				resource.TestCheckResourceAttr(address, "enabled", "false"),
				acctest.CheckDevice(want("requests", func() []string { return bodies(device, http.MethodPut, "/v0/configuration/macsec/ports/1:21") },
					[]string{`{"macsecType":"STATIC","enabled":false}`})),
			),
		},
	)
}

// TestAccMacsecPortDestroyChecked: the request that disables MACsec on a
// port is accepted, but whether it releases the connectivity association and
// the profile of a configured port is not known. If the port still reports
// them, destroy fails and the resource stays in the state.
func TestAccMacsecPortDestroyChecked(t *testing.T) {
	device := fakedevice.New(t)
	const address = "fe_macsec_port.mka"
	variables := config.Variables{"macsec_core_key": config.StringVariable(testKey)}
	configuration := acctest.ProviderConfig(device) + acctest.Example(t, "resources/fe_macsec_port/resource.tf")
	released := want("ports that still have MACsec settings", func() []int {
		return []int{len(device.MacsecPort("1:1")), len(device.MacsecPort("1:2"))}
	}, []int{0, 0})
	testCase(t, released,
		resource.TestStep{Config: configuration, ConfigVariables: variables},
		resource.TestStep{
			PreConfig:       func() { device.SetMacsecKeepOnDisable(true) },
			Config:          configuration,
			ConfigVariables: variables,
			Destroy:         true,
			ExpectError:     message("but the port still uses connectivity association core-ca and MKA profile core"),
		},
		// The ports are still in the state and unchanged on the device, and
		// nothing they use was deleted.
		resource.TestStep{
			Config:           configuration,
			ConfigVariables:  variables,
			ConfigPlanChecks: emptyPlan,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(address, "mka_profile", "core"),
				resource.TestCheckResourceAttr("fe_macsec_port.static", "connectivity_association", "core-ca"),
				acctest.CheckDevice(want("objects in use still exist", func() []bool {
					_, association := device.MacsecAssociation("core-ca")
					_, profile := device.MacsecProfile(2)
					return []bool{association, profile}
				}, []bool{true, true})),
				func(*terraform.State) error { device.SetMacsecKeepOnDisable(false); return nil },
			),
		},
	)
}
