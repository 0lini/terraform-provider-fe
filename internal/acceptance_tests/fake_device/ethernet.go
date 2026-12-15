// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package fakedevice

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The Ethernet endpoints: port settings (/v0/configuration/ports), the global
// port settings, link-flap detection, and the port, link-flap and EEE state.
//
// Sources: the OpenAPI 9.4.1 specification (EthernetInterface, PortConfigGlobal,
// LinkFlapDetectionSettings and the state schemas) and the Ansible collection
// (extreme_fe_interfaces), with the factory values read on Fabric Engine 9.3.2
// and 9.4.1 (Device_check_results.md #24). The simulated device follows 9.4.x
// (it reports OpenAPI 0.1.15.9). Hardware values (speed, advertisements, FEC,
// EEE support) follow a 48-port 1G copper model.

const (
	portsPath           = "/v0/configuration/ports"
	portGlobalPath      = "/v0/configuration/ports/global"
	linkFlapPath        = "/v0/configuration/link-flap-detect"
	linkFlapGlobalPath  = "/v0/configuration/link-flap-detect/global"
	portStatePath       = "/v1/state/ports"
	linkFlapStatePath   = "/v0/state/link-flap-detect"
	eeeStatePath        = "/v0/state/eee/ports"
	maxDescriptionRunes = 255
)

// field describes one writable field: its JSON kind ("bool", "string", "int"
// or "[]string"), the allowed values and the range, all from the OpenAPI.
type field struct {
	kind     string
	enum     []string
	min, max int64 // checked when max > 0
	maxLen   int
}

// portFields are the writable EthernetInterface fields (OpenAPI).
var portFields = map[string]field{
	"enabled":                   {kind: "bool"},
	"description":               {kind: "string", maxLen: maxDescriptionRunes},
	"speed":                     {kind: "string", enum: []string{"0M", "10M", "100M", "1G", "2.5G", "5G", "10G", "20G", "25G", "40G", "50G", "100G", "400G", "AUTO"}},
	"duplex":                    {kind: "string", enum: []string{"HALF_DUPLEX", "FULL_DUPLEX", "NONE"}},
	"autoNegotiationEnabled":    {kind: "bool"},
	"autoAdvertisementsList":    {kind: "[]string", enum: []string{"NONE", "10-HALF", "10-FULL", "100-HALF", "100-FULL", "1000-HALF", "1000-FULL", "2500-FULL", "5000-FULL", "10000-HALF", "10000-FULL", "25000-HALF", "25000-FULL", "40000-FULL", "50000-FULL", "100000-FULL", "400000-FULL"}},
	"flowControl":               {kind: "string", enum: []string{"ENABLE", "DISABLE", "RX_ENABLE", "PFC_ENABLE"}},
	"debounceTimer":             {kind: "int", min: 0, max: 300000},
	"channelized":               {kind: "bool"},
	"partition":                 {kind: "string", enum: []string{"1X400G", "1X100G", "1X40G", "1X20G", "4X10G", "4X25G", "2X50G", "2X10G", "3X25G", "3X10G", "3X1G", "4X100G"}},
	"fec":                       {kind: "string", enum: []string{"NONE", "CLAUSE_74", "CLAUSE_91_108", "CLAUSE_91", "CLAUSE_108", "AUTO"}},
	"eee":                       {kind: "bool"},
	"portMode":                  {kind: "bool"},
	"nativeVlan":                {kind: "int", min: 0, max: 4094},
	"ipArpInspectionTrusted":    {kind: "bool"},
	"vimGroupSpeedOnly":         {kind: "bool"},
	"flexUni":                   {kind: "bool"},
	"portLockedForConfigChange": {kind: "bool"},
}

// portGlobalFields are the writable PortConfigGlobal fields; the two status
// fields are readOnly (OpenAPI) and rejected.
var portGlobalFields = map[string]field{
	"flowControlMode":                     {kind: "bool"},
	"advancedFeatureBandwidthReservation": {kind: "string", enum: []string{"DISABLE", "LOW", "HIGH", "VIM"}},
	"globalPortLockedForConfigChange":     {kind: "bool"},
}

