// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package spbm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"terraform-provider-fe/internal/provider/isis"
)

// The vIST settings of fe_isis_global_settings.

func TestIsisVistConfigValidation(t *testing.T) {
	ctx := context.Background()
	address := func(family, text string) map[string]any {
		return map[string]any{"ip_address_type": family, "address": text}
	}
	for name, test := range map[string]struct {
		values map[string]any
		want   string // summary of the only error
	}{
		"vIST":                      {values: map[string]any{"peer_sys_id": "0011.2233.4455", "vist_vlan_id": 4000, "peer_ip_address": address("IPv4", "192.0.2.2"), "virtual_bmac": "02:00:00:00:00:01", "lacp_smlt_sys_id": "02:00:00:00:00:02"}},
		"IS-IS enabled, no vIST":    {values: map[string]any{"sys_admin_state": "ON"}},
		"address without VLAN":      {values: map[string]any{"peer_ip_address": address("IPv4", "192.0.2.2")}},   // the VLAN may be in the state
		"IPv6":                      {values: map[string]any{"peer_ip_address": address("IPv6", "2001:db8::2")}}, // left to the switch, as before
		"IPv4 family mismatch":      {values: map[string]any{"peer_ip_address": address("IPv4", "2001:db8::2")}, want: "Invalid peer IP address"},
		"IPv6 family mismatch":      {values: map[string]any{"peer_ip_address": address("IPv6", "192.0.2.2")}, want: "Invalid peer IP address"},
		"zone rejected":             {values: map[string]any{"peer_ip_address": address("IPv6", "fe80::2%eth0")}, want: "Invalid peer IP address"},
		"bad family":                {values: map[string]any{"peer_ip_address": address("other", "192.0.2.2")}, want: "Invalid peer address type"},
		"bad address":               {values: map[string]any{"peer_ip_address": address("IPv4", "999.0.2.2")}, want: "Invalid peer IP address"},
		"prefix rejected":           {values: map[string]any{"peer_ip_address": address("IPv4", "192.0.2.2/24")}, want: "Invalid peer IP address"},
		"no address with a VLAN":    {values: map[string]any{"vist_vlan_id": 4000, "peer_ip_address": address("IPv4", "0.0.0.0")}, want: "Invalid peer IP address"},
		"bad system ID":             {values: map[string]any{"peer_sys_id": "not-an-id"}, want: "Invalid ISIS system ID"},
		"empty system ID":           {values: map[string]any{"peer_sys_id": ""}, want: "Invalid ISIS system ID"},
		"upper case system ID":      {values: map[string]any{"peer_sys_id": "AABB.CCDD.EEFF"}}, // the same value for the switch
		"upper case MAC addresses":  {values: map[string]any{"virtual_bmac": "02:AA:BB:CC:DD:01", "lacp_smlt_sys_id": "02:AA:BB:CC:DD:02"}},
		"own system ID, upper case": {values: map[string]any{"sys_id": "AABB.CCDD.EEFF"}},
		"removed":                   {values: map[string]any{"vist_vlan_id": 0}},
		"removed, empty values":     {values: map[string]any{"vist_vlan_id": 0, "peer_sys_id": noSysID, "peer_ip_address": address("IPv4", noAddress), "virtual_bmac": noMAC, "lacp_smlt_sys_id": noMAC}},
		"removed with address":      {values: map[string]any{"vist_vlan_id": 0, "peer_ip_address": address("IPv4", "192.0.2.2")}, want: "vIST setting without vIST"},
		"removed with system ID":    {values: map[string]any{"vist_vlan_id": 0, "peer_sys_id": "0011.2233.4455"}, want: "vIST setting without vIST"},
		"removed with virtual BMAC": {values: map[string]any{"vist_vlan_id": 0, "virtual_bmac": "02:00:00:00:00:01"}, want: "vIST setting without vIST"},
		"removed with LACP ID":      {values: map[string]any{"vist_vlan_id": 0, "lacp_smlt_sys_id": "02:00:00:00:00:01"}, want: "vIST setting without vIST"},
		"REMOTE":                    {values: map[string]any{"area_type": "REMOTE", "peer_sys_id": "0011.2233.4455", "vist_vlan_id": 4000, "peer_ip_address": address("IPv4", "192.0.2.2"), "virtual_bmac": "02:00:00:00:00:01", "lacp_smlt_sys_id": "02:00:00:00:00:02"}},
	} {
		t.Run(name, func(t *testing.T) {
			instance := &isisGlobalSettingsResource{}
			values := map[string]any{"area_type": "HOME"}
			for name, value := range test.values {
				values[name] = value
			}
			var response resource.ValidateConfigResponse
			instance.ValidateConfig(ctx, resource.ValidateConfigRequest{Config: tfsdk.Config(spbmAreaTestState(t, instance, values))}, &response)
			if (test.want == "") != (len(response.Diagnostics) == 0) || (test.want != "" && (len(response.Diagnostics) != 1 || response.Diagnostics[0].Summary() != test.want)) {
				t.Fatalf("diagnostics=%v, want %q", response.Diagnostics, test.want)
			}
		})
	}
}

// TestIsisVistSchemaValidators covers the formats that the schema checks.
func TestIsisVistSchemaValidators(t *testing.T) {
	ctx := context.Background()
	var response resource.SchemaResponse
	NewIsisGlobalSettingsResource().Schema(ctx, resource.SchemaRequest{}, &response)
	for _, name := range vistAttributes {
		attribute := response.Schema.Attributes[name]
		if attribute == nil || !attribute.IsOptional() || !attribute.IsComputed() || attribute.GetMarkdownDescription() == "" {
			t.Errorf("%s must be optional and computed, with a description: %+v", name, attribute)
		}
	}
	for _, test := range []struct {
		name, value string
		valid       bool
	}{
		{"virtual_bmac", "02:00:00:00:00:01", true}, {"virtual_bmac", noMAC, true}, {"virtual_bmac", "03:00:00:00:00:01", false}, // multicast
		{"virtual_bmac", "02:00:00:00:00:0A", true}, {"virtual_bmac", "0A:00:00:00:00:0A", true}, {"virtual_bmac", "0B:00:00:00:00:0A", false}, {"virtual_bmac", "0200.0000.0001", false},
		{"lacp_smlt_sys_id", "02:00:00:00:00:01", true}, {"lacp_smlt_sys_id", noMAC, true}, {"lacp_smlt_sys_id", "02:00:00:00:00:0A", true}, {"lacp_smlt_sys_id", "", false},
		{"lacp_smlt_sys_id", "02:00:00:00:00:0g", false},
	} {
		attribute, ok := response.Schema.Attributes[test.name].(resourceschema.StringAttribute)
		if !ok {
			t.Fatalf("%s must be a string", test.name)
		}
		var diagnostics diag.Diagnostics
		for _, check := range attribute.Validators {
			var result validator.StringResponse
			check.ValidateString(ctx, validator.StringRequest{Path: path.Root(test.name), ConfigValue: types.StringValue(test.value)}, &result)
			diagnostics.Append(result.Diagnostics...)
		}
		if diagnostics.HasError() == test.valid {
			t.Errorf("%s = %q: diagnostics %v, want valid = %t", test.name, test.value, diagnostics, test.valid)
		}
	}
}

