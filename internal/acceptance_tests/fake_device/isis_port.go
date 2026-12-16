// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package fakedevice

import (
	"maps"
	"net/http"
	"slices"
	"strings"
)

// The IS-IS port behaviour was measured on Fabric Engine 9.4.0.0 (GNS3 image,
// OpenAPI 0.1.13.12), where it goes beyond the OpenAPI specification. Only the
// HOME area and SPBM instance 1 exist.

const isisPortsPath = "/v0/configuration/spbm/isis/ports"

// IsisPort returns the IS-IS settings of a port in the HOME area, with the key
// in clear text.
func (d *Device) IsisPort(port string) (map[string]any, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	settings, exists := d.isisPorts[port]
	return deepCopy(settings), exists
}

// PatchIsisPort changes IS-IS settings of a port without the device's checks.
func (d *Device) PatchIsisPort(port string, settings map[string]any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	merge(d.isisPorts[port], settings)
}

// DeleteIsisPort removes IS-IS from a port.
func (d *Device) DeleteIsisPort(port string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.isisPorts, port)
}

var isisPortFields = map[string]any{
	"port": "string", "areaType": "string", "enabled": "bool", "l1HelloMultiplier": "int", "l1HelloTimer": "int",
	"authKeyType": "string", "authKeyId": "int", "authKey": map[string]any{"value": "string"},
	"spbm": map[string]any{"id": "int", "l1Metric": "int", "l1MetricAuto": "bool"},
}

// routeIsisPort serves the IS-IS port endpoints and reports whether path is one.
func (d *Device) routeIsisPort(w http.ResponseWriter, method, path string, body []byte) bool {
	if path == "/v0/state/spbm/isis/ports" && method == http.MethodGet {
		states := []any{}
		for _, port := range slices.SortedFunc(maps.Keys(d.isisPorts), comparePortNumbers) {
			// Every simulated port is down: no neighbors. The API misspells the names.
			states = append(states, map[string]any{"port": port, "areaType": "HOME", "enabledOperational": false, "adjancenciesNum": 0, "adjancenciesUpNum": 0})
		}
		writeJSON(w, states)
		return true
	}
	if path != isisPortsPath && !strings.HasPrefix(path, isisPortsPath+"/") {
		return false
	}
	port, area, hasArea := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(path, isisPortsPath), "/"), "/areas/")
	switch {
	case port == "" && method == http.MethodGet:
		result := []any{}
		for _, name := range slices.SortedFunc(maps.Keys(d.isisPorts), comparePortNumbers) {
			entry := d.isisPortJSON(name)
			entry["port"] = name
			result = append(result, entry)
		}
		writeJSON(w, result)
	case port == "" && method == http.MethodPost:
		d.createIsisPort(w, path, body)
	case !hasArea && method == http.MethodGet:
		if _, exists := d.ports[port]; !exists {
			writeError(w, http.StatusNotFound, path, "Not Found")
			return true
		}
		if _, exists := d.isisPorts[port]; !exists {
			writeJSON(w, []any{})
			return true
		}
		writeJSON(w, []any{d.isisPortJSON(port)})
	case hasArea && (method == http.MethodPatch || method == http.MethodDelete):
		settings, exists := d.isisPorts[port]
		if !exists || area != "HOME" {
			writeError(w, http.StatusNotFound, path, "No ISIS circuit found on interface "+port+" and area "+area)
			return true
		}
		if method == http.MethodDelete {
			delete(d.isisPorts, port)
			w.WriteHeader(http.StatusNoContent)
			return true
		}
		d.patchIsisPort(w, path, settings, body)
	default:
		writeError(w, http.StatusMethodNotAllowed, path, "method not allowed")
	}
	return true
}

// isisPortJSON returns the settings as the device does, with the key masked.
func (d *Device) isisPortJSON(port string) map[string]any {
	result := deepCopy(d.isisPorts[port])
	key := map[string]any{"isEncrypted": false, "value": ""}
	if result["authKeyType"] != "NONE" {
		key = map[string]any{"isEncrypted": true, "value": "****"}
	}
	result["authKey"] = key
	if spbm, ok := result["spbm"].(map[string]any); ok {
		maps.Copy(spbm, map[string]any{"enabled": true, "interfaceType": "POINT_TO_POINT", "origin": "CONFIG", "l1MetricOperational": spbm["l1Metric"]})
	}
	return result
}

