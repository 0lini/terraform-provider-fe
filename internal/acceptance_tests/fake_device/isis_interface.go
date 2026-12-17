// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package fakedevice

import (
	"maps"
	"net/http"
	"slices"
	"strings"
)

// The IS-IS behaviour on ports and LAGs was measured on Fabric Engine 9.4.0.0 (GNS3 image,
// OpenAPI 0.1.13.12), where it goes beyond the OpenAPI specification. Only the
// HOME area and SPBM instance 1 exist.

// isisKind is one of the two kinds of interfaces: ports and LAGs.
type isisKind struct {
	segment string // of the path
	key     string // of the identifier in the body
	circuit map[string]map[string]any
}

func (d *Device) isisKinds() []isisKind {
	return []isisKind{{"ports", "port", d.isisPorts}, {"lag", "lagId", d.isisLags}}
}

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

// IsisLag returns the IS-IS settings of a LAG, like IsisPort.
func (d *Device) IsisLag(id string) (map[string]any, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	settings, exists := d.isisLags[id]
	return deepCopy(settings), exists
}

// PatchIsisLag changes IS-IS settings of a LAG without the device's checks.
func (d *Device) PatchIsisLag(id string, settings map[string]any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	merge(d.isisLags[id], settings)
}

var isisPortFields = map[string]any{
	"port": "string", "lagId": "string", "areaType": "string", "enabled": "bool", "l1HelloMultiplier": "int", "l1HelloTimer": "int",
	"authKeyType": "string", "authKeyId": "int", "authKey": map[string]any{"value": "string"},
	"spbm": map[string]any{"id": "int", "l1Metric": "int", "l1MetricAuto": "bool"},
}

// routeIsis serves the IS-IS interface endpoints and reports whether path is one.
func (d *Device) routeIsis(w http.ResponseWriter, method, path string, body []byte) bool {
	for _, kind := range d.isisKinds() {
		if path == "/v0/state/spbm/isis/"+kind.segment && method == http.MethodGet {
			states := []any{}
			for _, id := range slices.SortedFunc(maps.Keys(kind.circuit), comparePortNumbers) {
				// Every simulated port is down: no neighbors. The API misspells the names.
				states = append(states, map[string]any{kind.key: id, "areaType": "HOME", "enabledOperational": false, "adjancenciesNum": 0, "adjancenciesUpNum": 0})
			}
			writeJSON(w, states)
			return true
		}
		if rest, ok := strings.CutPrefix(path, "/v0/configuration/spbm/isis/"+kind.segment); ok && (rest == "" || rest[0] == '/') {
			d.routeIsisInterface(w, kind, method, path, strings.TrimPrefix(rest, "/"), body)
			return true
		}
	}
	return false
}

// isisInterfaceExists reports whether the port or LAG exists.
func (d *Device) isisInterfaceExists(kind isisKind, id string) bool {
	if kind.key == "port" {
		return d.ports[id] != nil
	}
	return d.lags[id] != nil
}

func (d *Device) routeIsisInterface(w http.ResponseWriter, kind isisKind, method, path, rest string, body []byte) {
	id, area, hasArea := strings.Cut(rest, "/areas/")
	settings, configured := kind.circuit[id]
	switch {
	case id == "" && method == http.MethodGet:
		result := []any{}
		for _, name := range slices.SortedFunc(maps.Keys(kind.circuit), comparePortNumbers) {
			entry := isisPortJSON(kind.circuit[name])
			entry[kind.key] = name
			result = append(result, entry)
		}
		writeJSON(w, result)
	case id == "" && method == http.MethodPost:
		d.createIsisInterface(w, kind, path, body)
	case !hasArea && method == http.MethodGet:
		switch {
		case !d.isisInterfaceExists(kind, id):
			writeError(w, http.StatusNotFound, path, "Not Found")
		case !configured:
			writeJSON(w, []any{})
		default:
			writeJSON(w, []any{isisPortJSON(settings)})
		}
	case hasArea && (method == http.MethodPatch || method == http.MethodDelete):
		switch {
		case !configured || area != "HOME":
			writeError(w, http.StatusNotFound, path, "No ISIS circuit found on interface "+id+" and area "+area)
		case method == http.MethodDelete:
			delete(kind.circuit, id)
			w.WriteHeader(http.StatusNoContent)
		default:
			patchIsisInterface(w, path, settings, body)
		}
	default:
		writeError(w, http.StatusMethodNotAllowed, path, "method not allowed")
	}
}

// isisPortJSON returns the settings as the device does, with the key masked.
func isisPortJSON(settings map[string]any) map[string]any {
	result := deepCopy(settings)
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

func (d *Device) createIsisInterface(w http.ResponseWriter, kind isisKind, path string, body []byte) {
	request, err := decodeSettings(body, isisPortFields)
	if err != nil {
		writeError(w, http.StatusBadRequest, path, err.Error())
		return
	}
	id, _ := request[kind.key].(string)
	if !d.isisInterfaceExists(kind, id) || request["areaType"] != "HOME" {
		message := "Not Found"
		if kind.key == "lagId" {
			message = "LAG " + id + " does not exist"
		}
		writeError(w, http.StatusNotFound, path, message)
		return
	}
	if kind.key == "port" && d.ports[id]["enable"] == true {
		writeError(w, http.StatusUnprocessableEntity, path, "Manual configuration not allowed on Auto-Sense port")
		return
	}
	if _, exists := kind.circuit[id]; exists {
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
	delete(request, kind.key)
	if message := applyIsisPort(settings, request); message != "" { // a refused request creates nothing
		writeError(w, http.StatusUnprocessableEntity, path, message)
		return
	}
	kind.circuit[id] = settings
	w.WriteHeader(http.StatusNoContent)
}

func patchIsisInterface(w http.ResponseWriter, path string, settings map[string]any, body []byte) {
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
