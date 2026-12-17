// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package fakedevice

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

func (d *Device) VLAN(id string) (map[string]any, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	configuration, exists := d.vlans[id]
	return deepCopy(configuration), exists
}

func (d *Device) SetVLAN(id string, configuration map[string]any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.vlans[id] = deepCopy(configuration)
}

func (d *Device) DeleteVLAN(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.vlans, id)
}

func vlanSettings(body []byte, create bool) (map[string]any, error) {
	var settings map[string]any
	if err := json.Unmarshal(body, &settings); err != nil {
		return nil, err
	}
	allowed := []string{"name", "protocol", "isMgmtInterface", "ipInterfaceEnabled", "l3Mtu", "ipArpInspectionEnabled", "dhcpEnabled", "mvpnIsid", "spbMcastEnabled", "vlanType"}
	if create {
		allowed = append(allowed, "id", "stpName", "secondaryIdList", "addressList", "taggedInterfaces", "untaggedInterfaces")
	}
	for name := range settings {
		if !slices.Contains(allowed, name) {
			return nil, fmt.Errorf("unknown or read-only VLAN field %q", name)
		}
	}
	return settings, nil
}

func (d *Device) routeVLAN(w http.ResponseWriter, request *http.Request, endpoint string, body []byte) bool {
	const configurationPath = "/v0/configuration/vlan"
	if request.Method == http.MethodPost && strings.HasPrefix(endpoint, "/v0/operation/vlan/") {
		parts := strings.Split(strings.TrimPrefix(endpoint, "/v0/operation/vlan/"), "/")
		if len(parts) != 3 || parts[1] != "interfaces" || (parts[2] != ":add" && parts[2] != ":remove") {
			return false
		}
		settings, exists := d.vlans[parts[0]]
		if !exists {
			writeError(w, http.StatusNotFound, endpoint, "VLAN not found")
			return true
		}
		var interfaces []map[string]any
		if err := json.Unmarshal(body, &interfaces); err != nil {
			writeError(w, http.StatusBadRequest, endpoint, err.Error())
			return true
		}
		results := []map[string]any{}
		for _, entry := range interfaces {
			if (entry["tagType"] != "TAG" && entry["tagType"] != "UNTAG") || (entry["interfaceType"] != "PORT" && entry["interfaceType"] != "LAG") {
				writeError(w, http.StatusUnprocessableEntity, endpoint, "unsupported VLAN membership")
				return true
			}
			field := "taggedInterfaces"
			if entry["tagType"] == "UNTAG" {
				field = "untaggedInterfaces"
			}
			members, _ := settings[field].([]any)
			member := map[string]any{"interfaceType": entry["interfaceType"], "interfaceName": entry["interfaceName"]}
			if vlan, _ := strconv.ParseInt(parts[0], 10, 64); parts[2] == ":add" && d.cvlans[vlan] == nil && len(d.smltMembers([]any{member})) != 0 {
				results = append(results, map[string]any{"statusCode": http.StatusUnprocessableEntity, "errorMessage": smltNeedsISID})
				continue
			}
			updated := []any{}
			found := false
			for _, existing := range members {
				if reflect.DeepEqual(existing, member) {
					found = true
					if parts[2] == ":remove" {
						continue
					}
				}
				updated = append(updated, existing)
			}
			if parts[2] == ":add" && !found {
				updated = append(updated, member)
			}
			settings[field] = updated
			results = append(results, map[string]any{"statusCode": http.StatusOK})
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusMultiStatus)
		writeJSON(w, results)
		return true
	}
	if strings.HasPrefix(endpoint, "/v0/configuration/vrf/") {
		parts := strings.Split(strings.TrimPrefix(endpoint, "/v0/configuration/vrf/"), "/")
		if len(parts) < 2 || parts[1] != "vlan" {
			return false
		}
		if request.Method == http.MethodPost && len(parts) == 2 {
			settings, err := vlanSettings(body, true)
			if err != nil {
				writeError(w, http.StatusBadRequest, endpoint, err.Error())
				return true
			}
			id, _ := settings["id"].(float64)
			key := strconv.FormatInt(int64(id), 10)
			if id < 1 || id > 4094 || settings["vlanType"] == nil {
				writeError(w, http.StatusUnprocessableEntity, endpoint, "id and vlanType are required")
			} else if len(d.smltMembers(settings["taggedInterfaces"]))+len(d.smltMembers(settings["untaggedInterfaces"])) != 0 {
				writeError(w, http.StatusUnprocessableEntity, endpoint, smltNeedsISID) // a new VLAN has no I-SID
			} else if _, exists := d.vlans[key]; exists {
				writeError(w, http.StatusConflict, endpoint, "VLAN already exists")
			} else {
				settings["vrName"], settings["dynamic"] = parts[0], false
				d.vlans[key] = settings
				w.WriteHeader(http.StatusNoContent)
			}
			return true
		}
		if request.Method == http.MethodDelete && len(parts) == 3 {
			settings, exists := d.vlans[parts[2]]
			if !exists || settings["vrName"] != parts[0] {
				writeError(w, http.StatusNotFound, endpoint, "VLAN not found in VRF")
			} else {
				delete(d.vlans, parts[2])
				w.WriteHeader(http.StatusNoContent)
			}
			return true
		}
	}
	if request.Method == http.MethodGet && (endpoint == configurationPath || endpoint == "/v1/state/vlan") {
		keys := make([]string, 0, len(d.vlans))
		for key := range d.vlans {
			keys = append(keys, key)
		}
		slices.SortFunc(keys, comparePortNumbers)
		if endpoint == configurationPath {
			start, _ := strconv.Atoi(request.URL.Query().Get("start"))
			if start >= 0 && start < len(keys) {
				keys = keys[start:]
			} else if start >= len(keys) {
				keys = nil
			}
			if count, err := strconv.Atoi(request.URL.Query().Get("count")); err == nil && count >= 0 && count < len(keys) {
				keys = keys[:count]
			}
		}
		result := []any{}
		for _, key := range keys {
			settings := d.vlans[key]
			if endpoint == configurationPath {
				result = append(result, settings)
			} else {
				result = append(result, map[string]any{"vlanId": settings["id"], "name": settings["name"], "state": "ACTIVE"})
			}
		}
		writeJSON(w, result)
		return true
	}
	if request.Method == http.MethodGet && endpoint == "/v0/configuration/spbm/isis/logical-ifs" {
		writeJSON(w, []any{})
		return true
	}
	prefix := ""
	for _, candidate := range []string{configurationPath + "/", "/v1/state/vlan/"} {
		if strings.HasPrefix(endpoint, candidate) {
			prefix = candidate
			break
		}
	}
	if prefix == "" {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(endpoint, prefix), "/")
	settings, exists := d.vlans[parts[0]]
	if !exists {
		writeError(w, http.StatusNotFound, endpoint, "VLAN not found")
		return true
	}
	switch {
	case request.Method == http.MethodGet && prefix == configurationPath+"/" && len(parts) == 1:
		writeJSON(w, settings)
	case request.Method == http.MethodGet && prefix == "/v1/state/vlan/" && len(parts) == 1:
		writeJSON(w, map[string]any{"name": settings["name"], "state": "ACTIVE"})
	case request.Method == http.MethodPatch && prefix == configurationPath+"/" && len(parts) == 1:
		patch, err := vlanSettings(body, false)
		if err != nil {
			writeError(w, http.StatusBadRequest, endpoint, err.Error())
			return true
		}
		for name, value := range patch {
			settings[name] = value
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		writeError(w, http.StatusMethodNotAllowed, endpoint, "unsupported VLAN operation")
	}
	return true
}