// linkFlapFields are the LinkFlapDetectionSettings fields, with the Fabric
// Engine ranges from their descriptions (interval 2-600, threshold 1-9999).
var linkFlapFields = map[string]field{
	"enabled":      {kind: "bool"},
	"generateTrap": {kind: "bool"},
	"disablePort":  {kind: "bool"},
	"interval":     {kind: "int", min: 2, max: 600},
	"threshold":    {kind: "int", min: 1, max: 9999},
}

// EthernetPortDefaults returns the settings of an unconfigured port: the
// OpenAPI EthernetInterface defaults. description and ipArpInspectionTrusted
// have no OpenAPI default; the Ansible collection resets them to "" and false.
// nativeVlan reads 0 on a port without one (9.3.2 and 9.4.1, #24), although
// a PATCH with 0 is refused. partition is left out (the ports are not
// channelized), and vimGroupSpeedOnly is a request option, not a setting, so
// neither is stored.
func EthernetPortDefaults() map[string]any {
	return map[string]any{
		"enabled":                   true,
		"description":               "",
		"speed":                     "100M",
		"duplex":                    "FULL_DUPLEX",
		"autoNegotiationEnabled":    true,
		"autoAdvertisementsList":    []any{"NONE"},
		"flowControl":               "DISABLE",
		"debounceTimer":             int64(0),
		"channelized":               false,
		"fec":                       "NONE",
		"eee":                       false,
		"portMode":                  false,
		"ipArpInspectionTrusted":    false,
		"nativeVlan":                int64(0),
		"flexUni":                   false,
		"portLockedForConfigChange": false,
	}
}

// PortGlobalDefaults returns the global port settings as 9.4.1 returns them
// (#24). The two status fields are read-only; a PATCH does not change them
// (9.3.2 and 9.4.1, Device_check_results.md; presumably they follow after a
// reboot, not checked).
func PortGlobalDefaults() map[string]any {
	return map[string]any{
		"advancedFeatureBandwidthReservation":       "LOW",
		"advancedFeatureBandwidthReservationStatus": "LOW",
		"flowControlMode":                           false,
		"flowControlModeOperStatus":                 false,
		"globalPortLockedForConfigChange":           false,
	}
}

// LinkFlapDefaults returns the global link-flap detection settings: interval
// 60 and threshold 20 (OpenAPI), and enabled, generateTrap and disablePort
// true, as 9.3.2 and 9.4.1 return them (#24).
func LinkFlapDefaults() map[string]any {
	return map[string]any{
		"enabled": true, "generateTrap": true, "disablePort": true,
		"interval": int64(60), "threshold": int64(20),
	}
}

// EthernetPort returns a copy of one port's settings.
func (d *Device) EthernetPort(port string) (map[string]any, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	settings, ok := d.ethernetPorts[port]
	return deepCopy(settings), ok
}

// PatchEthernetPort changes one port's settings out of band.
func (d *Device) PatchEthernetPort(port string, settings map[string]any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if existing, ok := d.ethernetPorts[port]; ok {
		maps.Copy(existing, deepCopy(settings))
	}
}

// SetPortVLANs makes port a member of vlans, which nativeVlan requires.
func (d *Device) SetPortVLANs(port string, vlans ...int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.portVLANs[port] = slices.Clone(vlans)
	// Removing a port from its native VLAN on the CLI clears the native VLAN
	// (Device_check_results.md F-22, 9.3.2).
	if settings, ok := d.ethernetPorts[port]; ok {
		if native, _ := settings["nativeVlan"].(int64); native != 0 && !slices.Contains(vlans, native) {
			settings["nativeVlan"] = int64(0)
		}
	}
}

// PortGlobal returns a copy of the global port settings.
func (d *Device) PortGlobal() map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	return deepCopy(d.portGlobal)
}

