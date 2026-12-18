// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package macsec_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	acctest "terraform-provider-fe/internal/acceptance_tests"
	fakedevice "terraform-provider-fe/internal/acceptance_tests/fake_device"
)

func names(ports ...string) knownvalue.Check {
	checks := make([]knownvalue.Check, len(ports))
	for index, port := range ports {
		checks[index] = knownvalue.StringExact(port)
	}
	return knownvalue.TupleExact(checks)
}

// noKeyInState fails if any attribute in the state holds the key, or the
// mask the simulated device returns in its place.
func noKeyInState(state *terraform.State) error {
	for _, module := range state.Modules {
		for address, instance := range module.Resources {
			for name, value := range instance.Primary.Attributes {
				if strings.Contains(value, testKey) || value == "****" || strings.Contains(name, "key.value") {
					return fmt.Errorf("%s.%s holds a key", address, name)
				}
			}
		}
	}
	return nil
}

func TestAccMacsecDataSources(t *testing.T) {
	device := fakedevice.New(t)
	// The worst case: the device returns the keys in clear text. Without
	// this the check that no key reaches the state could not fail.
	device.SetMacsecClearKeys(true)
	config := acctest.ProviderConfig(device) +
		acctest.Example(t, "data-sources/fe_macsec/data-source.tf") +
		acctest.Example(t, "data-sources/fe_macsec_ports_state/data-source.tf")
	const (
		macsec = "data.fe_macsec.this"
		state  = "data.fe_macsec_ports_state.this"
	)
	configured := func() {
		device.SetMacsecAssociation("uplink-ca", testKey)
		device.SetMacsecProfile(1, "uplink", map[string]any{"replayProtectEnabled": true, "replayProtectWindow": int64(100)})
		device.SetMacsecPort("1:1", map[string]any{"macsecType": "STATIC", "connectivityAssociation": "uplink-ca", "enabled": true,
			"encryptionEnabled": true, "cipherSuite": "GCM_AES_256", "offsetValue": "NONE"})
		device.SetMacsecPort("1:2", map[string]any{"macsecType": "MKA", "connectivityAssociation": "uplink-ca", "mkaProfile": "uplink",
			"mkaEnabled": true, "actorPriority": int64(32), "cipherSuite": "GCM_AES_128"})
		device.SetMacsecPortState("1:1", "PENDING", 0, 0)
		device.SetMacsecPortState("1:2", "SECURED", 7, 9)
	}
	securedPort := statecheck.ExpectKnownValue(state, tfjsonpath.New("macsec_ports_state"), knownvalue.SetPartial([]knownvalue.Check{
		knownvalue.ObjectExact(map[string]knownvalue.Check{
			"port": knownvalue.StringExact("1:2"), "status": knownvalue.StringExact("SECURED"),
			"rx_sc_ok_pkts": knownvalue.Int64Exact(7), "tx_sc_encrypted_pkts": knownvalue.Int64Exact(9),
		}),
		// A port without active MACsec has no status.
		knownvalue.ObjectExact(map[string]knownvalue.Check{
			"port": knownvalue.StringExact("1:3"), "status": knownvalue.Null(),
			"rx_sc_ok_pkts": knownvalue.Int64Exact(0), "tx_sc_encrypted_pkts": knownvalue.Int64Exact(0),
		}),
	}))
	testCase(t, func() error { return nil },
		// What the measured switch returns: no MACsec configuration.
		resource.TestStep{
			Config: config,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(macsec, "enabled", "true"),
				resource.TestCheckResourceAttr(macsec, "connectivity_associations.#", "0"),
				resource.TestCheckResourceAttr(macsec, "mka_profiles.#", "0"),
				resource.TestCheckResourceAttr(macsec, "ports.#", "48"),
				resource.TestCheckResourceAttr(macsec, "ports.4.port", "1:5"),
				resource.TestCheckNoResourceAttr(macsec, "ports.4.macsec_type"),
				resource.TestCheckNoResourceAttr(macsec, "ports.4.enabled"),
				resource.TestCheckResourceAttr(state, "macsec_ports_state.#", "48"),
				resource.TestCheckOutput("macsec_enabled", "true"),
			),
			ConfigStateChecks: []statecheck.StateCheck{ // the outputs of the documented examples
				statecheck.ExpectKnownOutputValue("macsec_ports", names()),
				statecheck.ExpectKnownOutputValue("macsec_secured_ports", names()),
			},
		},
		resource.TestStep{
			PreConfig: configured,
			Config:    config,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(macsec, "connectivity_associations.#", "1"),
				resource.TestCheckResourceAttr(macsec, "connectivity_associations.0.name", "uplink-ca"),
				resource.TestCheckResourceAttr(macsec, "connectivity_associations.0.ports.#", "2"),
				resource.TestCheckResourceAttr(macsec, "connectivity_associations.0.ports.1", "1:2"),
				resource.TestCheckNoResourceAttr(macsec, "connectivity_associations.0.key.parity"),
				noKeyInState,
				resource.TestCheckResourceAttr(macsec, "mka_profiles.#", "1"),
				resource.TestCheckResourceAttr(macsec, "mka_profiles.0.id", "1"),
				resource.TestCheckResourceAttr(macsec, "mka_profiles.0.name", "uplink"),
				resource.TestCheckResourceAttr(macsec, "mka_profiles.0.cipher_suite", "GCM_AES_128"),
				resource.TestCheckResourceAttr(macsec, "mka_profiles.0.include_sci_enabled", "true"),
				resource.TestCheckResourceAttr(macsec, "mka_profiles.0.offset_value", "NONE"),
				resource.TestCheckResourceAttr(macsec, "mka_profiles.0.replay_protect_enabled", "true"),
				resource.TestCheckResourceAttr(macsec, "mka_profiles.0.replay_protect_window", "100"),
				resource.TestCheckResourceAttr(macsec, "mka_profiles.0.ports.0", "1:2"),
				resource.TestCheckResourceAttr(macsec, "ports.#", "48"),
				resource.TestCheckResourceAttr(macsec, "ports.0.port", "1:1"),
				resource.TestCheckResourceAttr(macsec, "ports.0.macsec_type", "STATIC"),
				resource.TestCheckResourceAttr(macsec, "ports.0.connectivity_association", "uplink-ca"),
				resource.TestCheckResourceAttr(macsec, "ports.0.enabled", "true"),
				resource.TestCheckResourceAttr(macsec, "ports.0.encryption_enabled", "true"),
				resource.TestCheckResourceAttr(macsec, "ports.0.cipher_suite", "GCM_AES_256"),
				resource.TestCheckResourceAttr(macsec, "ports.0.offset_value", "NONE"),
				resource.TestCheckNoResourceAttr(macsec, "ports.0.mka_enabled"),
				resource.TestCheckResourceAttr(macsec, "ports.1.macsec_type", "MKA"),
				resource.TestCheckResourceAttr(macsec, "ports.1.mka_profile", "uplink"),
				resource.TestCheckResourceAttr(macsec, "ports.1.mka_enabled", "true"),
				resource.TestCheckResourceAttr(macsec, "ports.1.actor_priority", "32"),
				resource.TestCheckNoResourceAttr(macsec, "ports.1.enabled"),
				resource.TestCheckNoResourceAttr(macsec, "ports.2.macsec_type"),
				resource.TestCheckResourceAttr(state, "macsec_ports_state.#", "48"),
			),
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownOutputValue("macsec_ports", names("1:1", "1:2")),
				statecheck.ExpectKnownOutputValue("macsec_secured_ports", names("1:2")),
				securedPort,
			},
		},
	)
}
