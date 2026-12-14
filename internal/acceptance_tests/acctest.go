// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

// Package acctest holds what every acceptance test needs: the provider
// factories, the pre-check, a provider block for the simulated device in
// fake_device, and checks against that device. The acceptance tests run the
// terraform CLI and run only with TF_ACC=1:
//
//	TF_ACC=1 go test -run '^TestAcc' ./internal/...
//
// The tests of one resource live next to it (for example
// internal/provider/lag/lag_resource_acc_test.go); the tests here cover the
// provider itself. Tests against real switches live in the separate lab test
// repository.
package acctest

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	fakedevice "terraform-provider-fe/internal/acceptance_tests/fake_device"
	"terraform-provider-fe/internal/provider"
)

// ProtoV6ProviderFactories is used to instantiate a provider during acceptance testing.
// The factory function is called for each Terraform CLI command to create a provider
// server that the CLI can connect to and interact with.
var ProtoV6ProviderFactories = map[string]func() (tfprotov6.ProviderServer, error){
	"fe": providerserver.NewProtocol6WithError(provider.New("test")()),
}

// PreCheck clears every FE_* environment variable: the acceptance tests
// configure the provider explicitly for the simulated device, and a variable
// from the developer's shell (for example FE_TOKEN or FE_TOKEN_TTL) would
// change that. All of them are cleared, not a list, so a new setting cannot
// be missed.
func PreCheck(t *testing.T) {
	t.Helper()
	for _, entry := range os.Environ() {
		if name, _, _ := strings.Cut(entry, "="); strings.HasPrefix(name, "FE_") {
			t.Setenv(name, "")
		}
	}
}

// ProviderConfig returns a provider block for the simulated device. It
// trusts the device certificate through ca_cert, as a production setup with a
// private CA would.
func ProviderConfig(device *fakedevice.Device) string {
	return ProviderConfigWithTLS(device, fakedevice.Password, fmt.Sprintf("ca_cert = %q", device.CACertPEM()))
}

// ProviderConfigWithPassword returns a provider block with another password.
func ProviderConfigWithPassword(device *fakedevice.Device, password string) string {
	return ProviderConfigWithTLS(device, password, fmt.Sprintf("ca_cert = %q", device.CACertPEM()))
}

// ProviderConfigWithTLS returns a provider block with the given TLS setting
// line (ca_cert, insecure, or nothing).
func ProviderConfigWithTLS(device *fakedevice.Device, password, tlsSetting string) string {
	return fmt.Sprintf(`
provider "fe" {
  host     = %q
  username = %q
  password = %q
  retries  = 1
  %s
}
`, device.URL(), fakedevice.Username, password, tlsSetting)
}

// CheckDevice adapts a check of the simulated device to a TestCheckFunc.
func CheckDevice(check func() error) resource.TestCheckFunc {
	return func(*terraform.State) error {
		return check()
	}
}

// CheckRequestCount compares how many matching requests the step sent; the
// step's PreConfig must call device.ResetRequests.
func CheckRequestCount(device *fakedevice.Device, method, path string, want int) resource.TestCheckFunc {
	return CheckDevice(func() error {
		if got := device.CountRequests(method, path); got != want {
			return fmt.Errorf("%s %s was sent %d times, want %d", method, path, got, want)
		}
		return nil
	})
}

// Example returns an example file from examples/, which the documentation
// shows, for example Example(t, "resources/fe_lag/resource.tf").
func Example(t *testing.T, name string) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate the examples directory")
	}
	content, err := os.ReadFile(filepath.Join(filepath.Dir(thisFile), "..", "..", "examples", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}