// vistPlan runs ModifyPlan for a configuration and a state (nil on create),
// with the plan that Terraform has after the plan modifiers of the attributes:
// an attribute that is left out has the value of the state, or is unknown on
// create; virtual_bmac has no such plan modifier.
func vistPlan(t *testing.T, instance *isisGlobalSettingsResource, configured, saved map[string]any) (config tfsdk.Config, state tfsdk.State, response resource.ModifyPlanResponse) {
	t.Helper()
	configState := spbmAreaTestState(t, instance, configured)
	var configValues, stateValues map[string]tftypes.Value
	if err := configState.Raw.As(&configValues); err != nil {
		t.Fatal(err)
	}
	planned := maps.Clone(configValues)
	state = tfsdk.State{Schema: configState.Schema, Raw: tftypes.NewValue(configState.Raw.Type(), nil)}
	if saved != nil {
		state = spbmAreaTestState(t, instance, saved)
		if err := state.Raw.As(&stateValues); err != nil {
			t.Fatal(err)
		}
	}
	for name, value := range planned {
		switch {
		case !value.IsNull():
		case saved != nil && name != "virtual_bmac":
			planned[name] = stateValues[name]
		default:
			planned[name] = tftypes.NewValue(value.Type(), tftypes.UnknownValue)
		}
	}
	plan := tfsdk.Plan{Schema: configState.Schema, Raw: tftypes.NewValue(configState.Raw.Type(), planned)}
	response = resource.ModifyPlanResponse{Plan: plan}
	instance.ModifyPlan(context.Background(), resource.ModifyPlanRequest{Config: tfsdk.Config(configState), Plan: plan, State: state}, &response)
	return tfsdk.Config(configState), state, response
}

