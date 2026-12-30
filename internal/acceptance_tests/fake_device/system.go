// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package fakedevice

import (
	"encoding/json"
	"net/http"
)

// The system operations behind save_config and rollback_reboot, as Fabric
// Engine 9.4.0.0 answered them in a lab test (5520 VM, 2026-12-30):
//
//   - config/:save with {} saves the configuration (204); without a body the
//     device answers 400.
//   - reboot/:schedule with {"delay": n} schedules a reboot in n minutes
//     (204). The device accepts 10-360 and answers 422 "Delay must be between
//     10 and 360." otherwise, although the OpenAPI schema allows up to
//     1728000. Without delay it reboots at once.
//   - reboot/:cancel with {} cancels the scheduled reboot (204).
const (
	saveConfigPath     = "/v0/operation/system/config/:save"
	rebootSchedulePath = "/v0/operation/system/reboot/:schedule"
	rebootCancelPath   = "/v0/operation/system/reboot/:cancel"
)

// RebootScheduled reports whether a reboot is scheduled and not cancelled.
func (d *Device) RebootScheduled() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.rebootScheduled
}

// RebootedAtOnce reports whether a reboot was asked for without a delay,
// which reboots a real device at once.
func (d *Device) RebootedAtOnce() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.rebootedAtOnce
}

// routeSystem serves the system operations. The caller holds mu.
func (d *Device) routeSystem(w http.ResponseWriter, method, path string, body []byte) bool {
	if method != http.MethodPost {
		return false
	}
	switch path {
	case saveConfigPath:
		var request struct {
			Name    *string `json:"name"`
			Verbose *bool   `json:"verbose"`
		}
		if len(body) == 0 {
			writeError(w, http.StatusBadRequest, path, "request body is required")
			return true
		}
		if err := decodeStrict(body, &request); err != nil {
			writeError(w, http.StatusBadRequest, path, err.Error())
			return true
		}
		w.WriteHeader(http.StatusNoContent)
	case rebootSchedulePath:
		var request struct {
			Coredump           *bool   `json:"coredump"`
			Delay              *int64  `json:"delay"`
			FactoryDefaultType *string `json:"factoryDefaultType"`
		}
		if err := decodeStrict(body, &request); err != nil {
			writeError(w, http.StatusBadRequest, path, err.Error())
			return true
		}
		if request.Delay == nil {
			d.rebootedAtOnce = true
			w.WriteHeader(http.StatusNoContent)
			return true
		}
		if *request.Delay < 10 || *request.Delay > 360 {
			writeError(w, http.StatusUnprocessableEntity, path, "Delay must be between 10 and 360.")
			return true
		}
		d.rebootScheduled = true
		w.WriteHeader(http.StatusNoContent)
	case rebootCancelPath:
		var request map[string]json.RawMessage
		if len(body) > 0 {
			if err := json.Unmarshal(body, &request); err != nil {
				writeError(w, http.StatusBadRequest, path, err.Error())
				return true
			}
		}
		d.rebootScheduled = false
		w.WriteHeader(http.StatusNoContent)
	default:
		return false
	}
	return true
}
