// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package fakedevice

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func macsecCall(d *Device, method, path, body string) (int, string) {
	response := httptest.NewRecorder()
	d.routeMacsec(response, method, path, []byte(body))
	var answer struct {
		ErrorMessage string `json:"errorMessage"`
	}
	if response.Code >= 300 && json.Unmarshal(response.Body.Bytes(), &answer) == nil {
		return response.Code, answer.ErrorMessage
	}
	return response.Code, strings.TrimSpace(response.Body.String())
}

// TestMacsecWithoutLicense pins the simulated device without license to the
// answers of a virtual Fabric Engine 9.4.0.0 without MACsec license to the
// same requests, in the order they were sent there.
func TestMacsecWithoutLicense(t *testing.T) {
	const (
		key          = `"key":{"value":"0123456789abcdef0123456789abcdef"}`
		associations = macsecPath + "/connectivity-associations"
		profiles     = macsecPath + "/mka/profiles"
		port         = macsecPath + "/ports/1:21"
		license      = "Operation not allowed without a proper license file installed"
	)
	device := New(t)
	device.SetMacsecLicense(false)
	long := strings.Repeat("n", 33)
	for _, test := range []struct {
		method, path, body string
		status             int
		answer             string
	}{
		{http.MethodPatch, macsecPath + "/global", `{"enabled":false}`, 204, ""},
		{http.MethodPatch, macsecPath + "/global", `{"enabled":true}`, 422, "MACsec flag cannot be enabled when PTP is enabled."},

		{http.MethodPost, associations, `{"name":"ca-hex32",` + key + `}`, 422, license},
		{http.MethodPost, associations, `{"name":"ca-odd","key":{"value":"0123","parity":"ODD"}}`, 422, license},
		{http.MethodPost, associations, `{"name":"ca-enc","key":{"value":"0123","encrypted":true}}`, 422, license},
		{http.MethodPost, associations, `{"name":"abcd",` + key + `}`, 422, "MACsec connectivity-association name must be at least 5 characters"},
		{http.MethodPost, associations, `{"name":"` + long + `",` + key + `}`, 400, "'" + long + "' is too long - 'name'"},
		{http.MethodGet, associations + "/nope", "", 404, "MACsec connectivity-association with name nope does not exist"},
		{http.MethodPatch, associations + "/ca-hex32", `{` + key + `}`, 405, "The method is not allowed for the requested URL."},
		{http.MethodPut, associations + "/ca-hex32", `{"name":"ca-hex32",` + key + `}`, 405, "The method is not allowed for the requested URL."},
		{http.MethodDelete, associations + "/ca-hex32", "", 422, license},

		{http.MethodPost, profiles, `{"id":1,"name":"p1"}`, 422, license},
		{http.MethodPost, profiles, `{"id":2,"name":"p2","cipherSuite":"GCM_AES_256","includeSCIEnabled":false}`, 400, "Property is read-only - 'cipherSuite'"},
		{http.MethodPost, profiles, `{"id":3,"name":"p3","replayProtectWindow":3}`, 400, "3 is not valid under any of the given schemas - 'replayProtectWindow'"},
		{http.MethodPost, profiles, `{"id":513,"name":"p5"}`, 400, "513 is greater than the maximum of 512 - 'id'"},
		{http.MethodPost, profiles, `{"id":5,"name":"nnnnnnnnnnnnnnnnn"}`, 400, "'nnnnnnnnnnnnnnnnn' is too long - 'name'"},
		{http.MethodPost, profiles, `{"name":"noid"}`, 400, "'id' is a required property"},
		{http.MethodPost, profiles, `{"id":6}`, 400, "'name' is a required property"},
		{http.MethodPatch, profiles + "/1", `{"replayProtectEnabled":true,"replayProtectWindow":50}`, 404, "MACsec MKA profile with id 1 does not exist"},
		{http.MethodPatch, profiles + "/1", `{"cipherSuite":"GCM_AES_256"}`, 400, "Property is read-only - 'cipherSuite'"},
		{http.MethodGet, profiles + "/99", "", 404, "MACsec MKA profile with id 99 does not exist"},
		{http.MethodDelete, profiles + "/1", "", 422, license},

		{http.MethodGet, port, "", 200, "{}"},
		{http.MethodPut, port, `{"macsecType":"STATIC"}`, 204, ""},
		{http.MethodPut, port, `{"macsecType":"STATIC","connectivityAssociation":"ca-hex32"}`, 422, license},
		{http.MethodPut, port, `{"macsecType":"STATIC","connectivityAssociation":"nope","enabled":true}`, 422, license},
		{http.MethodPut, port, `{"connectivityAssociation":"ca-hex32"}`, 422, "The following attributes are required: macsecType"},
		{http.MethodPut, port, `{"macsecType":"STATIC","enabled":false}`, 204, ""},
		{http.MethodPut, port, `{}`, 204, ""},
		{http.MethodPut, port, `{"macsecType":"MKA","connectivityAssociation":"ca-hex32","mkaProfile":"p1","mkaEnabled":true}`, 422, license},
		{http.MethodPut, port, `{"macsecType":"MKA","mkaEnabled":false}`, 204, ""},
		{http.MethodPut, port, `{"macsecType":"MKA"}`, 204, ""},
		{http.MethodGet, port, "", 200, "{}"},
		{http.MethodPut, macsecPath + "/ports/1:99", `{"macsecType":"STATIC"}`, 404, "Port with name 1:99 does not exist"},
		{http.MethodGet, macsecPath + "/ports/1:99", "", 404, "Port with name 1:99 does not exist"},
	} {
		if status, answer := macsecCall(device, test.method, test.path, test.body); status != test.status || answer != test.answer {
			t.Errorf("%s %s %s: %d %q, want %d %q", test.method, test.path, test.body, status, answer, test.status, test.answer)
		}
	}
	if !device.MacsecEnabled() {
		t.Error("the global setting changed; the measured switch kept reporting true")
	}

	// The lists name every port: without settings as {"port": ...} in the
	// configuration, and without status in the state.
	var configuration struct {
		Enabled                  bool             `json:"enabled"`
		ConnectivityAssociations []any            `json:"connectivityAssociations"`
		MkaProfiles              []any            `json:"mkaProfiles"`
		Ports                    []map[string]any `json:"ports"`
	}
	_, body := macsecCall(device, http.MethodGet, macsecPath, "")
	if err := json.Unmarshal([]byte(body), &configuration); err != nil {
		t.Fatal(err)
	}
	if !configuration.Enabled || len(configuration.ConnectivityAssociations) != 0 || len(configuration.MkaProfiles) != 0 ||
		len(configuration.Ports) != 48 || len(configuration.Ports[4]) != 1 || configuration.Ports[4]["port"] != "1:5" {
		t.Errorf("configuration: %s", body)
	}
	var states []map[string]any
	_, body = macsecCall(device, http.MethodGet, "/v0/state/macsec/ports", "")
	if err := json.Unmarshal([]byte(body), &states); err != nil {
		t.Fatal(err)
	}
	if len(states) != 48 || len(states[0]) != 3 || states[0]["port"] != "1:1" || states[0]["rxSCOKPkts"] != 0.0 || states[0]["txSCEncryptedPkts"] != 0.0 {
		t.Errorf("state: %s", body)
	}
}