func TestIsisVistModifyPlan(t *testing.T) {
	ctx := context.Background()
	address := func(text string) map[string]any {
		return map[string]any{"ip_address_type": "IPv4", "address": text}
	}
	withVist := map[string]any{
		"area_type": "HOME", "sys_admin_state": "ON", "sys_id": "0cca.2bb0.0084", "peer_sys_id": "0011.2233.4455", "vist_vlan_id": 4000,
		"peer_ip_address": address("192.0.2.2"), "virtual_bmac": "0c:bb:4c:b8:00:85", "lacp_smlt_sys_id": noMAC,
	}
	withoutVist := map[string]any{
		"area_type": "HOME", "sys_admin_state": "ON", "sys_id": "0cca.2bb0.0084", "peer_sys_id": noSysID, "vist_vlan_id": 0,
		"peer_ip_address": address(noAddress), "virtual_bmac": noMAC, "lacp_smlt_sys_id": noMAC,
	}
	upperCase, lowerCase := maps.Clone(withVist), maps.Clone(withVist)
	upperCase["peer_sys_id"], upperCase["virtual_bmac"] = "0011.2233.AABB", "0C:BB:4C:B8:00:85"
	lowerCase["peer_sys_id"] = "0011.2233.aabb"
	for name, test := range map[string]struct {
		configured, saved map[string]any
		wantError         string
		wantWarning       bool
		wantPlanned       map[string]string // attribute => value, "?" for unknown
	}{
		// A switch without vIST runs IS-IS.
		"IS-IS enabled without vIST, create": {configured: map[string]any{"sys_admin_state": "ON"}, wantPlanned: map[string]string{"virtual_bmac": "?", "peer_sys_id": "?"}},
		"IS-IS enabled without vIST":         {configured: map[string]any{"sys_admin_state": "ON"}, saved: withoutVist, wantPlanned: map[string]string{"virtual_bmac": noMAC, "peer_sys_id": noSysID}},
		"create with vIST": {
			configured:  map[string]any{"peer_sys_id": "0011.2233.4455", "vist_vlan_id": 4000, "peer_ip_address": address("192.0.2.2")},
			wantWarning: true, wantPlanned: map[string]string{"virtual_bmac": "?", "lacp_smlt_sys_id": "?"},
		},
		"vIST unchanged":                 {configured: map[string]any{"peer_sys_id": "0011.2233.4455", "vist_vlan_id": 4000, "peer_ip_address": address("192.0.2.2")}, saved: withVist, wantPlanned: map[string]string{"virtual_bmac": "0c:bb:4c:b8:00:85"}},
		"peer changed":                   {configured: map[string]any{"peer_sys_id": "0011.2233.4466"}, saved: withVist, wantWarning: true, wantPlanned: map[string]string{"virtual_bmac": "?", "vist_vlan_id": "4000"}},
		"virtual BMAC changed":           {configured: map[string]any{"virtual_bmac": "02:00:00:00:00:01"}, saved: withVist, wantWarning: true, wantPlanned: map[string]string{"virtual_bmac": "02:00:00:00:00:01"}},
		"LACP ID changed":                {configured: map[string]any{"lacp_smlt_sys_id": "02:00:00:00:00:01"}, saved: withVist, wantPlanned: map[string]string{"virtual_bmac": "?"}},
		"other setting changed":          {configured: map[string]any{"sys_admin_state": "OFF"}, saved: withVist, wantPlanned: map[string]string{"virtual_bmac": "?"}},
		"address with VLAN of the state": {configured: map[string]any{"peer_ip_address": address("192.0.2.3")}, saved: withVist, wantWarning: true},
		"VLAN with address of the state": {configured: map[string]any{"vist_vlan_id": 4001}, saved: withVist, wantWarning: true},
		"address without VLAN, create":   {configured: map[string]any{"peer_ip_address": address("192.0.2.2")}, wantError: "Missing vIST VLAN"},
		"address without VLAN":           {configured: map[string]any{"peer_ip_address": address("192.0.2.2")}, saved: withoutVist, wantError: "Missing vIST VLAN"},
		"VLAN without address":           {configured: map[string]any{"vist_vlan_id": 4000}, saved: withoutVist, wantError: "Missing vIST peer IP address"},
		"VLAN without address, create":   {configured: map[string]any{"vist_vlan_id": 4000}, wantWarning: true}, // the switch may have one
		"system ID alone":                {configured: map[string]any{"peer_sys_id": "0011.2233.4455"}, saved: withoutVist, wantWarning: true},
		"removed, already without vIST":  {configured: map[string]any{"vist_vlan_id": 0}, saved: withoutVist, wantPlanned: map[string]string{"virtual_bmac": noMAC}},
		// No warning: on a switch without vIST, nothing changes.
		"removed, empty values, create":   {configured: map[string]any{"vist_vlan_id": 0, "peer_ip_address": address(noAddress)}, wantPlanned: map[string]string{"peer_sys_id": noSysID}},
		"upper case, unchanged":           {configured: map[string]any{"peer_sys_id": "0011.2233.AABB"}, saved: upperCase, wantPlanned: map[string]string{"virtual_bmac": "0C:BB:4C:B8:00:85"}},
		"upper case after import":         {configured: map[string]any{"peer_sys_id": "0011.2233.AABB", "virtual_bmac": "0C:BB:4C:B8:00:85"}, saved: lowerCase},
		"removed, left out is empty too":  {configured: map[string]any{"vist_vlan_id": 0}, saved: withVist, wantWarning: true, wantPlanned: map[string]string{"peer_sys_id": noSysID, "virtual_bmac": noMAC, "lacp_smlt_sys_id": noMAC, "peer_ip_address": noAddress, "vist_vlan_id": "0"}},
		"removed, create plans the empty": {configured: map[string]any{"vist_vlan_id": 0}, wantPlanned: map[string]string{"peer_sys_id": noSysID, "virtual_bmac": noMAC, "lacp_smlt_sys_id": noMAC, "peer_ip_address": noAddress}},
	} {
		t.Run(name, func(t *testing.T) {
			// A client that fails the test: the vIST VLAN is not read at plan time.
			instance := &isisGlobalSettingsResource{client: spbmAreaTestClient(t, func(_ http.ResponseWriter, request *http.Request) {
				t.Errorf("unexpected request at plan time: %s %s", request.Method, request.URL.Path)
			})}
			configured := map[string]any{"area_type": "HOME"}
			for name, value := range test.configured {
				configured[name] = value
			}
			_, _, response := vistPlan(t, instance, configured, test.saved)
			if (test.wantError == "") == response.Diagnostics.HasError() || (test.wantError != "" && response.Diagnostics.Errors()[0].Summary() != test.wantError) {
				t.Fatalf("diagnostics=%v, want error %q", response.Diagnostics, test.wantError)
			}
			if test.wantError != "" {
				return
			}
			if warned := response.Diagnostics.WarningsCount() != 0; warned != test.wantWarning || (warned && response.Diagnostics.Warnings()[0].Summary() != isis.Warning) {
				t.Errorf("warnings=%v, want one = %t", response.Diagnostics.Warnings(), test.wantWarning)
			}
			var planned isisGlobalSettingsResourceModel
			if diagnostics := response.Plan.Get(ctx, &planned); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			_, plannedAddress := peerAddress(planned.PeerIpAddress)
			got := map[string]string{"peer_ip_address": plannedAddress.ValueString(), "vist_vlan_id": fmt.Sprint(planned.VistVlanId.ValueInt64())}
			for name, value := range map[string]types.String{"peer_sys_id": planned.PeerSysId, "virtual_bmac": planned.VirtualBmac, "lacp_smlt_sys_id": planned.LacpSmltSysId} {
				got[name] = value.ValueString()
				if value.IsUnknown() {
					got[name] = "?"
				}
			}
			for name, want := range test.wantPlanned {
				if got[name] != want {
					t.Errorf("planned %s = %q, want %q", name, got[name], want)
				}
			}
		})
	}
}

// vistSwitch is a switch with a HOME area, a REMOTE area when remote is set,
// and a vIST. As Fabric Engine 9.4.0.0, it changes the vIST and the system ID
// only while IS-IS is disabled in every area.
type vistSwitch struct {
	t        *testing.T
	admin    string // IS-IS in the HOME area
	remote   string // IS-IS in the REMOTE area; empty without one
	sysID    string
	peer     vist
	noPeer   bool           // the switch reports no peer
	vlan     string         // the vIST VLAN; "404" and "403" for these answers
	isids    string         // the I-SID bindings
	refuse   map[string]int // operation => number of requests that fail
	requests []string       // the operations, without GET
	gets     int
}

const (
	vistTestVLAN  = `{"addressList":[{"address":{"ipAddressType":"IPv4","address":"192.0.2.1","maskLength":24}}],"taggedInterfaces":[],"untaggedInterfaces":[]}`
	vistTestISIDs = `{"cvlan":[{"isid":10000,"platformVlanId":4000}]}`
)

func (d *vistSwitch) refused(operation string) bool {
	d.requests = append(d.requests, operation)
	key := strings.Fields(operation)[0]
	if key == "REMOTE" {
		key = operation
	}
	if d.refuse[key] == 0 {
		return false
	}
	d.refuse[key]--
	return true
}

func (d *vistSwitch) enabled() bool { return d.admin == "ON" || d.remote == "ON" }

