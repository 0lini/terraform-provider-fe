// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package acctest

import (
	"fmt"
	"net/http"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"terraform-provider-fe/internal/provider/client"

	fakedevice "terraform-provider-fe/internal/acceptance_tests/fake_device"
)

// saveConfigProvider returns a provider block for device with extra settings.
func saveConfigProvider(device *fakedevice.Device, settings string) string {
	return ProviderConfigWithTLS(device, fakedevice.Password, fmt.Sprintf("ca_cert = %q\n%s", device.CACertPEM(), settings))
}

func lagConfig(name string) string {
	return fmt.Sprintf(`
resource "fe_lag" "test" {
  id   = "10"
  name = %q
  mode = "STATIC"
}
`, name)
}

// checkPersist compares the save, schedule and cancel requests the step sent
// (its PreConfig must call device.ResetRequests) and checks that no reboot is
// left scheduled.
func checkPersist(device *fakedevice.Device, saves, schedules, cancels int) resource.TestCheckFunc {
	return resource.ComposeAggregateTestCheckFunc(
		CheckRequestCount(device, http.MethodPost, client.SaveConfigPath, saves),
		CheckRequestCount(device, http.MethodPost, client.RebootSchedulePath, schedules),
		CheckRequestCount(device, http.MethodPost, client.RebootCancelPath, cancels),
		CheckDevice(func() error {
			if device.RebootScheduled() {
				return fmt.Errorf("a reboot is still scheduled on the device")
			}
			if device.RebootedAtOnce() {
				return fmt.Errorf("a reboot without delay was asked for")
			}
			return nil
		}),
	)
}

// TestAccSaveConfigRollbackReboot covers save_config with rollback_reboot over
// a resource's life: each change is saved once, inside a scheduled and then
// cancelled reboot; a plan without changes sends nothing; a failed save
// leaves the reboot scheduled and fails the apply; destroy saves too.
func TestAccSaveConfigRollbackReboot(t *testing.T) {
	device := fakedevice.New(t)
	provider := saveConfigProvider(device, "save_config = true\n  rollback_reboot = 10")
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { PreCheck(t) },
		ProtoV6ProviderFactories: ProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			if _, ok := device.LAG("10"); ok {
				return fmt.Errorf("LAG 10 still exists")
			}
			// The last step's apply saved once, the destroy once more.
			return checkPersist(device, 2, 2, 2)(nil)
		},
		Steps: []resource.TestStep{
			{
				PreConfig: device.ResetRequests,
				Config:    provider + lagConfig("first"),
				Check:     checkPersist(device, 1, 1, 1),
			},
			{
				// No changes: no apply, so nothing is saved or scheduled.
				PreConfig: device.ResetRequests,
				Config:    provider + lagConfig("first"),
				Check:     checkPersist(device, 0, 0, 0),
			},
			{
				PreConfig: device.ResetRequests,
				Config:    provider + lagConfig("second"),
				Check:     checkPersist(device, 1, 1, 1),
			},
			{
				// The save fails: the apply fails and the reboot stays
				// scheduled, so a device that is cut off returns to its saved
				// configuration.
				PreConfig: func() {
					device.ResetRequests()
					device.FailNext(http.MethodPost, client.SaveConfigPath, http.StatusInternalServerError, 1)
				},
				Config:      provider + lagConfig("third"),
				ExpectError: regexp.MustCompile(`Configuration not saved, rollback reboot scheduled`),
			},
			{
				PreConfig: func() {
					if !device.RebootScheduled() {
						t.Error("after the failed save, the rollback reboot must still be scheduled")
					}
					if n := device.CountRequests(http.MethodPost, client.RebootCancelPath); n != 0 {
						t.Errorf("after the failed save, cancel was sent %d times, want 0", n)
					}
					device.ResetRequests()
				},
				Config: provider + lagConfig("fourth"),
				Check:  checkPersist(device, 1, 1, 1),
			},
		},
	})
}

// TestAccSaveConfigScheduleFailure checks that no change is sent when the
// rollback reboot cannot be scheduled.
func TestAccSaveConfigScheduleFailure(t *testing.T) {
	device := fakedevice.New(t)
	device.FailNext(http.MethodPost, client.RebootSchedulePath, http.StatusUnprocessableEntity, 1)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { PreCheck(t) },
		ProtoV6ProviderFactories: ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      saveConfigProvider(device, "save_config = true\n  rollback_reboot = 10") + lagConfig("first"),
				ExpectError: regexp.MustCompile(`schedule the rollback reboot, so no change was sent`),
			},
		},
	})
	if n := device.CountRequests(http.MethodPost, "/v0/configuration/lag"); n != 0 {
		t.Errorf("the LAG was created %d times without a scheduled reboot, want 0", n)
	}
	if n := device.CountRequests(http.MethodPost, client.SaveConfigPath); n != 0 {
		t.Errorf("save was sent %d times, want 0", n)
	}
}

// TestAccSaveConfigWithoutRollback saves without scheduling a reboot, and a
// failed save after a create is a warning, not an error: an error would make
// Terraform replace an object that exists.
func TestAccSaveConfigWithoutRollback(t *testing.T) {
	device := fakedevice.New(t)
	provider := saveConfigProvider(device, "save_config = true")
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { PreCheck(t) },
		ProtoV6ProviderFactories: ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					device.ResetRequests()
					device.FailNext(http.MethodPost, client.SaveConfigPath, http.StatusInternalServerError, 1)
				},
				Config: provider + lagConfig("first"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_lag.test", "name", "first"),
					checkPersist(device, 1, 0, 0),
				),
			},
			{
				PreConfig: device.ResetRequests,
				Config:    provider + lagConfig("second"),
				Check:     checkPersist(device, 1, 0, 0),
			},
			{
				// A failed save after an update is an error.
				PreConfig: func() {
					device.ResetRequests()
					device.FailNext(http.MethodPost, client.SaveConfigPath, http.StatusInternalServerError, 1)
				},
				Config:      provider + lagConfig("third"),
				ExpectError: regexp.MustCompile(`Configuration not saved`),
			},
		},
	})
}

// TestAccSaveConfigOff checks the default: nothing is saved or scheduled.
func TestAccSaveConfigOff(t *testing.T) {
	device := fakedevice.New(t)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { PreCheck(t) },
		ProtoV6ProviderFactories: ProtoV6ProviderFactories,
		CheckDestroy:             func(*terraform.State) error { return checkPersist(device, 0, 0, 0)(nil) },
		Steps: []resource.TestStep{
			{Config: ProviderConfig(device) + lagConfig("first"), Check: checkPersist(device, 0, 0, 0)},
			{Config: ProviderConfig(device) + lagConfig("second"), Check: checkPersist(device, 0, 0, 0)},
		},
	})
}