// TestMacsecAssumedRules covers the ASSUMED behaviour of a switch with a
// license (see macsec.go), which the lifecycle tests rely on.
func TestMacsecAssumedRules(t *testing.T) {
	const (
		associations = macsecPath + "/connectivity-associations"
		profiles     = macsecPath + "/mka/profiles"
		port         = macsecPath + "/ports/1:1"
	)
	device := New(t)
	for _, test := range []struct {
		method, path, body string
		status             int
		answer             string
	}{
		{http.MethodPost, associations, `{"name":"uplink-ca","key":{"value":"0123","parity":"ODD"}}`, 204, ""},
		{http.MethodPost, associations, `{"name":"uplink-ca","key":{"value":"0123"}}`, 422, "MACsec connectivity-association with name uplink-ca already exists"},
		{http.MethodGet, associations + "/uplink-ca", "", 200, `{"key":{"parity":"ODD","value":"****"},"name":"uplink-ca","ports":[]}`},
		{http.MethodPost, profiles, `{"id":1,"name":"p1","replayProtectWindow":5}`, 204, ""},
		{http.MethodPatch, profiles + "/1", `{"name":"renamed"}`, 400, "unknown field name"},
		{http.MethodPatch, profiles + "/1", `{"offsetValue":"IPv4_OFFSET"}`, 204, ""},
		{http.MethodGet, profiles + "/1", "", 200, `{"cipherSuite":"GCM_AES_128","id":1,"includeSCIEnabled":true,"name":"p1","offsetValue":"IPv4_OFFSET","ports":[],"replayProtectEnabled":false,"replayProtectWindow":5}`},
		{http.MethodPut, port, `{"macsecType":"STATIC","connectivityAssociation":"nope"}`, 422, "MACsec connectivity-association with name nope does not exist"},
		{http.MethodPut, port, `{"macsecType":"STATIC","mkaEnabled":true}`, 400, "unknown field mkaEnabled for macsecType STATIC"},
		{http.MethodPut, port, `{"macsecType":"STATIC","connectivityAssociation":"uplink-ca","enabled":true}`, 204, ""},
		{http.MethodGet, port, "", 200, `{"cipherSuite":"GCM_AES_128","connectivityAssociation":"uplink-ca","enabled":true,"encryptionEnabled":false,"macsecType":"STATIC","offsetValue":"NONE"}`},
		{http.MethodDelete, associations + "/uplink-ca", "", 422, "MACsec connectivity-association uplink-ca is in use by a port"},
		{http.MethodPut, port, `{"macsecType":"MKA","connectivityAssociation":"uplink-ca","mkaProfile":"p1"}`, 422, "MACsec type of a configured port cannot be changed, disable MACsec on the port first"},
		{http.MethodPut, port, `{"macsecType":"STATIC","enabled":false}`, 204, ""},
		{http.MethodGet, port, "", 200, "{}"},
		{http.MethodPut, port, `{"macsecType":"MKA","connectivityAssociation":"uplink-ca","mkaProfile":"nope"}`, 422, "MACsec MKA profile with name nope does not exist"},
		{http.MethodPut, port, `{"macsecType":"MKA","connectivityAssociation":"uplink-ca","mkaProfile":"p1","actorPriority":256}`, 400, "256 is out of range - 'actorPriority'"},
		{http.MethodPut, port, `{"macsecType":"MKA","connectivityAssociation":"uplink-ca","mkaProfile":"p1"}`, 204, ""},
		{http.MethodGet, port, "", 200, `{"actorPriority":16,"cipherSuite":"GCM_AES_128","connectivityAssociation":"uplink-ca","macsecType":"MKA","mkaEnabled":false,"mkaProfile":"p1"}`},
		{http.MethodDelete, profiles + "/1", "", 422, "MACsec MKA profile with id 1 is in use by a port"},
		{http.MethodPut, port, `{"macsecType":"MKA","mkaEnabled":false}`, 204, ""},
		{http.MethodDelete, profiles + "/1", "", 204, ""},
		{http.MethodDelete, profiles + "/1", "", 404, "MACsec MKA profile with id 1 does not exist"},
		{http.MethodDelete, associations + "/uplink-ca", "", 204, ""},
		{http.MethodDelete, associations + "/uplink-ca", "", 404, "MACsec connectivity-association with name uplink-ca does not exist"},
		{http.MethodPatch, macsecPath + "/global", `{"enabled":false}`, 204, ""},
	} {
		if status, answer := macsecCall(device, test.method, test.path, test.body); status != test.status || answer != test.answer {
			t.Errorf("%s %s %s: %d %q, want %d %q", test.method, test.path, test.body, status, answer, test.status, test.answer)
		}
	}
	if device.MacsecEnabled() {
		t.Error("the global setting did not change")
	}
}