func (d *vistSwitch) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	if len(raw) != 0 {
		if err := json.Unmarshal(raw, &body); err != nil {
			d.t.Errorf("%s: %v", raw, err)
		}
	}
	fail := func(message string) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_ = json.NewEncoder(w).Encode(map[string]any{"errorCode": 422, "errorMessage": message})
	}
	text := func(name string, target *string) {
		if value, found := body[name].(string); found {
			*target = value
		}
	}
	area := strings.TrimPrefix(r.URL.Path, isisPath+"/areas/")
	switch {
	case r.Method == http.MethodGet && r.URL.Path == isisPath:
		if d.gets++; d.gets > 2 && d.refuse["refresh"] != 0 { // after the one of the provider and the one of package isis
			w.WriteHeader(http.StatusForbidden)
			return
		}
		areas := []any{map[string]any{"areaType": "HOME", "sysAdminState": d.admin, "sysId": d.sysID}}
		if d.remote != "" {
			areas = append(areas, map[string]any{"areaType": "REMOTE", "sysAdminState": d.remote, "sysId": d.sysID})
		}
		_ = json.NewEncoder(w).Encode(areas)
	case r.Method == http.MethodGet && r.URL.Path == mlagPeersPath:
		if d.noPeer {
			fmt.Fprint(w, `[]`)
			return
		}
		peer := d.peer.body()
		for name, value := range clearBody() { // the switch reports every setting
			if _, found := peer[name]; !found {
				peer[name] = value
			}
		}
		peer["peerId"] = "Default"
		_ = json.NewEncoder(w).Encode([]any{peer})
	case r.Method == http.MethodGet && r.URL.Path == "/v0/configuration/vlan/4000":
		switch d.vlan {
		case "404":
			w.WriteHeader(http.StatusNotFound)
		case "403":
			w.WriteHeader(http.StatusForbidden)
		case "":
			fmt.Fprint(w, vistTestVLAN)
		default:
			fmt.Fprint(w, d.vlan)
		}
	case r.Method == http.MethodGet && r.URL.Path == "/v0/configuration/spbm/l2/isid":
		if d.isids == "" {
			fmt.Fprint(w, vistTestISIDs)
			return
		}
		fmt.Fprint(w, d.isids)
	case r.Method == http.MethodPatch && r.URL.Path == mlagPeerPath:
		if _, found := body["lacpSmltSysId"]; d.enabled() && (!found || len(body) != 1) {
			d.requests = append(d.requests, "vIST while IS-IS is enabled")
			fail("ISIS - IS-IS is enabled, runtime change not allowed.")
			return
		}
		operation := "set " + string(raw)
		if reflect.DeepEqual(body, map[string]any{"peerIpAddress": map[string]any{"ipAddressType": "IPv4", "address": noAddress}, "vistVlanId": float64(0), "peerSysId": noSysID, "virtualBmac": noMAC, "lacpSmltSysId": noMAC}) {
			operation = "clear"
		} else if body["vistVlanId"] != nil && d.peer.VLAN != 0 {
			d.requests = append(d.requests, operation)
			fail("Virtual IST already exists.")
			return
		}
		if d.refused(operation) {
			fail("refused")
			return
		}
		if address, found := body["peerIpAddress"].(map[string]any); found {
			d.peer.AddressType, _ = address["ipAddressType"].(string)
			d.peer.Address, _ = address["address"].(string)
			vlan, _ := body["vistVlanId"].(float64)
			d.peer.VLAN = int64(vlan)
		}
		text("peerSysId", &d.peer.SysID)
		text("virtualBmac", &d.peer.VirtualBmac)
		text("lacpSmltSysId", &d.peer.LacpSmltSysID)
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPatch && (area == "HOME" || (area == "REMOTE" && d.remote != "")):
		if id, found := body["sysId"].(string); found {
			if d.enabled() {
				d.requests = append(d.requests, "sysId while IS-IS is enabled")
				fail("ISIS - IS-IS is enabled, runtime change not allowed.")
				return
			}
			if d.refused("sysId " + id) {
				fail("refused")
				return
			}
			d.sysID = id
		}
		if state, found := body["sysAdminState"].(string); found {
			target, operation := &d.admin, state
			if area == "REMOTE" {
				target, operation = &d.remote, "REMOTE "+state
			}
			if d.refused(operation) {
				fail("refused")
				return
			}
			*target = state
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		d.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func TestIsisVistWrite(t *testing.T) {
	ctx := context.Background()
	address := func(text string) map[string]any {
		return map[string]any{"ip_address_type": "IPv4", "address": text}
	}
	first := vist{AddressType: "IPv4", Address: "192.0.2.2", VLAN: 4000, SysID: "0011.2233.4455", VirtualBmac: "0c:bb:4c:b8:00:85", LacpSmltSysID: noMAC}
	const (
		oldID    = "0cca.2bb0.0084"
		setFirst = `set {"peerIpAddress":{"address":"192.0.2.2","ipAddressType":"IPv4"},"peerSysId":"0011.2233.4455","virtualBmac":"0c:bb:4c:b8:00:85","vistVlanId":4000}`
		setOther = `set {"peerIpAddress":{"address":"192.0.2.2","ipAddressType":"IPv4"},"peerSysId":"0011.2233.4466","virtualBmac":"0c:bb:4c:b8:00:85","vistVlanId":4000}`
		setUpper = `set {"peerIpAddress":{"address":"192.0.2.2","ipAddressType":"IPv4"},"peerSysId":"0011.2233.aabb","virtualBmac":"0c:bb:4c:b8:00:85","vistVlanId":4000}`
	)
	otherPeer, upperPeer, moved := first, first, first
	otherPeer.SysID, upperPeer.SysID, moved.Address = "0011.2233.4466", "0011.2233.aabb", "192.0.2.3"
	newVist := map[string]any{"peer_sys_id": "0011.2233.4455", "vist_vlan_id": 4000, "peer_ip_address": address("192.0.2.2"), "virtual_bmac": "0c:bb:4c:b8:00:85"}
	newAddress := map[string]any{"vist_vlan_id": 4000, "peer_ip_address": address("192.0.2.3")}
	for name, test := range map[string]struct {
		device     vistSwitch // peer: first when empty; admin: ON when empty
		configured map[string]any
		refuse     map[string]int
		requests   []string
		want       vist // of the switch afterwards; the one before when empty
		wantID     string
		wantAdmin  string
		wantRemote string
		wantState  map[string]string // attributes with another spelling than the switch
		wantError  string
	}{
		"no change":          {configured: map[string]any{"peer_sys_id": "0011.2233.4455", "vist_vlan_id": 4000, "peer_ip_address": address("192.0.2.2")}},
		"nothing configured": {}, // on a switch with a vIST: no request for the peer or for IS-IS
		"settings left out":  {configured: map[string]any{"peer_sys_id": "0011.2233.4466"}, requests: []string{"OFF", "clear", setOther, "ON"}, want: otherPeer},
		"address, VLAN of the switch": {
			configured: newAddress,
			requests:   []string{"OFF", "clear", `set {"peerIpAddress":{"address":"192.0.2.3","ipAddressType":"IPv4"},"peerSysId":"0011.2233.4455","virtualBmac":"0c:bb:4c:b8:00:85","vistVlanId":4000}`, "ON"},
			want:       moved,
		},
		"new vIST": {device: vistSwitch{peer: noVist}, configured: newVist, requests: []string{"OFF", "clear", setFirst, "ON"}, want: first},
		"IS-IS disabled": {
			device: vistSwitch{admin: "OFF"}, configured: map[string]any{"peer_sys_id": "0011.2233.4466"}, requests: []string{"clear", setOther}, want: otherPeer, wantAdmin: "OFF",
		},
		"both areas enabled": {
			device: vistSwitch{remote: "ON"}, configured: map[string]any{"peer_sys_id": "0011.2233.4466"},
			requests: []string{"OFF", "REMOTE OFF", "clear", setOther, "ON", "REMOTE ON"}, want: otherPeer, wantRemote: "ON",
		},
		"only the other area enabled": {
			device: vistSwitch{admin: "OFF", remote: "ON"}, configured: map[string]any{"peer_sys_id": "0011.2233.4466"},
			requests: []string{"REMOTE OFF", "clear", setOther, "REMOTE ON"}, want: otherPeer, wantAdmin: "OFF", wantRemote: "ON",
		},
		"LACP ID only: IS-IS stays enabled": {
			configured: map[string]any{"lacp_smlt_sys_id": "02:00:00:00:00:01"}, requests: []string{`set {"lacpSmltSysId":"02:00:00:00:00:01"}`},
			want: vist{AddressType: "IPv4", Address: "192.0.2.2", VLAN: 4000, SysID: "0011.2233.4455", VirtualBmac: "0c:bb:4c:b8:00:85", LacpSmltSysID: "02:00:00:00:00:01"},
		},
		"removed": {configured: map[string]any{"vist_vlan_id": 0}, requests: []string{"OFF", "clear", "ON"}, want: noVist},
		"system ID and vIST: one interruption": {
			configured: map[string]any{"sys_id": "0200.0011.0000", "peer_sys_id": "0011.2233.4466"},
			requests:   []string{"OFF", "clear", setOther, "sysId 0200.0011.0000", "ON"}, want: otherPeer, wantID: "0200.0011.0000",
		},
		"state of IS-IS is applied last": {
			configured: map[string]any{"sys_admin_state": "OFF", "peer_sys_id": "0011.2233.4466"}, requests: []string{"OFF", "clear", setOther, "ON", "OFF"}, want: otherPeer, wantAdmin: "OFF",
		},
		"system ID alone": {
			configured: map[string]any{"sys_id": "0200.0011.0000"}, requests: []string{"sysId while IS-IS is enabled", "OFF", "sysId 0200.0011.0000", "ON"}, wantID: "0200.0011.0000",
		},
		// Upper case is the same value: it is sent as the switch reports it,
		// and the state keeps the spelling of the configuration.
		"upper case": {
			configured: map[string]any{"peer_sys_id": "0011.2233.AABB", "virtual_bmac": "0C:BB:4C:B8:00:85", "lacp_smlt_sys_id": "00:00:00:00:00:00"},
			requests:   []string{"OFF", "clear", setUpper, "ON"}, want: upperPeer, wantState: map[string]string{"peer_sys_id": "0011.2233.AABB", "virtual_bmac": "0C:BB:4C:B8:00:85"},
		},
		"upper case, the switch has it": {
			device: vistSwitch{peer: upperPeer}, configured: map[string]any{"peer_sys_id": "0011.2233.AABB", "virtual_bmac": "0C:BB:4C:B8:00:85"},
			wantState: map[string]string{"peer_sys_id": "0011.2233.AABB", "virtual_bmac": "0C:BB:4C:B8:00:85"},
		},
		// A switch that reports no peer: the attributes are null, as in Read.
		"no peer, no vIST settings": {
			device: vistSwitch{noPeer: true}, configured: map[string]any{"sys_admin_state": "OFF"}, requests: []string{"OFF"}, wantAdmin: "OFF",
		},
		"no peer, vIST settings": {
			device: vistSwitch{noPeer: true}, configured: map[string]any{"sys_admin_state": "OFF", "peer_sys_id": "0011.2233.4455"}, wantError: "The switch has no vIST settings",
		},
		// The VLAN is checked before IS-IS is disabled: no request changes anything.
		"VLAN does not exist":       {device: vistSwitch{peer: noVist, vlan: "404"}, configured: newVist, wantError: "The vIST VLAN 4000 does not exist. Nothing was changed."},
		"VLAN cannot be read":       {device: vistSwitch{peer: noVist, vlan: "403"}, configured: newVist, wantError: "Error reading vIST VLAN"},
		"VLAN without address":      {device: vistSwitch{peer: noVist, vlan: `{}`}, configured: newVist, wantError: "IST local IP interface does not exist"},
		"VLAN without I-SID":        {device: vistSwitch{peer: noVist, isids: `{"cvlan":[{"isid":10000,"platformVlanId":4001}]}`}, configured: newVist, wantError: "Missing vIST CVLAN I-SID binding"},
		"VLAN with member ports":    {device: vistSwitch{vlan: `{"addressList":[{"address":{"address":"192.0.2.1","maskLength":24}}],"taggedInterfaces":[{"name":"1/1"}]}`}, configured: newAddress, wantError: "cannot have any port members"},
		"VLAN with untagged ports":  {device: vistSwitch{vlan: `{"addressList":[{"address":{"address":"192.0.2.1","maskLength":24}}],"untaggedInterfaces":[{"name":"1/1"}]}`}, configured: newAddress, wantError: "cannot have any port members"},
		"peer outside the subnet":   {configured: map[string]any{"vist_vlan_id": 4000, "peer_ip_address": address("192.0.3.2")}, wantError: "Peer IP and IST VLAN must be in the same subnet. Peer IP: 192.0.3.2. IST VLAN 4000 local IP addresses: 192.0.2.1/24."},
		"peer is the local address": {configured: map[string]any{"vist_vlan_id": 4000, "peer_ip_address": address("192.0.2.1")}, wantError: "Peer IP and local IP cannot be the same"},
		"secondary address matches": {
			device:     vistSwitch{vlan: `{"addressList":[{"address":{"address":"198.51.100.1","maskLength":24}},{"address":{"address":"192.0.2.1","maskLength":24}}]}`},
			configured: newAddress, requests: []string{"OFF", "clear", `set {"peerIpAddress":{"address":"192.0.2.3","ipAddressType":"IPv4"},"peerSysId":"0011.2233.4455","virtualBmac":"0c:bb:4c:b8:00:85","vistVlanId":4000}`, "ON"}, want: moved,
		},
		"VLAN is not read when address and VLAN stay": {
			device: vistSwitch{vlan: "404"}, configured: map[string]any{"peer_sys_id": "0011.2233.4466"}, requests: []string{"OFF", "clear", setOther, "ON"}, want: otherPeer,
		},
		// Failures: the switch has the previous settings afterwards.
		"IS-IS is not disabled": {
			configured: map[string]any{"peer_sys_id": "0011.2233.4466"}, refuse: map[string]int{"OFF": 1}, requests: []string{"OFF", "ON"}, wantError: "disable IS-IS",
		},
		"vIST is not removed": {
			configured: map[string]any{"peer_sys_id": "0011.2233.4466"}, refuse: map[string]int{"clear": 1},
			requests: []string{"OFF", "clear", "clear", setFirst, "ON"}, wantError: "The previous vIST was restored",
		},
		"vIST is refused": {
			configured: map[string]any{"sys_id": "0200.0011.0000", "peer_sys_id": "0011.2233.4466"}, refuse: map[string]int{"set": 1},
			requests: []string{"OFF", "clear", setOther, "clear", setFirst, "ON"}, wantError: "The previous vIST was restored",
		},
		"new vIST is refused": {
			device: vistSwitch{peer: noVist}, configured: newVist, refuse: map[string]int{"set": 1}, requests: []string{"OFF", "clear", setFirst, "ON"}, wantError: "refused",
		},
		"system ID is refused: vIST is restored": {
			configured: map[string]any{"sys_id": "0200.0011.0000", "peer_sys_id": "0011.2233.4466"}, refuse: map[string]int{"sysId": 1},
			requests: []string{"OFF", "clear", setOther, "sysId 0200.0011.0000", "clear", setFirst, "ON"}, wantError: "The previous settings were restored",
		},
		"IS-IS does not start: both are restored": {
			configured: map[string]any{"sys_id": "0200.0011.0000", "peer_sys_id": "0011.2233.4466"}, refuse: map[string]int{"ON": 1},
			requests:  []string{"OFF", "clear", setOther, "sysId 0200.0011.0000", "ON", "sysId " + oldID, "clear", setFirst, "ON"},
			wantError: "The previous settings were restored and IS-IS is enabled again",
		},
		"IS-IS does not start in the other area: the first is disabled again": {
			device: vistSwitch{remote: "ON"}, configured: map[string]any{"peer_sys_id": "0011.2233.4466"}, refuse: map[string]int{"REMOTE ON": 1},
			requests:  []string{"OFF", "REMOTE OFF", "clear", setOther, "ON", "REMOTE ON", "OFF", "clear", setFirst, "ON", "REMOTE ON"},
			wantError: "The previous settings were restored and IS-IS is enabled again", wantRemote: "ON",
		},
		"IS-IS does not start at all": {
			configured: map[string]any{"peer_sys_id": "0011.2233.4466"}, refuse: map[string]int{"ON": 2},
			requests: []string{"OFF", "clear", setOther, "ON", "clear", setFirst, "ON"}, wantAdmin: "OFF", wantError: "IS-IS IS STILL DISABLED in the HOME area",
		},
		"LACP ID is refused": {
			configured: map[string]any{"lacp_smlt_sys_id": "02:00:00:00:00:01", "sys_id": "0200.0011.0000"}, refuse: map[string]int{"set": 1},
			requests: []string{`set {"lacpSmltSysId":"02:00:00:00:00:01"}`}, wantError: "refused",
		},
		"refresh fails": {
			configured: map[string]any{"peer_sys_id": "0011.2233.4466"}, refuse: map[string]int{"refresh": 1}, requests: []string{"OFF", "clear", setOther, "ON"}, want: otherPeer,
			wantError: "HTTP 403",
		},
	} {
		for _, update := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/update=%t", name, update), func(t *testing.T) {
				device := test.device
				device.t, device.sysID, device.refuse = t, oldID, map[string]int{}
				if device.peer == (vist{}) {
					device.peer = first
				}
				if device.admin == "" {
					device.admin = "ON"
				}
				for operation, times := range test.refuse {
					device.refuse[operation] = times
				}
				before := device.peer
				instance := &isisGlobalSettingsResource{client: spbmAreaTestClient(t, device.ServeHTTP)}
				configured := map[string]any{"area_type": "HOME"}
				for name, value := range test.configured {
					configured[name] = value
				}
				// The plan that Terraform sends: not the configuration.
				var saved map[string]any
				if update {
					saved = map[string]any{}
					if !device.noPeer {
						saved = before.values()
					}
					saved["area_type"], saved["sys_admin_state"], saved["sys_id"] = "HOME", device.admin, oldID
				}
				config, state, planned := vistPlan(t, instance, configured, saved)
				if planned.Diagnostics.HasError() {
					t.Fatal(planned.Diagnostics)
				}
				device.gets = 0
				var result tfsdk.State
				var diagnostics diag.Diagnostics
				if update {
					response := resource.UpdateResponse{State: state}
					instance.Update(ctx, resource.UpdateRequest{Config: config, Plan: planned.Plan, State: state}, &response)
					result, diagnostics = response.State, response.Diagnostics
				} else {
					response := resource.CreateResponse{State: state}
					instance.Create(ctx, resource.CreateRequest{Config: config, Plan: planned.Plan}, &response)
					result, diagnostics = response.State, response.Diagnostics
				}
				if (test.wantError == "") == diagnostics.HasError() || (test.wantError != "" && !strings.Contains(fmt.Sprint(diagnostics), test.wantError)) {
					t.Fatalf("diagnostics=%v, want error %q", diagnostics, test.wantError)
				}
				if !reflect.DeepEqual(device.requests, test.requests) {
					t.Errorf("requests %q\nwant     %q", device.requests, test.requests)
				}
				want, wantID, wantAdmin := test.want, test.wantID, test.wantAdmin
				if want == (vist{}) {
					want = before
				}
				if wantID == "" {
					wantID = oldID
				}
				if wantAdmin == "" {
					wantAdmin = "ON"
				}
				if device.peer != want || device.sysID != wantID || device.admin != wantAdmin || device.remote != test.wantRemote {
					t.Errorf("the switch has %+v, system ID %s, IS-IS %s and %q\nwant           %+v, %s, %s and %q", device.peer, device.sysID, device.admin, device.remote, want, wantID, wantAdmin, test.wantRemote)
				}
				if !update && test.wantError != "" && test.refuse["refresh"] == 0 {
					if !result.Raw.IsNull() { // the next apply adopts what the switch has
						t.Errorf("a failed create must not save a state: %s", result.Raw)
					}
					return
				}
				// The state has what the switch has, also after an error.
				var saved2 isisGlobalSettingsResourceModel
				if diagnostics := result.Get(ctx, &saved2); diagnostics.HasError() {
					t.Fatal(diagnostics)
				}
				if saved2.SysId.ValueString() != wantID || saved2.SysAdminState.ValueString() != wantAdmin {
					t.Errorf("the state has system ID %s, IS-IS %s, want %s, %s", saved2.SysId.ValueString(), saved2.SysAdminState.ValueString(), wantID, wantAdmin)
				}
				if device.noPeer {
					if !saved2.PeerSysId.IsNull() || !saved2.PeerIpAddress.IsNull() || !saved2.VistVlanId.IsNull() || !saved2.VirtualBmac.IsNull() || !saved2.LacpSmltSysId.IsNull() {
						t.Errorf("the state has vIST settings that the switch does not report: %+v", saved2)
					}
					return
				}
				_, savedAddress := peerAddress(saved2.PeerIpAddress)
				got := map[string]string{
					"address": savedAddress.ValueString(), "vist_vlan_id": fmt.Sprint(saved2.VistVlanId.ValueInt64()), "peer_sys_id": saved2.PeerSysId.ValueString(),
					"virtual_bmac": saved2.VirtualBmac.ValueString(), "lacp_smlt_sys_id": saved2.LacpSmltSysId.ValueString(),
				}
				wantState := map[string]string{"address": want.Address, "vist_vlan_id": fmt.Sprint(want.VLAN), "peer_sys_id": want.SysID, "virtual_bmac": want.VirtualBmac, "lacp_smlt_sys_id": want.LacpSmltSysID}
				for name, value := range test.wantState {
					wantState[name] = value
				}
				if !reflect.DeepEqual(got, wantState) {
					t.Errorf("the state has %v\nwant          %v", got, wantState)
				}
			})
		}
	}
}

