// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package fakedevice

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// MACsec: no switch with a MACsec license was available, so this model has
// two parts that must not be confused.
//
// MEASURED rules come from requests to a virtual Fabric Engine 9.4.0.0 (GNS3
// image) without MACsec license. Each one is marked "measured" below, which
// always means "measured on virtual Fabric Engine 9.4.0.0 without MACsec
// license". They cover the request validation, the license error, the
// answers for objects that do not exist and for ports without MACsec
// settings, and the global setting of that switch.
//
// ASSUMED rules describe a switch WITH a MACsec license. Nobody has seen
// one answer; they exist so that the lifecycle tests can run, and each one is
// marked "ASSUMED" below. They are:
//
//   - With a license, creating a connectivity association or an MKA profile
//     and assigning one to a port succeeds with 204.
//   - GET of a connectivity association returns its name, the ports that use
//     it, and the key with the value masked as "****" and with the parity and
//     the encrypted flag only if they were set in the create request.
//   - Any non-empty key value is accepted; parity and encrypted are stored as
//     sent and have no effect.
//   - GET of an MKA profile returns id, name, the four settings (OpenAPI
//     defaults where the create request left one out), cipherSuite
//     GCM_AES_128 and the ports that use it. PATCH changes the settings it
//     names and nothing else.
//   - Creating a connectivity association or a profile that already exists
//     is refused with 422.
//   - A connectivity association or a profile that a port uses cannot be
//     deleted (422). Deleting one that does not exist answers 404.
//   - A port refers to its MKA profile by the profile name.
//   - Assigning a connectivity association or a profile that does not exist
//     to a port is refused with 422.
//   - PUT replaces all MACsec settings of a port: what the body leaves out
//     gets the OpenAPI default (enabled false, offsetValue NONE, mkaEnabled
//     false, actorPriority 16, cipherSuite GCM_AES_128) or, for
//     encryptionEnabled, false. GET then returns macsecType and every setting
//     of that type.
//   - A PUT with nothing but macsecType and enabled/mkaEnabled false removes
//     the settings of a configured port, which then reads {} again. (The
//     answers 204 and {} are measured, but only for a port that had no
//     settings.)
//   - The type of a configured port cannot be changed in one request (422):
//     it has to be disabled first. This is stricter than anything known, on
//     purpose: the provider must not depend on a direct change working.
//   - With a license the global setting changes when it is written. Nothing
//     depends on the global setting.
//   - A port with MACsec settings still has no status in the state list
//     unless a test sets one with SetMacsecPortState.
//
// Three test switches make the device answer in ways that are possible but
// that nobody has seen either, so that the provider can be tested against the
// worst case: SetMacsecEchoKeyInErrors, SetMacsecClearKeys and
// SetMacsecKeepOnDisable. All are off by default.
//
// Like the rest of the simulated device, request fields the OpenAPI does not
// define are refused with 400, so a wrong field name in the provider fails a
// test. That includes "name" in the profile update, which the measured switch
// did not refuse during validation (it answered 404 for the missing profile).

const (
	macsecPath        = "/v0/configuration/macsec"
	macsecLicenseText = "Operation not allowed without a proper license file installed"
)

type macsecAssociation struct {
	name, value string
	parity      any // string, or nil when the create request had none
	encrypted   any // bool, or nil
}

// SetMacsecLicense tells the device whether it has a MACsec license. It has
// one by default, so that MACsec can be configured (ASSUMED behaviour);
// without, it answers like the measured switch.
func (d *Device) SetMacsecLicense(licensed bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.macsecUnlicensed = !licensed
}

// SetMacsecEchoKeyInErrors makes the device refuse every new connectivity
// association with a 422 whose message and debugLog quote the key that was
// sent. Whether a switch does that is not known; the provider must not show
// the key if one does.
func (d *Device) SetMacsecEchoKeyInErrors(echo bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.macsecEchoKey = echo
}

