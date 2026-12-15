// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package acctest

import (
	"encoding/json"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	fakedevice "terraform-provider-fe/internal/acceptance_tests/fake_device"
)

// TestAccProviderPlanDoesNotContactDevice checks lazy login: planning new
// resources needs nothing from the device, so the plan sends no request.
func TestAccProviderPlanDoesNotContactDevice(t *testing.T) {
	device := fakedevice.New(t)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { PreCheck(t) },
		ProtoV6ProviderFactories: ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: ProviderConfig(device) + `
resource "fe_lag" "test" {
  id   = "10"
  mode = "STATIC"
}
`,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
	if requests := device.Requests(); len(requests) != 0 {
		t.Errorf("the plan sent %d requests to the device, want none: %+v", len(requests), requests)
	}
}

// TestAccProviderRejectedCredentials checks that a rejected login is reported
// as an error and nothing else is sent to the device.
func TestAccProviderRejectedCredentials(t *testing.T) {
	device := fakedevice.New(t)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { PreCheck(t) },
		ProtoV6ProviderFactories: ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      ProviderConfigWithPassword(device, "wrong-secret-value") + `data "fe_openapi_state" "this" {}`,
				ExpectError: regexp.MustCompile(`token generate: HTTP 401`),
			},
		},
	})
	for _, request := range device.Requests() {
		if request.Path != "/v0/operation/auth-token/:generate" {
			t.Errorf("unexpected request after a rejected login: %s %s", request.Method, request.Path)
		}
	}
}

func TestAccOpenapiStateDataSource(t *testing.T) {
	device := fakedevice.New(t)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { PreCheck(t) },
		ProtoV6ProviderFactories: ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: ProviderConfig(device) + `data "fe_openapi_state" "this" {}`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.fe_openapi_state.this", "application_version", fakedevice.ApplicationVersion),
					resource.TestCheckResourceAttr("data.fe_openapi_state.this", "schema_version", fakedevice.SchemaVersion),
				),
			},
		},
	})
}

// TestAccProviderTLSVerification checks the device certificate is verified:
// without ca_cert, or with the CA of another device, the connection fails;
// insecure = true skips the check.
func TestAccProviderTLSVerification(t *testing.T) {
	device := fakedevice.New(t)
	other := fakedevice.New(t)
	for name, tc := range map[string]struct {
		tlsSetting string
		err        *regexp.Regexp
	}{
		"system CAs only": {"", regexp.MustCompile(`certificate\s+signed\s+by\s+unknown\s+authority`)},
		"wrong ca_cert":   {fmt.Sprintf("ca_cert = %q", other.CACertPEM()), regexp.MustCompile(`certificate\s+signed\s+by\s+unknown\s+authority`)},
		"insecure":        {"insecure = true", nil},
	} {
		t.Run(name, func(t *testing.T) {
			step := resource.TestStep{
				Config:      ProviderConfigWithTLS(device, fakedevice.Password, tc.tlsSetting) + `data "fe_openapi_state" "this" {}`,
				ExpectError: tc.err,
			}
			if tc.err == nil {
				step.Check = resource.TestCheckResourceAttr("data.fe_openapi_state.this", "schema_version", fakedevice.SchemaVersion)
			}
			resource.Test(t, resource.TestCase{
				PreCheck:                 func() { PreCheck(t) },
				ProtoV6ProviderFactories: ProtoV6ProviderFactories,
				Steps:                    []resource.TestStep{step},
			})
		})
	}
}

// TestAccProviderTokenTTL checks that token_ttl reaches the token exchange,
// and that no ttl is sent without it, so the device default applies.
func TestAccProviderTokenTTL(t *testing.T) {
	for name, tc := range map[string]struct {
		setting string
		want    any // nil: not in the request
	}{
		"device default": {"", nil},
		"set":            {"token_ttl = 600", float64(600)},
	} {
		t.Run(name, func(t *testing.T) {
			device := fakedevice.New(t)
			tls := fmt.Sprintf("ca_cert = %q\n  %s", device.CACertPEM(), tc.setting)
			resource.Test(t, resource.TestCase{
				PreCheck:                 func() { PreCheck(t) },
				ProtoV6ProviderFactories: ProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config: ProviderConfigWithTLS(device, fakedevice.Password, tls) + `data "fe_openapi_state" "this" {}`,
					Check: CheckDevice(func() error {
						logins := 0
						for _, request := range device.Requests() {
							if request.Path != "/v0/operation/auth-token/:generate" {
								continue
							}
							logins++
							var body map[string]any
							if err := json.Unmarshal(request.Body, &body); err != nil {
								return err
							}
							if got, sent := body["ttl"]; sent != (tc.want != nil) || (sent && got != tc.want) {
								return fmt.Errorf("login ttl = %v (sent %v), want %v", got, sent, tc.want)
							}
						}
						if logins == 0 {
							return fmt.Errorf("no login reached the device")
						}
						return nil
					}),
				}},
			})
		})
	}
}

// TestAccProviderTokenTTLWithToken checks that token_ttl is refused with a
// configured token, which the provider does not generate.
func TestAccProviderTokenTTLWithToken(t *testing.T) {
	device := fakedevice.New(t)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { PreCheck(t) },
		ProtoV6ProviderFactories: ProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
provider "fe" {
  host      = %q
  token     = "pre-generated"
  token_ttl = 600
  ca_cert   = %q
}
data "fe_openapi_state" "this" {}
`, device.URL(), device.CACertPEM()),
			ExpectError: regexp.MustCompile(`token_ttl with token`),
		}},
	})
}

// TestAccProviderDebugLevel checks the debug_lvl range: only 1 and 2 are
// accepted. Any other value is refused before a request reaches the device.
func TestAccProviderDebugLevel(t *testing.T) {
	device := fakedevice.New(t)
	config := func(level int) string {
		tls := fmt.Sprintf("ca_cert = %q\n  debug = true\n  debug_lvl = %d", device.CACertPEM(), level)
		return ProviderConfigWithTLS(device, fakedevice.Password, tls) + `data "fe_openapi_state" "this" {}`
	}
	var steps []resource.TestStep
	for _, level := range []int{-1, 0, 3, 4, 100} {
		steps = append(steps, resource.TestStep{
			Config:      config(level),
			ExpectError: regexp.MustCompile(fmt.Sprintf(`(?s)debug_lvl.*between 1 and 2, got: %d`, level)),
		})
	}
	for _, level := range []int{1, 2} {
		steps = append(steps, resource.TestStep{
			PreConfig: func() {
				if requests := device.Requests(); len(requests) != 0 && level == 1 {
					t.Fatalf("a refused debug_lvl sent %d requests to the device", len(requests))
				}
				device.ResetRequests()
			},
			Config: config(level),
			Check: CheckDevice(func() error {
				if len(device.Requests()) == 0 {
					return fmt.Errorf("debug_lvl = %d: no request reached the device", level)
				}
				return nil
			}),
		})
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { PreCheck(t) },
		ProtoV6ProviderFactories: ProtoV6ProviderFactories,
		Steps:                    steps,
	})
}