// TestIsisVistReplacedVirtualBmac covers a switch with an automatically
// assigned system ID: it replaces a configured virtual BMAC.
func TestIsisVistReplacedVirtualBmac(t *testing.T) {
	ctx := context.Background()
	chosen := vist{AddressType: "IPv4", Address: "192.0.2.2", VLAN: 4000, SysID: "0011.2233.4455", VirtualBmac: "0c:bb:4c:b8:00:85", LacpSmltSysID: noMAC}
	device := &vistSwitch{t: t, admin: "ON", sysID: "0cca.2bb0.0084", peer: chosen, refuse: map[string]int{}}
	instance := &isisGlobalSettingsResource{client: spbmAreaTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		device.ServeHTTP(w, r)
		if r.Method == http.MethodPatch && device.admin == "ON" {
			device.peer.VirtualBmac = chosen.VirtualBmac
		}
	})}
	config := spbmAreaTestState(t, instance, map[string]any{"area_type": "HOME", "virtual_bmac": "02:00:00:00:00:01"})
	response := resource.CreateResponse{State: tfsdk.State{Schema: config.Schema, Raw: tftypes.NewValue(config.Raw.Type(), nil)}}
	instance.Create(ctx, resource.CreateRequest{Config: tfsdk.Config(config), Plan: tfsdk.Plan(config)}, &response)
	if len(response.Diagnostics) != 1 || response.Diagnostics[0].Summary() != "The switch uses another virtual BMAC" ||
		!strings.Contains(response.Diagnostics[0].Detail(), "The switch replaced 02:00:00:00:00:01 with 0c:bb:4c:b8:00:85") {
		t.Fatalf("diagnostics=%v", response.Diagnostics)
	}
	var bmac types.String
	if diagnostics := response.State.GetAttribute(ctx, path.Root("virtual_bmac"), &bmac); diagnostics.HasError() || bmac.ValueString() != chosen.VirtualBmac {
		t.Errorf("the state has %v, want the address of the switch: %v", bmac, diagnostics)
	}
}