// SetMacsecClearKeys makes the device return the keys of the connectivity
// associations in clear text instead of masked: the worst case for a data
// source that must not copy a key into the state.
func (d *Device) SetMacsecClearKeys(clearText bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.macsecClearKeys = clearText
}

// SetMacsecKeepOnDisable makes the device answer 204 to the request that
// disables MACsec on a port (macsecType with enabled or mkaEnabled false)
// without changing the port: the case in which that request does not release
// the connectivity association and the profile.
func (d *Device) SetMacsecKeepOnDisable(keep bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.macsecKeepOnDisable = keep
}

// MacsecEnabled reports the global MACsec setting.
func (d *Device) MacsecEnabled() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return !d.macsecDisabled
}

// SetMacsecEnabled changes the global MACsec setting without the device's checks.
func (d *Device) SetMacsecEnabled(enabled bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.macsecDisabled = !enabled
}

// MacsecAssociation returns a connectivity association with the key as it
// was sent (the API masks it), and whether it exists.
func (d *Device) MacsecAssociation(name string) (map[string]any, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	association, ok := d.macsecAssociations[name]
	if !ok {
		return nil, false
	}
	return map[string]any{"name": association.name, "value": association.value, "parity": association.parity,
		"encrypted": association.encrypted, "ports": d.macsecUsers("connectivityAssociation", name)}, true
}

// SetMacsecAssociation creates or replaces a connectivity association without the device's checks.
func (d *Device) SetMacsecAssociation(name, value string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.macsecAssociations[name] = &macsecAssociation{name: name, value: value}
}

// DeleteMacsecAssociation removes a connectivity association without the device's checks.
func (d *Device) DeleteMacsecAssociation(name string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.macsecAssociations, name)
}

// MacsecProfile returns the settings of an MKA profile and whether it exists.
func (d *Device) MacsecProfile(id int64) (map[string]any, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	profile, ok := d.macsecProfiles[id]
	return deepCopy(profile), ok
}

// SetMacsecProfile creates an MKA profile with the default settings, or
// changes settings of an existing one, without the device's checks.
func (d *Device) SetMacsecProfile(id int64, name string, settings map[string]any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.macsecProfiles[id]; !ok {
		d.macsecProfiles[id] = macsecProfileDefaults(id, name)
	}
	merge(d.macsecProfiles[id], settings)
}

// DeleteMacsecProfile removes an MKA profile without the device's checks.
func (d *Device) DeleteMacsecProfile(id int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.macsecProfiles, id)
}

// MacsecPort returns the MACsec settings of a port: empty without any.
func (d *Device) MacsecPort(port string) map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	return deepCopy(d.macsecPorts[port])
}

// SetMacsecPort replaces the MACsec settings of a port without the device's
// checks; nil removes them.
func (d *Device) SetMacsecPort(port string, settings map[string]any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if settings == nil {
		settings = map[string]any{}
	}
	d.macsecPorts[port] = deepCopy(settings)
}

type macsecPortState struct {
	status                        string
	rxSCOKPkts, txSCEncryptedPkts int64
}

// SetMacsecPortState sets the MACsec status and counters a port reports.
func (d *Device) SetMacsecPortState(port, status string, rxSCOKPkts, txSCEncryptedPkts int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.macsecStates[port] = macsecPortState{status: status, rxSCOKPkts: rxSCOKPkts, txSCEncryptedPkts: txSCEncryptedPkts}
}

// macsecProfileDefaults are the OpenAPI defaults of a profile. The cipher
// suite is ASSUMED: the OpenAPI has no default for the read-only property.
func macsecProfileDefaults(id int64, name string) map[string]any {
	return map[string]any{"id": id, "name": name, "cipherSuite": "GCM_AES_128", "includeSCIEnabled": true,
		"offsetValue": "NONE", "replayProtectEnabled": false, "replayProtectWindow": int64(0)}
}

