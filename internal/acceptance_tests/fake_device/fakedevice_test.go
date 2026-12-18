// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package fakedevice

import (
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// call sends one request to the device and returns the status and body.
func call(t *testing.T, d *Device, token, method, path, body string) (int, string) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), method, d.URL()+BasePath+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		request.Header.Set("X-Auth-Token", token)
	}
	response, err := d.server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	out, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, string(out)
}

func login(t *testing.T, d *Device) string {
	t.Helper()
	status, body := call(t, d, "", http.MethodPost, tokenPath, `{"username":"`+Username+`","password":"`+Password+`","ttl":60}`)
	if status != http.StatusOK {
		t.Fatalf("login: HTTP %d %s", status, body)
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil || out.Token == "" {
		t.Fatalf("login response %q: %v", body, err)
	}
	return out.Token
}

func TestAuthentication(t *testing.T) {
	d := New(t)
	if status, _ := call(t, d, "", http.MethodPost, tokenPath, `{"username":"`+Username+`","password":"wrong"}`); status != http.StatusUnauthorized {
		t.Errorf("wrong password: HTTP %d, want 401", status)
	}
	if status, _ := call(t, d, "", http.MethodPost, tokenPath, `{"username":"`+Username+`","password":"`+Password+`","tll":60}`); status != http.StatusBadRequest {
		t.Errorf("unknown login field: HTTP %d, want 400", status)
	}
	if status, _ := call(t, d, "", http.MethodGet, "/v0/configuration/lag", ""); status != http.StatusUnauthorized {
		t.Errorf("no token: HTTP %d, want 401", status)
	}
	if status, _ := call(t, d, "made-up", http.MethodGet, "/v0/configuration/lag", ""); status != http.StatusUnauthorized {
		t.Errorf("unknown token: HTTP %d, want 401", status)
	}
	if status, _ := call(t, d, login(t, d), http.MethodGet, "/v0/configuration/lag", ""); status != http.StatusOK {
		t.Errorf("valid token: HTTP %d, want 200", status)
	}
}

func TestLAGRules(t *testing.T) {
	d := New(t)
	token := login(t, d)
	const lag = "/v0/configuration/lag"
	expect := func(want int, method, path, body string) {
		t.Helper()
		if status, response := call(t, d, token, method, path, body); status != want {
			t.Errorf("%s %s %s: HTTP %d %s, want %d", method, path, body, status, response, want)
		}
	}

	expect(http.StatusNoContent, http.MethodPost, lag, `{"lagId":"5","mode":"LACP","lacpKey":"9","memberPorts":["1:10","1:9"],"loadBalanceAlgo":"L2"}`)
	got, _ := d.LAG("5")
	if got.Name != "MLT-5" || got.LoadBalanceAlgo != "CUSTOM" || got.FlexUni {
		t.Errorf("defaults not applied: %+v", got)
	}
	if _, body := call(t, d, token, http.MethodGet, lag+"/5", ""); !strings.Contains(body, `"memberPorts":["1:9","1:10"]`) {
		t.Errorf("members not returned in port order: %s", body)
	}

	expect(http.StatusBadRequest, http.MethodPost, lag, `{"lagId":"5"}`)                                // duplicate
	expect(http.StatusBadRequest, http.MethodPost, lag, `{"lagId":"513"}`)                              // out of range
	expect(http.StatusUnprocessableEntity, http.MethodPost, lag, `{"lagId":"6","memberPorts":["1:9"]}`) // port in use (F-8)
	expect(http.StatusUnprocessableEntity, http.MethodPost, lag, `{"lagId":"6","mode":"LACP"}`)         // LACP without key (F-7)
	expect(http.StatusUnprocessableEntity, http.MethodPost, lag, `{"lagId":"6","mode":"VLACP"}`)        // VLACP without key (F-7)
	expect(http.StatusBadRequest, http.MethodPost, lag, `{"lagId":"6","memberPorts":["9:99"]}`)         // unknown port
	expect(http.StatusBadRequest, http.MethodPost, lag, `{"lagId":"6","mode":"HEALTH_CHECK"}`)          // EXOS only
	expect(http.StatusBadRequest, http.MethodPost, lag, `{"lagId":"6","lagName":"wrong field"}`)        // unknown field
	expect(http.StatusBadRequest, http.MethodPatch, lag+"/5", `{"mode":"STATIC"}`)                      // not patchable
	expect(http.StatusBadRequest, http.MethodPost, lag, `{"lagid":"8"}`)                                // field name case
	expect(http.StatusBadRequest, http.MethodPatch, lag+"/5", `{"lacpkey":"10"}`)                       // field name case

	expect(http.StatusNoContent, http.MethodPatch, lag+"/5", `{"flexUni":true}`)
	expect(http.StatusBadRequest, http.MethodDelete, lag+"/5", "") // flex-uni enabled
	expect(http.StatusNoContent, http.MethodPatch, lag+"/5", `{"name":"renamed"}`)
	if got, _ := d.LAG("5"); got.FlexUni || got.Name != "renamed" {
		t.Errorf("a PATCH without flexUni must reset it: %+v", got)
	}
	expect(http.StatusNoContent, http.MethodDelete, lag+"/5", "")
	expect(http.StatusNotFound, http.MethodGet, lag+"/5", "")

	d.SetLAG(LAG{ID: "7"})
	expect(http.StatusBadRequest, http.MethodPatch, lag+"/7", `{"flexUni":true}`)               // LACP key 0
	expect(http.StatusBadRequest, http.MethodPatch, lag+"/7", `{"lacpKey":"9","flexUni":true}`) // current key 0
	if got, _ := d.LAG("7"); got.LACPKey != "0" || got.FlexUni {
		t.Errorf("a rejected PATCH changed the LAG: %+v", got)
	}
}

func TestAutosenseRules(t *testing.T) {
	d := New(t)
	d.AddISIDs(100) // the auto-sense I-SID fields accept only an I-SID that exists (F-18)
	token := login(t, d)
	expect := func(want int, method, path, body string) {
		t.Helper()
		if status, response := call(t, d, token, method, path, body); status != want {
			t.Errorf("%s %s %s: HTTP %d %s, want %d", method, path, body, status, response, want)
		}
	}

	expect(http.StatusNoContent, http.MethodPatch, "/v0/configuration/autosense", `{"waitInterval":40,"fabricAttach":{"ovs":{"isid":100}}}`)
	settings := d.Autosense()
	ovs, _ := settings["fabricAttach"].(map[string]any)["ovs"].(map[string]any)
	if settings["waitInterval"] != int64(40) || ovs["isid"] != int64(100) || ovs["status"] != "AUTO" {
		t.Errorf("nested PATCH not merged: %#v", settings)
	}
	expect(http.StatusBadRequest, http.MethodPatch, "/v0/configuration/autosense", `{"isis":{"l1metric":10}}`)
	expect(http.StatusBadRequest, http.MethodPatch, "/v0/configuration/autosense", `{"waitInterval":"40"}`)
	expect(http.StatusBadRequest, http.MethodPatch, "/v0/configuration/autosense", `{"fabricAttach":true}`)

	expect(http.StatusNoContent, http.MethodPatch, "/v0/configuration/autosense/port/1:3", `{"enable":false,"nsi":7}`)
	if port, _ := d.AutosensePort("1:3"); port["enable"] != false || port["nsi"] != int64(7) || port["waitInterval"] != int64(35) {
		t.Errorf("port PATCH not merged: %#v", port)
	}
	expect(http.StatusBadRequest, http.MethodPatch, "/v0/configuration/autosense/port/1:3", `{"waitInterval":1}`)
	expect(http.StatusNotFound, http.MethodGet, "/v0/configuration/autosense/port/9:99", "")
}

// TestAutosenseL1MetricRules checks the IS-IS L1 metric rules of the switch
// (Device_check_results.md F-19): l1Metric is refused while the metric is on
// auto or being turned on, the whole PATCH is refused, and turning auto on sets
// the metric to 10.
func TestAutosenseL1MetricRules(t *testing.T) {
	d := New(t)
	token := login(t, d)
	patch := func(want int, body string) {
		t.Helper()
		if status, response := call(t, d, token, http.MethodPatch, "/v0/configuration/autosense", body); status != want {
			t.Errorf("PATCH %s: HTTP %d %s, want %d", body, status, response, want)
		}
	}
	metric := func() (any, any) {
		isis, ok := d.Autosense()["isis"].(map[string]any)
		if !ok {
			t.Fatal("the device has no isis settings")
		}
		return isis["l1Metric"], isis["l1MetricAutoEnabled"]
	}

	// On auto (the factory state): a metric is refused, with the rest of the PATCH.
	patch(http.StatusUnprocessableEntity, `{"waitInterval":40,"isis":{"l1Metric":100}}`)
	if d.Autosense()["waitInterval"] != int64(35) {
		t.Error("a refused PATCH changed waitInterval")
	}
	// Off auto, a metric is accepted.
	patch(http.StatusNoContent, `{"isis":{"l1Metric":100,"l1MetricAutoEnabled":false}}`)
	if value, auto := metric(); value != int64(100) || auto != false {
		t.Errorf("metric = %v, auto = %v; want 100, false", value, auto)
	}
	// Turning auto on together with a metric is refused.
	patch(http.StatusUnprocessableEntity, `{"isis":{"l1Metric":10,"l1MetricAutoEnabled":true}}`)
	// Turning auto on alone sets the metric to 10.
	patch(http.StatusNoContent, `{"isis":{"l1MetricAutoEnabled":true}}`)
	if value, auto := metric(); value != int64(10) || auto != true {
		t.Errorf("metric = %v, auto = %v; want 10, true", value, auto)
	}
	// The IS-IS hello key is returned with none set, as the switch does.
	helloAuth, ok := d.Autosense()["isis"].(map[string]any)["helloAuth"].(map[string]any)
	if !ok || helloAuth["type"] != "NONE" {
		t.Errorf("helloAuth = %#v, want an empty key with type NONE", helloAuth)
	}
}

func TestFailNextAndRequestLog(t *testing.T) {
	d := New(t)
	token := login(t, d)
	d.ResetRequests()
	d.FailNext(http.MethodGet, "/v0/state/openapi", http.StatusServiceUnavailable, 1)
	if status, _ := call(t, d, token, http.MethodGet, "/v0/state/openapi", ""); status != http.StatusServiceUnavailable {
		t.Errorf("injected failure: HTTP %d, want 503", status)
	}
	if status, _ := call(t, d, token, http.MethodGet, "/v0/state/openapi", ""); status != http.StatusOK {
		t.Errorf("after the injected failure: HTTP %d, want 200", status)
	}
	if got := d.CountRequests(http.MethodGet, "/v0/state/openapi"); got != 2 {
		t.Errorf("logged %d requests, want 2", got)
	}
}

func TestSortedPorts(t *testing.T) {
	got := sortedPorts([]string{"2:1", "1:10", "1:9", "1:9:2", "1:9:1"})
	want := []string{"1:9", "1:9:1", "1:9:2", "1:10", "2:1"}
	if !slices.Equal(got, want) {
		t.Errorf("sortedPorts = %v, want %v", got, want)
	}
}

// TestErrorFormat checks errors use the device's top-level format (device
// check F-9) and carry a debugLog, so tests can check it is never shown.
func TestErrorFormat(t *testing.T) {
	d := New(t)
	status, body := call(t, d, login(t, d), http.MethodGet, "/v0/configuration/autosense/port/9:99", "")
	var got struct {
		DebugLog     string `json:"debugLog"`
		ErrorCode    int    `json:"errorCode"`
		ErrorMessage string `json:"errorMessage"`
		Resource     string `json:"resource"`
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatalf("decode %q: %v", body, err)
	}
	if status != http.StatusNotFound || got.ErrorCode != 404 || got.ErrorMessage != "Not Found" ||
		got.DebugLog == "" || got.Resource != BasePath+"/v0/configuration/autosense/port/9:99" {
		t.Errorf("HTTP %d %+v, want the device's 404 format", status, got)
	}
}

// TestEthernetRules checks the Ethernet endpoints against the rules from the
// OpenAPI and the Ansible collection.
func TestEthernetRules(t *testing.T) {
	d := New(t)
	token := login(t, d)
	expect := func(want int, method, path, body string) string {
		t.Helper()
		status, response := call(t, d, token, method, path, body)
		if status != want {
			t.Errorf("%s %s %s: HTTP %d %s, want %d", method, path, body, status, response, want)
		}
		return response
	}

	expect(http.StatusNoContent, http.MethodPatch, "/v0/configuration/ports/1:3", `{"description":"uplink","speed":"1G","debounceTimer":5,"autoAdvertisementsList":["1000-FULL"],"vimGroupSpeedOnly":true}`)
	if port, _ := d.EthernetPort("1:3"); port["description"] != "uplink" || port["debounceTimer"] != int64(5) || port["vimGroupSpeedOnly"] != nil {
		t.Errorf("port 1:3 after PATCH: %v (vimGroupSpeedOnly is a request option, not stored)", port)
	}
	expect(http.StatusNotFound, http.MethodGet, "/v0/configuration/ports/9:99", "")
	expect(http.StatusNotFound, http.MethodPatch, "/v0/configuration/ports/9:99", `{"enabled":false}`)
	expect(http.StatusBadRequest, http.MethodPatch, "/v0/configuration/ports/1:3", `{"jumboEnable":true}`)
	expect(http.StatusBadRequest, http.MethodPatch, "/v0/configuration/ports/1:3", `{"speed":"3G"}`)
	expect(http.StatusBadRequest, http.MethodPatch, "/v0/configuration/ports/1:3", `{"debounceTimer":300001}`)
	expect(http.StatusBadRequest, http.MethodPatch, "/v0/configuration/ports/1:3", `{"autoAdvertisementsList":["1000-QUARTER"]}`)
	expect(http.StatusBadRequest, http.MethodPatch, "/v0/configuration/ports/1:3", `{"description":"`+strings.Repeat("x", 256)+`"}`)

	// F-22: with portMode false, a native VLAN the port is not a member of is
	// ignored without an error, and 0 is accepted (9.3.2 and 9.4.1).
	expect(http.StatusNoContent, http.MethodPatch, "/v0/configuration/ports/1:3", `{"nativeVlan":10,"description":"x"}`)
	if port, _ := d.EthernetPort("1:3"); port["nativeVlan"] != int64(0) || port["description"] != "x" {
		t.Errorf("nativeVlan 10 without membership: got %v, want ignored (0) and the rest applied", port)
	}
	expect(http.StatusNoContent, http.MethodPatch, "/v0/configuration/ports/1:3", `{"nativeVlan":0}`)
	// With portMode true (in the same PATCH or already set), both are
	// refused and nothing is applied (9.3.2).
	refused := expect(http.StatusUnprocessableEntity, http.MethodPatch, "/v0/configuration/ports/1:3", `{"nativeVlan":10,"portMode":true,"description":"y"}`)
	if !strings.Contains(refused, "Port with name 1:3 is not member of VLAN ID 10") {
		t.Errorf("nativeVlan 10 with portMode true: got %s", refused)
	}
	if port, _ := d.EthernetPort("1:3"); port["portMode"] != false || port["description"] != "x" {
		t.Errorf("refused PATCH applied: %v", port)
	}
	d.SetPortVLANs("1:3", 10)
	expect(http.StatusNoContent, http.MethodPatch, "/v0/configuration/ports/1:3", `{"nativeVlan":10,"portMode":true}`)
	if port, _ := d.EthernetPort("1:3"); port["nativeVlan"] != int64(10) {
		t.Errorf("nativeVlan as a member: got %v, want 10", port["nativeVlan"])
	}
	expect(http.StatusUnprocessableEntity, http.MethodPatch, "/v0/configuration/ports/1:3", `{"nativeVlan":0}`)
	if port, _ := d.EthernetPort("1:3"); port["nativeVlan"] != int64(10) {
		t.Errorf("nativeVlan 0 with portMode true: got %v, want refused (10 kept)", port["nativeVlan"])
	}
	// With portMode false, 0 is accepted but does not clear it (9.3.2).
	expect(http.StatusNoContent, http.MethodPatch, "/v0/configuration/ports/1:3", `{"portMode":false}`)
	expect(http.StatusNoContent, http.MethodPatch, "/v0/configuration/ports/1:3", `{"nativeVlan":0}`)
	if port, _ := d.EthernetPort("1:3"); port["nativeVlan"] != int64(10) {
		t.Errorf("nativeVlan 0 with portMode false: got %v, want ignored (10 kept)", port["nativeVlan"])
	}
	// Only removing the port from the VLAN (on the CLI) clears it.
	d.SetPortVLANs("1:3")
	if port, _ := d.EthernetPort("1:3"); port["nativeVlan"] != int64(0) {
		t.Errorf("nativeVlan after leaving VLAN 10: got %v, want 0", port["nativeVlan"])
	}

	if list := expect(http.StatusOK, http.MethodGet, "/v0/configuration/ports", ""); !strings.Contains(list, `"name":"1:48"`) {
		t.Errorf("port list without 1:48: %.200s", list)
	}

	expect(http.StatusNoContent, http.MethodPatch, "/v0/configuration/ports/global", `{"flowControlMode":true,"advancedFeatureBandwidthReservation":"LOW"}`)
	expect(http.StatusBadRequest, http.MethodPatch, "/v0/configuration/ports/global", `{"flowControlModeOperStatus":true}`)
	expect(http.StatusBadRequest, http.MethodPatch, "/v0/configuration/ports/global", `{"advancedFeatureBandwidthReservation":"MAX"}`)

	expect(http.StatusNoContent, http.MethodPatch, "/v0/configuration/link-flap-detect/global", `{"enabled":true,"interval":30,"threshold":5}`)
	expect(http.StatusBadRequest, http.MethodPatch, "/v0/configuration/link-flap-detect/global", `{"interval":1}`)
	expect(http.StatusBadRequest, http.MethodPatch, "/v0/configuration/link-flap-detect/global", `{"threshold":10000}`)
	expect(http.StatusMethodNotAllowed, http.MethodDelete, "/v0/configuration/ports/1:3", "")
	if flap := d.LinkFlap(); flap["interval"] != int64(30) || flap["threshold"] != int64(5) || flap["enabled"] != true {
		t.Errorf("link-flap after PATCH: %v", flap)
	}

	d.PatchEthernetPort("1:4", map[string]any{"enabled": false, "eee": true})
	if states := expect(http.StatusOK, http.MethodGet, "/v0/state/link-flap-detect", ""); !strings.Contains(states, `"port":"1:4","portAdminState":"DISABLED"`) {
		t.Errorf("link-flap state of a disabled port: %.300s", states)
	}
	if states := expect(http.StatusOK, http.MethodGet, "/v0/state/eee/ports", ""); !strings.Contains(states, `"eeeStatus":"ENABLED"`) {
		t.Errorf("EEE state of a port with eee on: %.300s", states)
	}
	expect(http.StatusOK, http.MethodGet, "/v1/state/ports/1:3", "")
	expect(http.StatusNotFound, http.MethodGet, "/v1/state/ports/9:99", "")
}

// TestLoginTTLRange checks the ttl range and the RFC 7807 answer that FE 9.3.2
// gives outside it (Device_check_results.md run 3).
func TestLoginTTLRange(t *testing.T) {
	d := New(t)
	for ttl, want := range map[string]struct {
		status int
		detail string
	}{
		"59":    {http.StatusBadRequest, "59 is less than the minimum of 60 - 'ttl'"},
		"60":    {http.StatusOK, ""},
		"86400": {http.StatusOK, ""},
		"86401": {http.StatusBadRequest, "86401 is greater than the maximum of 86400 - 'ttl'"},
	} {
		status, body := call(t, d, "", http.MethodPost, tokenPath, `{"username":"`+Username+`","password":"`+Password+`","ttl":`+ttl+`}`)
		if status != want.status {
			t.Errorf("ttl %s: HTTP %d, want %d", ttl, status, want.status)
		}
		if want.detail != "" && !strings.Contains(body, `"detail":"`+want.detail+`"`) {
			t.Errorf("ttl %s: body %s, want detail %q", ttl, body, want.detail)
		}
	}
}

// TestEthernetFactoryValues checks the Ethernet values of an unconfigured
// device against what Fabric Engine 9.4.1 returned (Device_check_results.md
// #24); hardware values (speed, advertisements, FEC) are left out.
func TestEthernetFactoryValues(t *testing.T) {
	d := New(t)
	token := login(t, d)
	get := func(path string) any {
		t.Helper()
		status, body := call(t, d, token, http.MethodGet, path, "")
		if status != http.StatusOK {
			t.Fatalf("GET %s: HTTP %d %s", path, status, body)
		}
		var value any
		if err := json.Unmarshal([]byte(body), &value); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		return value
	}
	expectFields := func(path string, got any, want map[string]any) {
		t.Helper()
		object, ok := got.(map[string]any)
		if !ok {
			t.Fatalf("%s: %v is not an object", path, got)
		}
		for name, value := range want {
			if !reflect.DeepEqual(object[name], value) {
				t.Errorf("%s %s = %#v, want %#v", path, name, object[name], value)
			}
		}
	}
	expectFields(portsPath+"/1:20", get(portsPath+"/1:20"), map[string]any{
		"nativeVlan": float64(0), "portLockedForConfigChange": false, "description": "", "enabled": true,
	})
	expectFields(portGlobalPath, get(portGlobalPath), map[string]any{
		"advancedFeatureBandwidthReservation": "LOW", "advancedFeatureBandwidthReservationStatus": "LOW",
		"flowControlMode": false, "flowControlModeOperStatus": false, "globalPortLockedForConfigChange": false,
	})
	expectFields(linkFlapPath, get(linkFlapPath), map[string]any{
		"enabled": true, "disablePort": true, "generateTrap": true, "interval": float64(60), "threshold": float64(20),
	})
	expectFields(portStatePath+"/1:20", get(portStatePath+"/1:20"), map[string]any{
		"operState": "DOWN", "operDuplex": "NONE", "operSpeed": "0M", "ifIndex": float64(211), "localName": "1/20",
		"silkscreenName": "20", "rateLimitDropCounter": float64(0), "transceiverType": "NONE",
	})
	for _, path := range []string{linkFlapStatePath, eeeStatePath} {
		list, ok := get(path).([]any)
		if !ok || len(list) != 49 {
			t.Fatalf("%s: want mgmt and 48 ports, got %v", path, list)
		}
		first := map[string]any{"port": "mgmt", "enabled": true, "lastLinkFlapTime": float64(0)}
		if path == eeeStatePath {
			first = map[string]any{"name": "mgmt"}
			if entry, ok := list[0].(map[string]any); ok {
				expectFields(path+" mgmt", entry["settings"], map[string]any{"eeeStatus": "UNSUPPORTED"})
			}
		}
		expectFields(path+"[0]", list[0], first)
	}
}

// TestAutosenseISIDRules checks the switch's I-SID rules
// (Device_check_results.md F-18 run 2).
func TestAutosenseISIDRules(t *testing.T) {
	d := New(t)
	token := login(t, d)
	patch := func(want int, body, message string) {
		t.Helper()
		status, response := call(t, d, token, http.MethodPatch, "/v0/configuration/autosense", body)
		if status != want || !strings.Contains(response, message) {
			t.Errorf("PATCH %s: HTTP %d %s, want %d %q", body, status, response, want, message)
		}
	}
	const missing = `"Invalid i-sid,this i-sid does not exist"`
	for _, body := range []string{
		`{"waitInterval":40,"onboardingIsid":1234}`,
		`{"dataIsid":1234}`,
		`{"fabricAttach":{"camera":{"isid":1234}}}`,
		`{"fabricAttach":{"ovs":{"isid":1234}}}`,
		`{"fabricAttach":{"wapType1":{"isid":1234}}}`,
		`{"fabricAttach":{"proxy":{"noAuthIsid":1234}}}`,
	} {
		patch(http.StatusUnprocessableEntity, body, missing)
	}
	if d.Autosense()["waitInterval"] != int64(35) {
		t.Error("a refused PATCH changed waitInterval: the device refuses the whole PATCH")
	}
	patch(http.StatusNoContent, `{"dataIsid":15999999}`, "") // the onboarding I-SID exists
	d.AddISIDs(1234)
	patch(http.StatusNoContent, `{"onboardingIsid":1234,"dataIsid":0}`, "")

	patch(http.StatusUnprocessableEntity, `{"voice":{"isid":5000}}`, "The specified vlan id is out of range (1-4094). Please select another vlan id value")
	patch(http.StatusUnprocessableEntity, `{"fabricAttach":{"proxy":{"mgmtIsid":5000}}}`, "Invalid VLAN ID")
	patch(http.StatusUnprocessableEntity, `{"fabricAttach":{"proxy":{"ringMgmtIsid":5000,"ringMgmtCvid":0}}}`, "Invalid VLAN ID")
	patch(http.StatusNoContent, `{"voice":{"isid":5000,"cvid":3991}}`, "") // any I-SID, with a C-VID
	patch(http.StatusNoContent, `{"fabricAttach":{"proxy":{"mgmtIsid":5000,"mgmtCvid":3991}}}`, "")
	patch(http.StatusNoContent, `{"voice":{"dot1xLldpAuthEnabled":true}}`, "") // the C-VID stays set
	patch(http.StatusUnprocessableEntity, `{"voice":{"cvid":0}}`, "The specified vlan id is out of range (1-4094). Please select another vlan id value")
	patch(http.StatusNoContent, `{"voice":{"isid":0,"cvid":0}}`, "") // the reset
}

// TestLinkFlapRules checks link-flap detection against Fabric Engine
// (Device_check_results.md F-23): enabled is always generateTrap or
// disablePort.
func TestLinkFlapRules(t *testing.T) {
	d := New(t)
	token := login(t, d)
	step := func(body string, wantStatus int, want map[string]any) {
		t.Helper()
		status, response := call(t, d, token, http.MethodPatch, linkFlapGlobalPath, body)
		if status != wantStatus {
			t.Fatalf("PATCH %s: HTTP %d %s, want %d", body, status, response, wantStatus)
		}
		got := d.LinkFlap()
		for name, value := range want {
			if got[name] != value {
				t.Errorf("after PATCH %s: %s = %v, want %v", body, name, got[name], value)
			}
		}
	}
	off := map[string]any{"enabled": false, "generateTrap": false, "disablePort": false}
	step(`{"enabled":false,"generateTrap":true,"disablePort":true}`, http.StatusNoContent, off)
	step(`{"enabled":true}`, http.StatusUnprocessableEntity, off)
	step(`{"generateTrap":true}`, http.StatusNoContent, map[string]any{"enabled": true, "generateTrap": true, "disablePort": false})
	step(`{"generateTrap":false,"disablePort":false}`, http.StatusNoContent, off)
	step(`{"enabled":true,"disablePort":true,"interval":30}`, http.StatusNoContent, map[string]any{"enabled": true, "generateTrap": false, "disablePort": true, "interval": int64(30)})
	step(`{"enabled":true}`, http.StatusNoContent, map[string]any{"enabled": true}) // already on: nothing to refuse
}

// TestVLANMembersOfLACPLAG checks the sequence measured on virtual Fabric
// Engine 9.4.0.0 (lacp_vlan_probe.py in the lab tests).
func TestVLANMembersOfLACPLAG(t *testing.T) {
	d := New(t)
	token := login(t, d)
	const vlan, operation = "/v0/configuration/vlan/700", "/v0/operation/vlan/700/interfaces/"
	expect := func(step, wantUntagged, wantTagged string) {
		t.Helper()
		_, body := call(t, d, token, http.MethodGet, vlan, "")
		var got struct {
			Untagged json.RawMessage `json:"untaggedInterfaces"`
			Tagged   json.RawMessage `json:"taggedInterfaces"`
		}
		if err := json.Unmarshal([]byte(body), &got); err != nil {
			t.Fatal(err)
		}
		if string(got.Untagged) != wantUntagged || string(got.Tagged) != wantTagged {
			t.Errorf("%s: untagged %s, tagged %s; want %s and %s", step, got.Untagged, got.Tagged, wantUntagged, wantTagged)
		}
		if _, list := call(t, d, token, http.MethodGet, "/v0/configuration/vlan", ""); !strings.Contains(list, `"untaggedInterfaces":`+wantUntagged) {
			t.Errorf("%s: the VLAN list reports %s, want untagged %s", step, list, wantUntagged)
		}
	}
	change := func(name, body, want string) {
		t.Helper()
		if status, response := call(t, d, token, http.MethodPost, operation+name, body); status != http.StatusMultiStatus || strings.TrimSpace(response) != want {
			t.Errorf("%s %s: HTTP %d %s, want 207 %s", name, body, status, response, want)
		}
	}
	const (
		port13 = `{"interfaceName":"1:13","interfaceType":"PORT"}`
		port20 = `{"interfaceName":"1:20","interfaceType":"PORT"}`
		lag13  = `{"interfaceName":"13","interfaceType":"LAG"}`
		ok     = `[{"statusCode":200}]`
	)
	if status, body := call(t, d, token, http.MethodPost, "/v0/configuration/vrf/GlobalRouter/vlan",
		`{"id":700,"vlanType":"PORT_MSTP_RSTP","untaggedInterfaces":[`+port13+`,`+port20+`],"taggedInterfaces":[{"interfaceName":"1:14","interfaceType":"PORT"}]}`); status != http.StatusNoContent {
		t.Fatalf("create VLAN: HTTP %d %s", status, body)
	}
	const tagged14 = `[{"interfaceName":"1:14","interfaceType":"PORT"}]`
	expect("no LAG", `[`+port13+`,`+port20+`]`, tagged14)

	d.SetLACPUp("13", true) // no such LAG yet
	d.SetLAG(LAG{ID: "13", Mode: "LACP", LACPKey: "13", MemberPorts: []string{"1:13", "1:14"}})
	d.SetLACPUp("13", false)
	expect("LACP down", `[`+port13+`,`+port20+`]`, tagged14)

	d.SetLACPUp("13", true)
	expect("LACP up", `[`+lag13+`,`+port20+`]`, `[`+lag13+`]`)
	change(":add", `[{"interfaceType":"LAG","interfaceName":"13","tagType":"UNTAG"},{"interfaceType":"PORT","interfaceName":"1:21","tagType":"UNTAG"}]`,
		`[{"errorMessage":"This MLT is used for link aggregation(LACP)","statusCode":422},{"statusCode":200}]`)
	change(":remove", `[{"interfaceType":"PORT","interfaceName":"1:21","tagType":"UNTAG"}]`, ok)
	change(":remove", `[{"interfaceType":"LAG","interfaceName":"13","tagType":"UNTAG"}]`, ok)
	expect("LAG removed", `[`+port20+`]`, `[`+lag13+`]`)
	change(":add", `[{"interfaceType":"PORT","interfaceName":"1:13","tagType":"UNTAG"}]`, ok)
	expect("port added", `[`+port20+`,`+lag13+`]`, `[`+lag13+`]`)

	d.SetLACPUp("13", false)
	expect("LACP down again", `[`+port20+`,`+port13+`]`, tagged14)

	// A STATIC LAG is a VLAN member itself, whatever SetLACPUp says.
	d.SetLAG(LAG{ID: "20", MemberPorts: []string{"1:20"}})
	d.SetLACPUp("20", true)
	expect("static LAG", `[`+port20+`,`+port13+`]`, tagged14)
	change(":add", `[{"interfaceType":"LAG","interfaceName":"20","tagType":"TAG"}]`, ok)
	expect("static LAG added", `[`+port20+`,`+port13+`]`, `[{"interfaceName":"1:14","interfaceType":"PORT"},{"interfaceName":"20","interfaceType":"LAG"}]`)

	// Deleting the LAG ends its LACP: a new LAG with the same ID starts down.
	d.SetLACPUp("13", true)
	d.DeleteLAG("13")
	d.SetLAG(LAG{ID: "13", Mode: "LACP", LACPKey: "13", MemberPorts: []string{"1:13"}})
	expect("LAG created again", `[`+port20+`,`+port13+`]`, `[{"interfaceName":"1:14","interfaceType":"PORT"},{"interfaceName":"20","interfaceType":"LAG"}]`)
}