// TestIsisVistKeepsPlannedValues covers the resource of the other area, which
// changed the vIST in the same apply: the settings that are left out keep the
// planned values, which Terraform requires.
func TestIsisVistKeepsPlannedValues(t *testing.T) {
	ctx := context.Background()
	device := &vistSwitch{t: t, admin: "ON", sysID: "0cca.2bb0.0084", peer: noVist, refuse: map[string]int{}}
	instance := &isisGlobalSettingsResource{client: spbmAreaTestClient(t, device.ServeHTTP)}
	config := spbmAreaTestState(t, instance, map[string]any{"area_type": "HOME", "sys_admin_state": "OFF"})
	planned := noVist.values()
	planned["area_type"], planned["sys_admin_state"] = "HOME", "OFF"
	plan := spbmAreaTestState(t, instance, planned)
	device.peer = vist{AddressType: "IPv4", Address: "192.0.2.2", VLAN: 4000, SysID: "0011.2233.4455", VirtualBmac: noMAC, LacpSmltSysID: noMAC}
	response := resource.UpdateResponse{State: plan}
	instance.Update(ctx, resource.UpdateRequest{Config: tfsdk.Config(config), Plan: tfsdk.Plan(plan), State: plan}, &response)
	var vlan types.Int64
	if diagnostics := response.State.GetAttribute(ctx, path.Root("vist_vlan_id"), &vlan); response.Diagnostics.HasError() || diagnostics.HasError() || vlan.ValueInt64() != 0 {
		t.Errorf("vist_vlan_id %v, want the planned 0: %v %v", vlan, response.Diagnostics, diagnostics)
	}
	if !reflect.DeepEqual(device.requests, []string{"OFF"}) {
		t.Errorf("requests %q", device.requests)
	}
}