// TestMacsecTestSwitches: the three answers nobody has seen that tests can
// turn on.
func TestMacsecTestSwitches(t *testing.T) {
	const (
		associations = macsecPath + "/connectivity-associations"
		port         = macsecPath + "/ports/1:1"
		configured   = `{"cipherSuite":"GCM_AES_128","connectivityAssociation":"uplink-ca","enabled":true,"encryptionEnabled":false,"macsecType":"STATIC","offsetValue":"NONE"}`
	)
	device := New(t)
	device.SetMacsecEchoKeyInErrors(true)
	if status, answer := macsecCall(device, http.MethodPost, associations, `{"name":"uplink-ca","key":{"value":"0123"}}`); status != 422 || answer != "Invalid key value '0123'" {
		t.Errorf("echoed key: %d %q", status, answer)
	}
	device.SetMacsecEchoKeyInErrors(false)
	device.SetMacsecClearKeys(true)
	device.SetMacsecKeepOnDisable(true)
	for _, test := range []struct {
		method, path, body string
		status             int
		answer             string
	}{
		{http.MethodPost, associations, `{"name":"uplink-ca","key":{"value":"0123"}}`, 204, ""},
		{http.MethodGet, associations + "/uplink-ca", "", 200, `{"key":{"value":"0123"},"name":"uplink-ca","ports":[]}`},
		{http.MethodPut, port, `{"macsecType":"STATIC","connectivityAssociation":"uplink-ca","enabled":true}`, 204, ""},
		{http.MethodPut, port, `{"macsecType":"STATIC","enabled":false}`, 204, ""},
		{http.MethodGet, port, "", 200, configured},
	} {
		if status, answer := macsecCall(device, test.method, test.path, test.body); status != test.status || answer != test.answer {
			t.Errorf("%s %s %s: %d %q, want %d %q", test.method, test.path, test.body, status, answer, test.status, test.answer)
		}
	}
	if _, body := macsecCall(device, http.MethodGet, macsecPath, ""); !strings.Contains(body, `"value":"0123"`) {
		t.Errorf("the configuration does not have the clear key: %s", body)
	}
}