func (d *Device) createIsisPort(w http.ResponseWriter, path string, body []byte) {
	request, err := decodeSettings(body, isisPortFields)
	if err != nil {
		writeError(w, http.StatusBadRequest, path, err.Error())
		return
	}
	port, _ := request["port"].(string)
	autosense, exists := d.ports[port]
	if !exists || request["areaType"] != "HOME" {
		writeError(w, http.StatusNotFound, path, "Not Found")
		return
	}
	if autosense["enable"] == true {
		writeError(w, http.StatusUnprocessableEntity, path, "Manual configuration not allowed on Auto-Sense port")
		return
	}
	if _, exists := d.isisPorts[port]; exists {
		writeError(w, http.StatusUnprocessableEntity, path, "ISIS - Circuit Already Exists")
		return
	}
	settings := map[string]any{
		"areaType": "HOME", "enabled": false, "l1HelloMultiplier": int64(3), "l1HelloTimer": int64(9000), "l1ISPriority": int64(0),
		"authKeyType": "NONE", "authKeyId": int64(0),
	}
	if spbm, ok := request["spbm"].(map[string]any); ok {
		if spbm["id"] != int64(1) {
			writeError(w, http.StatusUnprocessableEntity, path, "SPBM instance does not exist")
			return
		}
		settings["spbm"] = map[string]any{"id": int64(1), "l1Metric": int64(10), "l1MetricAuto": false}
	}
	delete(request, "port")
	if message := applyIsisPort(settings, request); message != "" { // a refused request creates nothing
		writeError(w, http.StatusUnprocessableEntity, path, message)
		return
	}
	d.isisPorts[port] = settings
	w.WriteHeader(http.StatusNoContent)
}

func (d *Device) patchIsisPort(w http.ResponseWriter, path string, settings map[string]any, body []byte) {
	request, err := decodeSettings(body, isisPortFields)
	if err != nil {
		writeError(w, http.StatusBadRequest, path, err.Error())
		return
	}
	if message := applyIsisPort(settings, request); message != "" {
		writeError(w, http.StatusUnprocessableEntity, path, message)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// applyIsisPort merges request into settings, or returns why the device
// refuses it and changes nothing.
func applyIsisPort(settings, request map[string]any) string {
	request = deepCopy(request)
	if spbm, ok := request["spbm"].(map[string]any); ok {
		delete(spbm, "id") // ignored on an existing interface
		current, exists := settings["spbm"].(map[string]any)
		if !exists {
			delete(request, "spbm") // also ignored
		} else {
			auto, given := spbm["l1MetricAuto"]
			if !given {
				auto = current["l1MetricAuto"]
			}
			metric, metricGiven := spbm["l1Metric"]
			if metricGiven && auto == true {
				return "cannot modify l1-metric if l1-metric auto is enabled"
			}
			// Turning it off resets the metric; the old one in the same request is ignored.
			if auto == false && current["l1MetricAuto"] == true && (!metricGiven || metric == current["l1Metric"]) {
				spbm["l1Metric"] = int64(10)
			}
		}
	}
	if _, exists := settings["spbm"]; !exists && request["enabled"] == true {
		return "ISIS - Cannot enable interface without SPBM instance configured it."
	}
	authType, typeGiven := request["authKeyType"].(string)
	key, keyGiven := request["authKey"].(map[string]any)
	switch {
	case typeGiven && authType == "NONE":
		request["authKeyId"] = int64(0)
		delete(request, "authKey")
		delete(settings, "authKey")
	case settings["authKeyType"] != "NONE" && keyGiven:
		return "ISIS - Password exists."
	case settings["authKeyType"] != "NONE" && request["authKeyId"] != nil:
		return "ISIS - KeyId invalid."
	case typeGiven && !keyGiven:
		return "ISIS - Password invalid."
	case typeGiven && len(key["value"].(string)) > 16: //nolint:forcetypeassert // checked by decodeSettings
		return "The circuit key length is too long. Please use a value no more than 20."
	case !typeGiven:
		delete(request, "authKey") // a key alone is ignored
		delete(request, "authKeyId")
	}
	merge(settings, request)
	return ""
}