func TestIsisVistRead(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct {
		name, body string
		status     int
		wantError  bool
		wantNull   bool
	}{
		{name: "Default selected", status: http.StatusOK, body: `[{"peerId":"Other","peerSysId":"ffff.ffff.ffff"},{"peerId":"Default","peerSysId":"0011.2233.4466","vistVlanId":4000,"virtualBmac":"02:00:00:00:00:01","peerIpAddress":{"ipAddressType":"IPv4","address":"10.0.0.2"}}]`},
		{name: "absent clears state", status: http.StatusOK, body: `[]`, wantNull: true},
		{name: "other peer ignored", status: http.StatusOK, body: `[{"peerId":"Other"}]`, wantNull: true},
		{name: "malformed peer", status: http.StatusOK, body: `[null]`, wantError: true},
		{name: "malformed fields", status: http.StatusOK, body: `[{"peerId":"Default","peerSysId":{}}]`, wantError: true},
		{name: "duplicate Default", status: http.StatusOK, body: `[{"peerId":"Default"},{"peerId":"Default"}]`, wantError: true},
		{name: "forbidden retains state", status: http.StatusForbidden, wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var requests []string
			apiClient := spbmAreaTestClient(t, func(response http.ResponseWriter, request *http.Request) {
				requests = append(requests, request.Method+" "+request.URL.Path)
				switch request.URL.Path {
				case isisPath:
					fmt.Fprint(response, `[{"areaType":"HOME","sysAdminState":"ON"}]`)
				case mlagPeersPath:
					response.WriteHeader(test.status)
					fmt.Fprint(response, test.body)
				default:
					t.Errorf("unexpected path %s", request.URL.Path)
				}
			})
			instance := &isisGlobalSettingsResource{client: apiClient}
			state := spbmAreaTestState(t, instance, map[string]any{
				"area_type": "HOME", "peer_sys_id": "0011.2233.4455",
				"peer_ip_address": map[string]any{"ip_address_type": "IPv4", "address": "192.0.2.2"},
			})
			response := resource.ReadResponse{State: state}
			instance.Read(ctx, resource.ReadRequest{State: state}, &response)
			if response.Diagnostics.HasError() != test.wantError || !reflect.DeepEqual(requests, []string{"GET " + isisPath, "GET " + mlagPeersPath}) {
				t.Fatalf("requests=%v diagnostics=%v", requests, response.Diagnostics)
			}
			if test.wantError {
				if !response.State.Raw.Equal(state.Raw) {
					t.Fatal("peer read failure must preserve previous state")
				}
				return
			}
			var saved isisGlobalSettingsResourceModel
			if diagnostics := response.State.Get(ctx, &saved); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			_, address := peerAddress(saved.PeerIpAddress)
			// A setting that the switch does not report for its peer, here
			// lacpSmltSysId, has its empty value.
			if test.wantNull {
				if !saved.PeerSysId.IsNull() || !saved.PeerIpAddress.IsNull() || !saved.VistVlanId.IsNull() || !saved.VirtualBmac.IsNull() || !saved.LacpSmltSysId.IsNull() {
					t.Fatalf("expected absent peer values, got %+v", saved)
				}
			} else if saved.PeerSysId.ValueString() != "0011.2233.4466" || address.ValueString() != "10.0.0.2" || saved.VistVlanId.ValueInt64() != 4000 ||
				saved.VirtualBmac.ValueString() != "02:00:00:00:00:01" || saved.LacpSmltSysId.ValueString() != noMAC {
				t.Fatalf("expected discovered peer values, got %+v", saved)
			}
		})
	}
}