// macsecUsers returns the ports whose setting name has value.
func (d *Device) macsecUsers(name, value string) []string {
	ports := []string{}
	for _, port := range slices.SortedFunc(maps.Keys(d.macsecPorts), comparePortNumbers) {
		if d.macsecPorts[port][name] == value {
			ports = append(ports, port)
		}
	}
	return ports
}

// routeMacsec serves the MACsec endpoints and reports whether path is one.
func (d *Device) routeMacsec(w http.ResponseWriter, method, path string, body []byte) bool {
	if path == "/v0/state/macsec/ports" && method == http.MethodGet {
		d.listMacsecStates(w)
		return true
	}
	if path != macsecPath && !strings.HasPrefix(path, macsecPath+"/") {
		return false
	}
	rest := strings.TrimPrefix(strings.TrimPrefix(path, macsecPath), "/")
	switch {
	case rest == "" && method == http.MethodGet:
		d.macsecConfiguration(w)
	case rest == "global" && method == http.MethodPatch:
		d.patchMacsecGlobal(w, path, body)
	case rest == "connectivity-associations" && method == http.MethodPost:
		d.createMacsecAssociation(w, path, body)
	case strings.HasPrefix(rest, "connectivity-associations/"):
		d.macsecAssociation(w, method, path, strings.TrimPrefix(rest, "connectivity-associations/"))
	case rest == "mka/profiles" && method == http.MethodPost:
		d.createMacsecProfile(w, path, body)
	case strings.HasPrefix(rest, "mka/profiles/"):
		d.macsecProfile(w, method, path, strings.TrimPrefix(rest, "mka/profiles/"), body)
	case strings.HasPrefix(rest, "ports/"):
		d.macsecPort(w, method, path, strings.TrimPrefix(rest, "ports/"), body)
	default:
		// measured: 405 for PATCH and PUT on a connectivity association; the
		// other wrong methods are answered the same way.
		writeError(w, http.StatusMethodNotAllowed, path, "The method is not allowed for the requested URL.")
	}
	return true
}

// listMacsecStates lists every port with both counters and, while MACsec is
// not active on it, without status (measured).
func (d *Device) listMacsecStates(w http.ResponseWriter) {
	states := []any{}
	for _, port := range slices.SortedFunc(maps.Keys(d.macsecPorts), comparePortNumbers) {
		state := d.macsecStates[port]
		entry := map[string]any{"port": port, "rxSCOKPkts": state.rxSCOKPkts, "txSCEncryptedPkts": state.txSCEncryptedPkts}
		if state.status != "" {
			entry["status"] = state.status
		}
		states = append(states, entry)
	}
	writeJSON(w, states)
}

// macsecConfiguration lists every port, one without MACsec settings as just
// {"port": ...} (measured). The form of the associations and profiles is ASSUMED.
func (d *Device) macsecConfiguration(w http.ResponseWriter) {
	associations, profiles, ports := []any{}, []any{}, []any{}
	for _, name := range slices.Sorted(maps.Keys(d.macsecAssociations)) {
		associations = append(associations, d.macsecAssociationJSON(d.macsecAssociations[name]))
	}
	for _, id := range slices.Sorted(maps.Keys(d.macsecProfiles)) {
		profiles = append(profiles, d.macsecProfileJSON(id))
	}
	for _, port := range slices.SortedFunc(maps.Keys(d.macsecPorts), comparePortNumbers) {
		entry := deepCopy(d.macsecPorts[port])
		entry["port"] = port
		ports = append(ports, entry)
	}
	writeJSON(w, map[string]any{"enabled": !d.macsecDisabled, "connectivityAssociations": associations, "mkaProfiles": profiles, "ports": ports})
}

// macsecAssociationJSON masks the key value (ASSUMED: whether the device
// returns the key in clear text, masked or hashed is not known).
func (d *Device) macsecAssociationJSON(association *macsecAssociation) map[string]any {
	key := map[string]any{"value": "****"}
	if d.macsecClearKeys { // test switch
		key["value"] = association.value
	}
	if association.parity != nil {
		key["parity"] = association.parity
	}
	if association.encrypted != nil {
		key["encrypted"] = association.encrypted
	}
	return map[string]any{"name": association.name, "key": key, "ports": d.macsecUsers("connectivityAssociation", association.name)}
}