// PatchPortGlobal changes the global port settings out of band.
func (d *Device) PatchPortGlobal(settings map[string]any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	maps.Copy(d.portGlobal, deepCopy(settings))
}

// LinkFlap returns a copy of the global link-flap detection settings.
func (d *Device) LinkFlap() map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	return deepCopy(d.linkFlap)
}

// PatchLinkFlap changes the link-flap detection settings out of band.
func (d *Device) PatchLinkFlap(settings map[string]any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	maps.Copy(d.linkFlap, deepCopy(settings))
}

// routeEthernet serves the Ethernet endpoints and reports whether path is one
// of them.
func (d *Device) routeEthernet(w http.ResponseWriter, method, path string, body []byte) bool {
	switch {
	case path == portsPath && method == http.MethodGet:
		d.listEthernetPorts(w)
	case path == portGlobalPath && method == http.MethodGet:
		writeJSON(w, d.portGlobal)
	case path == portGlobalPath && method == http.MethodPatch:
		d.patchSettings(w, path, body, portGlobalFields, d.portGlobal)
	case strings.HasPrefix(path, portsPath+"/"):
		d.ethernetPort(w, method, strings.TrimPrefix(path, portsPath+"/"), body)
	case path == linkFlapPath && method == http.MethodGet:
		writeJSON(w, d.linkFlap)
	case path == linkFlapGlobalPath && method == http.MethodPatch:
		d.patchLinkFlap(w, path, body)
	case path == portStatePath && method == http.MethodGet:
		d.listPortStates(w)
	case strings.HasPrefix(path, portStatePath+"/") && method == http.MethodGet:
		d.portState(w, strings.TrimPrefix(path, portStatePath+"/"))
	case path == linkFlapStatePath && method == http.MethodGet:
		d.listLinkFlapStates(w)
	case path == eeeStatePath && method == http.MethodGet:
		d.listEEEStates(w)
	default:
		return false
	}
	return true
}

func (d *Device) portNames() []string {
	return sortedPorts(slices.Collect(maps.Keys(d.ethernetPorts)))
}

// listEthernetPorts returns [{"name", "settings"}] (OpenAPI).
func (d *Device) listEthernetPorts(w http.ResponseWriter) {
	result := []map[string]any{}
	for _, port := range d.portNames() {
		result = append(result, map[string]any{"name": port, "settings": d.ethernetPorts[port]})
	}
	writeJSON(w, result)
}

func (d *Device) ethernetPort(w http.ResponseWriter, method, port string, body []byte) {
	path := portsPath + "/" + port
	settings, ok := d.ethernetPorts[port]
	if !ok {
		writeError(w, http.StatusNotFound, path, "Not Found") // as for auto-sense ports, device check #19
		return
	}
	switch method {
	case http.MethodGet:
		writeJSON(w, settings)
	case http.MethodPatch:
		patch, err := decodeFields(body, portFields)
		if err != nil {
			writeError(w, http.StatusBadRequest, path, err.Error())
			return
		}
		// The native VLAN depends on portMode (Device_check_results.md F-22).
		// With portMode true (9.3.2 and 9.4.1), a VLAN the port is not a
		// member of, and 0, are refused with the 422 the Ansible collection
		// documents, and nothing is applied. With portMode false (9.3.2 and
		// 9.4.1), both are ignored without an error and the rest of the PATCH
		// is applied: 0 does not clear a native VLAN (9.3.2); only the CLI
		// removes one. Not checked: that a PATCH changing portMode is judged
		// by the new value.
		if vlan, ok := patch["nativeVlan"].(int64); ok && !slices.Contains(d.portVLANs[port], vlan) {
			mode, _ := settings["portMode"].(bool)
			if newMode, present := patch["portMode"].(bool); present {
				mode = newMode
			}
			switch {
			case mode:
				writeError(w, http.StatusUnprocessableEntity, path, fmt.Sprintf("Port with name %s is not member of VLAN ID %d", port, vlan))
				return
			default:
				delete(patch, "nativeVlan")
			}
		}
		delete(patch, "vimGroupSpeedOnly")
		maps.Copy(settings, patch)
		w.WriteHeader(http.StatusNoContent)
	default:
		writeError(w, http.StatusMethodNotAllowed, path, "method not allowed")
	}
}