func TestVistBody(t *testing.T) {
	if body := noVist.body(); len(body) != 0 {
		t.Errorf("a switch without vIST has nothing to set: %v", body)
	}
	// A system ID without vIST, and no empty virtual BMAC next to it.
	got := vist{AddressType: "IPv4", Address: noAddress, SysID: "0011.2233.4455", VirtualBmac: noMAC, LacpSmltSysID: "02:00:00:00:00:01"}.body()
	if want := map[string]any{"peerSysId": "0011.2233.4455", "lacpSmltSysId": "02:00:00:00:00:01"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if len(clearBody()) != len(vistAttributes) {
		t.Errorf("the PATCH that removes the vIST must have every setting: %v", clearBody())
	}
}

// TestIsisVistSpelling covers system IDs and MAC addresses in upper case,
// which the switch reports in lower case: Read keeps the spelling of the
// state, and the virtual BMAC is not reported as replaced.
func TestIsisVistSpelling(t *testing.T) {
	ctx := context.Background()
	device := &vistSwitch{t: t, admin: "ON", sysID: "0cca.2bb0.0084", refuse: map[string]int{},
		peer: vist{AddressType: "IPv4", Address: "192.0.2.2", VLAN: 4000, SysID: "0011.2233.aabb", VirtualBmac: "02:aa:00:00:00:01", LacpSmltSysID: "02:bb:00:00:00:01"}}
	instance := &isisGlobalSettingsResource{client: spbmAreaTestClient(t, device.ServeHTTP)}
	values := device.peer.values()
	values["area_type"], values["sys_admin_state"], values["sys_id"] = "HOME", "ON", "0cca.2bb0.0084"
	values["peer_sys_id"], values["virtual_bmac"], values["lacp_smlt_sys_id"] = "0011.2233.AABB", "02:AA:00:00:00:01", "02:BB:00:00:00:01"
	state := spbmAreaTestState(t, instance, values)
	read := resource.ReadResponse{State: state}
	instance.Read(ctx, resource.ReadRequest{State: state}, &read)
	if read.Diagnostics.HasError() || !read.State.Raw.Equal(state.Raw) {
		t.Fatalf("Read changed the spelling: %s %v", read.State.Raw, read.Diagnostics)
	}
	// Another value of the switch is drift.
	device.peer.SysID = "0011.2233.aabc"
	instance.Read(ctx, resource.ReadRequest{State: state}, &read)
	var id types.String
	if diagnostics := read.State.GetAttribute(ctx, path.Root("peer_sys_id"), &id); diagnostics.HasError() || id.ValueString() != "0011.2233.aabc" {
		t.Errorf("peer_sys_id %v, want the value of the switch: %v", id, diagnostics)
	}
	device.peer.SysID = "0011.2233.aabb"
	// An apply with the same values: nothing is sent, and no error for the virtual BMAC.
	config, _, planned := vistPlan(t, instance, map[string]any{"area_type": "HOME", "peer_sys_id": "0011.2233.AABB", "virtual_bmac": "02:AA:00:00:00:01", "lacp_smlt_sys_id": "02:BB:00:00:00:01"}, values)
	if len(planned.Diagnostics) != 0 || !planned.Plan.Raw.Equal(state.Raw) {
		t.Fatalf("the plan has changes or warnings: %s %v", planned.Plan.Raw, planned.Diagnostics)
	}
	updated := resource.UpdateResponse{State: state}
	instance.Update(ctx, resource.UpdateRequest{Config: config, Plan: planned.Plan, State: state}, &updated)
	if len(updated.Diagnostics) != 0 || len(device.requests) != 0 || !updated.State.Raw.Equal(state.Raw) {
		t.Fatalf("requests %q, state %s, diagnostics %v", device.requests, updated.State.Raw, updated.Diagnostics)
	}
}