func (d *Device) macsecProfileJSON(id int64) map[string]any {
	profile := deepCopy(d.macsecProfiles[id])
	profile["ports"] = d.macsecUsers("mkaProfile", fmt.Sprint(profile["name"]))
	return profile
}

// patchMacsecGlobal: the measured switch answered 204 to {"enabled":false}
// and kept reporting true, and refused {"enabled":true} with 422 "MACsec flag
// cannot be enabled when PTP is enabled.". The reason is not known. The
// simulated device answers like that while it has no license, only because
// that is the one switch that was measured; with a license it stores the
// value (ASSUMED).
func (d *Device) patchMacsecGlobal(w http.ResponseWriter, path string, body []byte) {
	patch, err := decodeSettings(body, map[string]any{"enabled": "bool"})
	if err != nil {
		writeError(w, http.StatusBadRequest, path, err.Error())
		return
	}
	enabled, ok := patch["enabled"].(bool)
	switch {
	case !ok:
	case !d.macsecUnlicensed:
		d.macsecDisabled = !enabled
	case enabled:
		writeError(w, http.StatusUnprocessableEntity, path, "MACsec flag cannot be enabled when PTP is enabled.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (d *Device) createMacsecAssociation(w http.ResponseWriter, path string, body []byte) {
	settings, err := decodeSettings(body, map[string]any{
		"name": "string", "key": map[string]any{"value": "string", "parity": "string", "encrypted": "bool"},
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, path, err.Error())
		return
	}
	name, hasName := settings["name"].(string)
	key, _ := settings["key"].(map[string]any)
	value, hasValue := key["value"].(string)
	parity, hasParity := key["parity"].(string)
	switch {
	case !hasName: // OpenAPI: name and key are required
		writeError(w, http.StatusBadRequest, path, "'name' is a required property")
	case key == nil:
		writeError(w, http.StatusBadRequest, path, "'key' is a required property")
	case !hasValue: // OpenAPI: value is required
		writeError(w, http.StatusBadRequest, path, "'value' is a required property - 'key'")
	case hasParity && !slices.Contains([]string{"ODD", "EVEN", "NONE"}, parity): // OpenAPI enum
		writeError(w, http.StatusBadRequest, path, fmt.Sprintf("'%s' is not one of ['ODD', 'EVEN', 'NONE'] - 'key.parity'", parity))
	case len(name) > 32: // measured
		writeError(w, http.StatusBadRequest, path, fmt.Sprintf("'%s' is too long - 'name'", name))
	case len(name) < 5: // measured; checked before the license
		writeError(w, http.StatusUnprocessableEntity, path, "MACsec connectivity-association name must be at least 5 characters")
	case d.macsecUnlicensed: // measured
		writeError(w, http.StatusUnprocessableEntity, path, macsecLicenseText)
	case d.macsecEchoKey: // test switch
		writeError(w, http.StatusUnprocessableEntity, path, "Invalid key value '"+value+"'")
	case value == "": // ASSUMED: the accepted key format is not known
		writeError(w, http.StatusUnprocessableEntity, path, "MACsec connectivity-association key must not be empty")
	case d.macsecAssociations[name] != nil: // ASSUMED
		writeError(w, http.StatusUnprocessableEntity, path, "MACsec connectivity-association with name "+name+" already exists")
	default: // ASSUMED
		d.macsecAssociations[name] = &macsecAssociation{name: name, value: value, parity: key["parity"], encrypted: key["encrypted"]}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (d *Device) macsecAssociation(w http.ResponseWriter, method, path, name string) {
	association, exists := d.macsecAssociations[name]
	switch {
	case method != http.MethodGet && method != http.MethodDelete: // measured for PATCH and PUT
		writeError(w, http.StatusMethodNotAllowed, path, "The method is not allowed for the requested URL.")
	case method == http.MethodDelete && d.macsecUnlicensed: // measured
		writeError(w, http.StatusUnprocessableEntity, path, macsecLicenseText)
	case !exists: // measured for GET, ASSUMED for DELETE
		writeError(w, http.StatusNotFound, path, "MACsec connectivity-association with name "+name+" does not exist")
	case method == http.MethodGet: // ASSUMED
		writeJSON(w, d.macsecAssociationJSON(association))
	case len(d.macsecUsers("connectivityAssociation", name)) != 0: // ASSUMED
		writeError(w, http.StatusUnprocessableEntity, path, "MACsec connectivity-association "+name+" is in use by a port")
	default: // ASSUMED
		delete(d.macsecAssociations, name)
		w.WriteHeader(http.StatusNoContent)
	}
}

var macsecProfileFields = map[string]any{
	"cipherSuite": "string", "includeSCIEnabled": "bool", "offsetValue": "string",
	"replayProtectEnabled": "bool", "replayProtectWindow": "int",
}

var macsecOffsets = []string{"NONE", "IPv4_OFFSET", "IPv6_OFFSET"}

// macsecProfileError checks the settings of a profile create or update the
// way the device's request validation does.
func macsecProfileError(settings map[string]any) string {
	if _, ok := settings["cipherSuite"]; ok { // measured, in POST and PATCH
		return "Property is read-only - 'cipherSuite'"
	}
	// measured for 3; the OpenAPI allows 0, or 5 to 500
	if window, ok := settings["replayProtectWindow"].(int64); ok && window != 0 && (window < 5 || window > 500) {
		return fmt.Sprintf("%d is not valid under any of the given schemas - 'replayProtectWindow'", window)
	}
	if offset, ok := settings["offsetValue"].(string); ok && !slices.Contains(macsecOffsets, offset) { // OpenAPI enum
		return fmt.Sprintf("'%s' is not one of ['NONE', 'IPv4_OFFSET', 'IPv6_OFFSET'] - 'offsetValue'", offset)
	}
	return ""
}

func (d *Device) createMacsecProfile(w http.ResponseWriter, path string, body []byte) {
	fields := maps.Clone(macsecProfileFields)
	fields["id"], fields["name"] = "int", "string"
	settings, err := decodeSettings(body, fields)
	if err != nil {
		writeError(w, http.StatusBadRequest, path, err.Error())
		return
	}
	id, hasID := settings["id"].(int64)
	name, hasName := settings["name"].(string)
	message := macsecProfileError(settings)
	switch {
	case message != "":
	case !hasID: // measured
		message = "'id' is a required property"
	case !hasName: // measured
		message = "'name' is a required property"
	case id > 512: // measured
		message = fmt.Sprintf("%d is greater than the maximum of 512 - 'id'", id)
	case id < 1: // OpenAPI
		message = fmt.Sprintf("%d is less than the minimum of 1 - 'id'", id)
	case len(name) > 16: // measured
		message = fmt.Sprintf("'%s' is too long - 'name'", name)
	case name == "": // OpenAPI
		message = "'' is too short - 'name'"
	}
	switch {
	case message != "":
		writeError(w, http.StatusBadRequest, path, message)
	case d.macsecUnlicensed: // measured
		writeError(w, http.StatusUnprocessableEntity, path, macsecLicenseText)
	case d.macsecProfiles[id] != nil: // ASSUMED
		writeError(w, http.StatusUnprocessableEntity, path, fmt.Sprintf("MACsec MKA profile with id %d already exists", id))
	default: // ASSUMED
		d.macsecProfiles[id] = macsecProfileDefaults(id, name)
		merge(d.macsecProfiles[id], settings)
		w.WriteHeader(http.StatusNoContent)
	}
}

func (d *Device) macsecProfile(w http.ResponseWriter, method, path, rawID string, body []byte) {
	id, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil {
		id = -1 // matches no profile
	}
	missing := "MACsec MKA profile with id " + rawID + " does not exist"
	_, exists := d.macsecProfiles[id]
	switch method {
	case http.MethodGet:
		if !exists { // measured
			writeError(w, http.StatusNotFound, path, missing)
			return
		}
		writeJSON(w, d.macsecProfileJSON(id)) // ASSUMED
	case http.MethodPatch:
		patch, err := decodeSettings(body, macsecProfileFields)
		if err == nil {
			if message := macsecProfileError(patch); message != "" {
				err = fmt.Errorf("%s", message)
			}
		}
		switch {
		case err != nil: // measured: the body is checked before the profile is looked up
			writeError(w, http.StatusBadRequest, path, err.Error())
		case !exists: // measured, without license too
			writeError(w, http.StatusNotFound, path, missing)
		case d.macsecUnlicensed: // not measured: without license no profile can exist
			writeError(w, http.StatusUnprocessableEntity, path, macsecLicenseText)
		default: // ASSUMED
			merge(d.macsecProfiles[id], patch)
			w.WriteHeader(http.StatusNoContent)
		}
	case http.MethodDelete:
		switch {
		case d.macsecUnlicensed: // measured
			writeError(w, http.StatusUnprocessableEntity, path, macsecLicenseText)
		case !exists: // ASSUMED
			writeError(w, http.StatusNotFound, path, missing)
		case len(d.macsecUsers("mkaProfile", fmt.Sprint(d.macsecProfiles[id]["name"]))) != 0: // ASSUMED
			writeError(w, http.StatusUnprocessableEntity, path, fmt.Sprintf("MACsec MKA profile with id %d is in use by a port", id))
		default: // ASSUMED
			delete(d.macsecProfiles, id)
			w.WriteHeader(http.StatusNoContent)
		}
	default:
		writeError(w, http.StatusMethodNotAllowed, path, "The method is not allowed for the requested URL.")
	}
}

// macsecPortFields are the settings of each type (OpenAPI
// StaticMacsecSettingsPerPort and MacsecMKASettingsPerPort).
var macsecPortFields = map[string]map[string]any{
	"STATIC": {"macsecType": "string", "connectivityAssociation": "string", "cipherSuite": "string",
		"enabled": "bool", "encryptionEnabled": "bool", "offsetValue": "string"},
	"MKA": {"macsecType": "string", "connectivityAssociation": "string", "cipherSuite": "string",
		"mkaProfile": "string", "mkaEnabled": "bool", "actorPriority": "int"},
}

// macsecPortDefaults: see the ASSUMED rules at the top.
func macsecPortDefaults(macsecType string) map[string]any {
	if macsecType == "MKA" {
		return map[string]any{"macsecType": macsecType, "cipherSuite": "GCM_AES_128", "mkaEnabled": false, "actorPriority": int64(16)}
	}
	return map[string]any{"macsecType": macsecType, "cipherSuite": "GCM_AES_128", "enabled": false, "encryptionEnabled": false, "offsetValue": "NONE"}
}

func (d *Device) macsecPort(w http.ResponseWriter, method, path, port string, body []byte) {
	current, exists := d.macsecPorts[port]
	switch {
	case method != http.MethodGet && method != http.MethodPut:
		writeError(w, http.StatusMethodNotAllowed, path, "The method is not allowed for the requested URL.")
	case !exists: // measured, for GET and PUT
		writeError(w, http.StatusNotFound, path, "Port with name "+port+" does not exist")
	case method == http.MethodGet:
		writeJSON(w, current) // measured for a port without settings: {}
	default:
		d.putMacsecPort(w, path, port, body)
	}
}

func (d *Device) putMacsecPort(w http.ResponseWriter, path, port string, body []byte) {
	all := maps.Clone(macsecPortFields["STATIC"])
	maps.Copy(all, macsecPortFields["MKA"])
	settings, err := decodeSettings(body, all)
	if err != nil {
		writeError(w, http.StatusBadRequest, path, err.Error())
		return
	}
	macsecType, hasType := settings["macsecType"].(string)
	if !hasType {
		if len(settings) != 0 { // measured
			writeError(w, http.StatusUnprocessableEntity, path, "The following attributes are required: macsecType")
			return
		}
		w.WriteHeader(http.StatusNoContent) // measured: {} is accepted and changes nothing
		return
	}
	fields, known := macsecPortFields[macsecType]
	if !known { // OpenAPI enum
		writeError(w, http.StatusBadRequest, path, fmt.Sprintf("'%s' is not one of ['STATIC', 'MKA'] - 'macsecType'", macsecType))
		return
	}
	for name := range settings {
		if _, ok := fields[name]; !ok { // stricter than the OpenAPI, like unknown fields
			writeError(w, http.StatusBadRequest, path, "unknown field "+name+" for macsecType "+macsecType)
			return
		}
	}
	if message := macsecPortError(settings); message != "" {
		writeError(w, http.StatusBadRequest, path, message)
		return
	}
	// measured: 204 for a body with nothing but macsecType and enabled or
	// mkaEnabled false, and the port reads {} afterwards. ASSUMED: the same
	// body removes the settings of a configured port.
	disable := true
	for name, value := range settings {
		disable = disable && (name == "macsecType" || ((name == "enabled" || name == "mkaEnabled") && value == false))
	}
	association, _ := settings["connectivityAssociation"].(string)
	profile, hasProfile := settings["mkaProfile"].(string)
	switch {
	case disable:
		if !d.macsecKeepOnDisable { // test switch
			d.macsecPorts[port] = map[string]any{}
		}
		w.WriteHeader(http.StatusNoContent)
	case d.macsecUnlicensed:
		// measured for every body with a connectivity association, also one
		// that does not exist; ASSUMED for the other bodies that configure
		// something.
		writeError(w, http.StatusUnprocessableEntity, path, macsecLicenseText)
	case association != "" && d.macsecAssociations[association] == nil: // ASSUMED
		writeError(w, http.StatusUnprocessableEntity, path, "MACsec connectivity-association with name "+association+" does not exist")
	case hasProfile && !d.macsecProfileNamed(profile): // ASSUMED
		writeError(w, http.StatusUnprocessableEntity, path, "MACsec MKA profile with name "+profile+" does not exist")
	case d.macsecPorts[port]["macsecType"] != nil && d.macsecPorts[port]["macsecType"] != macsecType: // ASSUMED, strict on purpose
		writeError(w, http.StatusUnprocessableEntity, path, "MACsec type of a configured port cannot be changed, disable MACsec on the port first")
	default: // ASSUMED: PUT replaces every setting
		replaced := macsecPortDefaults(macsecType)
		merge(replaced, settings)
		d.macsecPorts[port] = replaced
		w.WriteHeader(http.StatusNoContent)
	}
}

// macsecPortError checks the value ranges of the OpenAPI.
func macsecPortError(settings map[string]any) string {
	if suite, ok := settings["cipherSuite"].(string); ok && suite != "GCM_AES_128" && suite != "GCM_AES_256" {
		return fmt.Sprintf("'%s' is not one of ['GCM_AES_128', 'GCM_AES_256'] - 'cipherSuite'", suite)
	}
	if offset, ok := settings["offsetValue"].(string); ok && !slices.Contains(macsecOffsets, offset) {
		return fmt.Sprintf("'%s' is not one of ['NONE', 'IPv4_OFFSET', 'IPv6_OFFSET'] - 'offsetValue'", offset)
	}
	if priority, ok := settings["actorPriority"].(int64); ok && (priority < 0 || priority > 255) {
		return fmt.Sprintf("%d is out of range - 'actorPriority'", priority)
	}
	return ""
}

func (d *Device) macsecProfileNamed(name string) bool {
	for _, profile := range d.macsecProfiles {
		if profile["name"] == name {
			return true
		}
	}
	return false
}