// linkFlapEnableError is the device's answer to enabling link-flap detection
// without an action (Device_check_results.md F-23).
const linkFlapEnableError = "Along with enabling, an action must be specified (generateTrap or disablePort)."

// patchLinkFlap applies a link-flap detection PATCH the way Fabric Engine 9.3.2
// does (Device_check_results.md F-23, also seen on 9.4.1): enabled is always
// generateTrap or disablePort. Enabling from off needs an action set true in
// the same PATCH; disabling clears both actions, whatever the PATCH says;
// setting an action turns detection on, clearing both turns it off.
func (d *Device) patchLinkFlap(w http.ResponseWriter, path string, body []byte) {
	patch, err := decodeFields(body, linkFlapFields)
	if err != nil {
		writeError(w, http.StatusBadRequest, path, err.Error())
		return
	}
	if patch["enabled"] == true && d.linkFlap["enabled"] != true && patch["generateTrap"] != true && patch["disablePort"] != true {
		writeError(w, http.StatusUnprocessableEntity, path, linkFlapEnableError)
		return
	}
	maps.Copy(d.linkFlap, patch)
	if patch["enabled"] == false {
		d.linkFlap["generateTrap"], d.linkFlap["disablePort"] = false, false
	}
	d.linkFlap["enabled"] = d.linkFlap["generateTrap"] == true || d.linkFlap["disablePort"] == true
	w.WriteHeader(http.StatusNoContent)
}

func (d *Device) patchSettings(w http.ResponseWriter, path string, body []byte, fields map[string]field, settings map[string]any) {
	patch, err := decodeFields(body, fields)
	if err != nil {
		writeError(w, http.StatusBadRequest, path, err.Error())
		return
	}
	maps.Copy(settings, patch)
	w.WriteHeader(http.StatusNoContent)
}

// portState is the EthernetInterfaceStateV1 of one port, with the fields 9.4.1
// returns for a port without a link (#24): the fake has no links, so every
// port is DOWN. The ifIndex and MAC address follow the pattern of the switch
// (1:20 is ifIndex 211).
func portState(port string) map[string]any {
	number, _ := strconv.Atoi(strings.TrimPrefix(port, "1:"))
	zero := map[string]any{"avg": int64(0), "max": int64(0), "min": int64(0)}
	return map[string]any{
		"type": "ETHERNET", "operState": "DOWN",
		"congPkts": int64(0), "rateLimitDropCounter": int64(0),
		"connectorType": "RJ45", "ifIndex": int64(191 + number),
		"localName": strings.Replace(port, ":", "/", 1), "silkscreenName": strconv.Itoa(number),
		"macAddress":          fmt.Sprintf("02:00:00:00:00:%02x", number),
		"operAutoNegotiation": true, "operDuplex": "NONE", "operSpeed": "0M",
		"transceiverCableLength": "NOT_APPLICABLE", "transceiverSpeed": "UNKNOWN", "transceiverType": "NONE",
		"utilization": map[string]any{"rx": zero, "tx": maps.Clone(zero)},
	}
}

func (d *Device) portState(w http.ResponseWriter, port string) {
	if _, ok := d.ethernetPorts[port]; !ok {
		writeError(w, http.StatusNotFound, portStatePath+"/"+port, "Not Found")
		return
	}
	writeJSON(w, portState(port))
}

func (d *Device) listPortStates(w http.ResponseWriter) {
	result := []map[string]any{}
	for _, port := range d.portNames() {
		result = append(result, map[string]any{"name": port, "settings": portState(port)})
	}
	writeJSON(w, result)
}

// listLinkFlapStates reports the management port first, then per port the
// admin state from the port's enabled setting, and no link flaps (the fake has
// no links), as 9.3.2 and 9.4.1 do (#24). Each entry's enabled follows the
// global setting (with it off, every entry reads false: 9.3.2, 2026-11-16).
func (d *Device) listLinkFlapStates(w http.ResponseWriter) {
	entry := func(port, adminState string) map[string]any {
		return map[string]any{
			"port": port, "portAdminState": adminState, "enabled": d.linkFlap["enabled"] == true,
			"currentLinkFlaps": int64(0), "totalLinkFlaps": int64(0), "thresholdExceeded": int64(0),
			"lastLinkFlapTime": int64(0),
		}
	}
	result := []map[string]any{entry("mgmt", "ENABLED")}
	for _, port := range d.portNames() {
		adminState := "DISABLED"
		if d.ethernetPorts[port]["enabled"] == true {
			adminState = "ENABLED"
		}
		result = append(result, entry(port, adminState))
	}
	writeJSON(w, result)
}

// listEEEStates reports the management port first (UNSUPPORTED, as on 9.3.2
// and 9.4.1, #24), then per port the EEE status from the port's eee setting
// and no low-power-idle activity (the fake has no links).
func (d *Device) listEEEStates(w http.ResponseWriter) {
	entry := func(name, status string) map[string]any {
		return map[string]any{"name": name, "settings": map[string]any{
			"eeeStatus": status, "eeeRxDuration": int64(0), "eeeRxEventsCount": int64(0),
			"eeeTxDuration": int64(0), "eeeTxEventsCount": int64(0),
		}}
	}
	result := []map[string]any{entry("mgmt", "UNSUPPORTED")}
	for _, port := range d.portNames() {
		status := "DISABLED"
		if d.ethernetPorts[port]["eee"] == true {
			status = "ENABLED"
		}
		result = append(result, entry(port, status))
	}
	writeJSON(w, result)
}

// decodeFields decodes a settings PATCH body and checks every field against
// fields: unknown and read-only fields, wrong types, values outside the enum
// or range, and descriptions that are too long are rejected.
func decodeFields(body []byte, fields map[string]field) (map[string]any, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var settings map[string]any
	if err := decoder.Decode(&settings); err != nil {
		return nil, fmt.Errorf("invalid request body: %w", err)
	}
	for name, value := range settings {
		spec, ok := fields[name]
		if !ok {
			return nil, fmt.Errorf("unknown field %s", name)
		}
		converted, err := spec.convert(name, value)
		if err != nil {
			return nil, err
		}
		settings[name] = converted
	}
	return settings, nil
}

func (f field) convert(name string, value any) (any, error) {
	if f.kind == "[]string" {
		list, ok := value.([]any)
		if !ok {
			return nil, fmt.Errorf("field %s must be a list", name)
		}
		for _, element := range list {
			text, ok := element.(string)
			if !ok || !slices.Contains(f.enum, text) {
				return nil, fmt.Errorf("field %s: %v is not one of %v", name, element, f.enum)
			}
		}
		return list, nil
	}
	converted, ok := convertLeaf(value, f.kind)
	if !ok {
		return nil, fmt.Errorf("field %s must be a %s", name, f.kind)
	}
	switch typed := converted.(type) {
	case string:
		if f.enum != nil && !slices.Contains(f.enum, typed) {
			return nil, fmt.Errorf("field %s: %q is not one of %v", name, typed, f.enum)
		}
		if f.maxLen > 0 && utf8.RuneCountInString(typed) > f.maxLen {
			return nil, fmt.Errorf("field %s is longer than %d characters", name, f.maxLen)
		}
	case int64:
		if f.max > 0 && (typed < f.min || typed > f.max) {
			return nil, fmt.Errorf("field %s must be between %d and %d", name, f.min, f.max)
		}
	}
	return converted, nil
}
