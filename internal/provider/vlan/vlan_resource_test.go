// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package vlan

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"terraform-provider-fe/internal/provider/client"
	gen_vlan "terraform-provider-fe/internal/provider/vlan/generated/resource_vlan"
)

func vlanTestRaw(t *testing.T, attributeType attr.Type, values map[string]any) tftypes.Value {
	t.Helper()
	value, err := vlanAttributeValue(context.Background(), attributeType, values)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := value.ToTerraformValue(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func vlanTestModel(t *testing.T, values map[string]any) vlanResourceModel {
	t.Helper()
	var model vlanResourceModel
	value, err := vlanAttributeValue(context.Background(), vlanTestSchema().Type(), values)
	if err != nil {
		t.Fatal(err)
	}
	if diagnostics := tfsdk.ValueAs(context.Background(), value, &model); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	return model
}

func vlanTestSchema() resourceschema.Schema {
	var response resource.SchemaResponse
	(&vlanResource{}).Schema(context.Background(), resource.SchemaRequest{}, &response)
	return response.Schema
}

func TestVlanRequestOmitsReadOnlyL3Mtu(t *testing.T) {
	for _, create := range []bool{false, true} {
		t.Run(fmt.Sprintf("create=%t", create), func(t *testing.T) {
			model := vlanTestModel(t, map[string]any{"id": 100, "l3mtu": 1500})
			body, err := vlanRequest(context.Background(), &model, create)
			if err != nil {
				t.Fatal(err)
			}
			if _, present := body["l3Mtu"]; present {
				t.Fatalf("read-only l3Mtu must not be sent to the device: %v", body)
			}
		})
	}
}

func TestVlanResourceSchema(t *testing.T) {
	ctx := context.Background()
	resourceSchema := vlanTestSchema()
	if diagnostics := resourceSchema.ValidateImplementation(ctx); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	if len(resourceSchema.Attributes) != len(gen_vlan.VlanResourceSchema(ctx).Attributes)+2 {
		t.Fatal("resource does not retain generated attributes")
	}
	for _, name := range []string{"vlan_type", "stp_name"} {
		if !resourceSchema.Attributes[name].IsRequired() || resourceSchema.Attributes[name].IsOptional() || resourceSchema.Attributes[name].IsComputed() {
			t.Fatalf("%s must be required, not optional or computed", name)
		}
	}
	if !resourceSchema.Attributes["vr_name"].IsOptional() {
		t.Fatal("vr_name must remain optional")
	}
	vrName, ok := resourceSchema.Attributes["vr_name"].(resourceschema.StringAttribute)
	if !ok || !vrName.Optional || !vrName.Computed || vrName.Default != nil {
		t.Fatal("vr_name must be optional and computed without a schema default")
	}
	dynamic, ok := resourceSchema.Attributes["dynamic"].(resourceschema.BoolAttribute)
	if !ok || dynamic.Required || dynamic.Optional || !dynamic.Computed || dynamic.Default != nil {
		t.Fatal("top-level dynamic must be a computed-only bool without a default")
	}
	l3mtu, ok := resourceSchema.Attributes["l3mtu"].(resourceschema.Int64Attribute)
	if !ok || l3mtu.Required || l3mtu.Optional || !l3mtu.Computed || l3mtu.Default != nil {
		t.Fatal("l3mtu must be a computed-only integer without a default")
	}
	for _, name := range []string{"address_list"} {
		attribute, ok := resourceSchema.Attributes[name].(resourceschema.ListNestedAttribute)
		if !ok || len(attribute.PlanModifiers) == 0 {
			t.Errorf("%s is missing its replacement plan modifier", name)
		}
	}
	for name, constraints := range map[string][]string{
		"id":           {"Required for all operations", "read (GET)", "create (POST)", "update (PATCH)", "delete (DELETE)"},
		"vr_name":      {"Required by the API for creation (POST)", "not for update (PATCH), read (GET), or delete (DELETE)"},
		"vlan_type":    {"explicitly configured VLAN type requires replacement"},
		"protocol":     {"only in create (POST) and update (PATCH)", "not returned by GET"},
		"dhcp_enabled": {"Applicable only to management interfaces", "only for the management IP"},
	} {
		for _, constraint := range constraints {
			if !strings.Contains(resourceSchema.Attributes[name].GetMarkdownDescription(), constraint) {
				t.Errorf("%s description is missing constraint %q", name, constraint)
			}
		}
	}
	for _, name := range []string{"debug", "debug_lvl"} {
		if _, present := resourceSchema.Attributes[name]; present {
			t.Fatalf("unexpected resource attribute %s", name)
		}
	}
	state := tfsdk.State{Schema: resourceSchema, Raw: vlanTestRaw(t, resourceSchema.Type(), map[string]any{"id": 100})}
	plan := tfsdk.Plan{Schema: resourceSchema, Raw: state.Raw}
	for _, test := range []struct {
		name            string
		state           tfsdk.State
		stored, planned types.Int64
		want            types.Int64
	}{
		{"preserve MTU", state, types.Int64Value(1500), types.Int64Unknown(), types.Int64Value(1500)},
		{"new resource", tfsdk.State{}, types.Int64Null(), types.Int64Unknown(), types.Int64Unknown()},
		{"missing device value", state, types.Int64Null(), types.Int64Unknown(), types.Int64Null()},
		{"known plan", state, types.Int64Value(1500), types.Int64Value(1500), types.Int64Value(1500)},
	} {
		t.Run("l3mtu/"+test.name, func(t *testing.T) {
			request := planmodifier.Int64Request{
				State: test.state, Plan: plan, ConfigValue: types.Int64Null(),
				StateValue: test.stored, PlanValue: test.planned,
			}
			response := planmodifier.Int64Response{PlanValue: request.PlanValue}
			for _, modifier := range l3mtu.PlanModifiers {
				modifier.PlanModifyInt64(ctx, request, &response)
				request.PlanValue = response.PlanValue
			}
			if response.Diagnostics.HasError() || response.RequiresReplace || !response.PlanValue.Equal(test.want) {
				t.Fatalf("planned value = %s, want %s; diagnostics = %v", response.PlanValue, test.want, response.Diagnostics)
			}
		})
	}
	addresses, ok := resourceSchema.Attributes["address_list"].(resourceschema.ListNestedAttribute)
	if !ok {
		t.Fatal("address_list must be a nested list")
	}
	addressDynamic, ok := addresses.NestedObject.Attributes["dynamic"].(resourceschema.BoolAttribute)
	if !ok || addressDynamic.Required || addressDynamic.Optional || !addressDynamic.Computed || addressDynamic.Default != nil {
		t.Fatal("address_list.dynamic must be a computed-only bool without a default")
	}
	for name, attribute := range map[string]resourceschema.BoolAttribute{"dynamic": dynamic, "address_list.dynamic": addressDynamic} {
		for _, test := range []struct {
			name            string
			state           tfsdk.State
			stored, planned types.Bool
			want            types.Bool
		}{
			{"preserve false", state, types.BoolValue(false), types.BoolUnknown(), types.BoolValue(false)},
			{"preserve true", state, types.BoolValue(true), types.BoolUnknown(), types.BoolValue(true)},
			{"new resource", tfsdk.State{}, types.BoolNull(), types.BoolUnknown(), types.BoolUnknown()},
			{"missing device value", state, types.BoolNull(), types.BoolUnknown(), types.BoolNull()},
			{"known plan", state, types.BoolValue(false), types.BoolValue(true), types.BoolValue(true)},
		} {
			t.Run(name+"/"+test.name, func(t *testing.T) {
				request := planmodifier.BoolRequest{
					State: test.state, Plan: plan, ConfigValue: types.BoolNull(),
					StateValue: test.stored, PlanValue: test.planned,
				}
				response := planmodifier.BoolResponse{PlanValue: request.PlanValue}
				for _, modifier := range attribute.PlanModifiers {
					modifier.PlanModifyBool(ctx, request, &response)
					request.PlanValue = response.PlanValue
				}
				if response.Diagnostics.HasError() || response.RequiresReplace || !response.PlanValue.Equal(test.want) {
					t.Fatalf("planned value = %s, want %s; diagnostics = %v", response.PlanValue, test.want, response.Diagnostics)
				}
			})
		}
	}
	for _, name := range []string{"vr_name", "name", "protocol"} {
		attribute, ok := resourceSchema.Attributes[name].(resourceschema.StringAttribute)
		if !ok {
			t.Fatalf("%s must be a string attribute", name)
		}
		request := planmodifier.StringRequest{State: state, Plan: plan, ConfigValue: types.StringNull(), PlanValue: types.StringUnknown(), StateValue: types.StringValue("existing")}
		response := planmodifier.StringResponse{PlanValue: request.PlanValue}
		for _, modifier := range attribute.PlanModifiers {
			modifier.PlanModifyString(ctx, request, &response)
			request.PlanValue = response.PlanValue
		}
		if response.Diagnostics.HasError() || response.RequiresReplace || !response.PlanValue.Equal(request.StateValue) {
			t.Errorf("omitted %s must retain state without replacement: %+v", name, response)
		}
	}
	vlanType, ok := resourceSchema.Attributes["vlan_type"].(resourceschema.StringAttribute)
	if !ok {
		t.Fatal("vlan_type must be a string attribute")
	}
	for _, test := range []struct {
		name                     string
		state                    tfsdk.State
		stored, configured, plan types.String
		wantReplace              bool
	}{
		{"changed type", state, types.StringValue("PORT_MSTP_RSTP"), types.StringValue("SPBM_BVLAN"), types.StringValue("SPBM_BVLAN"), true},
		{"same type", state, types.StringValue("PORT_MSTP_RSTP"), types.StringValue("PORT_MSTP_RSTP"), types.StringValue("PORT_MSTP_RSTP"), false},
		{"omitted type", state, types.StringValue("PORT_MSTP_RSTP"), types.StringNull(), types.StringUnknown(), false},
		{"new VLAN", tfsdk.State{}, types.StringNull(), types.StringValue("PORT_MSTP_RSTP"), types.StringValue("PORT_MSTP_RSTP"), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := planmodifier.StringRequest{State: test.state, Plan: plan, ConfigValue: test.configured, PlanValue: test.plan, StateValue: test.stored}
			response := planmodifier.StringResponse{PlanValue: request.PlanValue}
			for _, modifier := range vlanType.PlanModifiers {
				modifier.PlanModifyString(ctx, request, &response)
				request.PlanValue = response.PlanValue
			}
			if response.Diagnostics.HasError() || response.RequiresReplace != test.wantReplace {
				t.Fatalf("requires replacement = %t, want %t; diagnostics = %v", response.RequiresReplace, test.wantReplace, response.Diagnostics)
			}
		})
	}
	mvpn, ok := resourceSchema.Attributes["mvpn_isid"].(resourceschema.SingleNestedAttribute)
	if !ok {
		t.Fatal("mvpn_isid must be a single nested attribute")
	}
	for _, name := range []string{"isid", "mac_offset"} {
		attribute, ok := mvpn.Attributes[name].(resourceschema.Int64Attribute)
		if !ok {
			t.Fatalf("mvpn_isid.%s must be an int64 attribute", name)
		}
		for _, test := range []struct {
			name                     string
			state                    tfsdk.State
			stored, configured, plan types.Int64
			wantReplace              bool
		}{
			{"changed", state, types.Int64Value(1), types.Int64Value(2), types.Int64Value(2), true},
			{"unchanged", state, types.Int64Value(1), types.Int64Value(1), types.Int64Value(1), false},
			{"omitted", state, types.Int64Value(1), types.Int64Null(), types.Int64Unknown(), false},
			{"omitted changed plan", state, types.Int64Value(1), types.Int64Null(), types.Int64Value(2), false},
			{"added to existing VLAN", state, types.Int64Null(), types.Int64Value(2), types.Int64Value(2), true},
			{"new VLAN", tfsdk.State{}, types.Int64Null(), types.Int64Value(1), types.Int64Value(1), false},
		} {
			t.Run("mvpn_isid."+name+"/"+test.name, func(t *testing.T) {
				request := planmodifier.Int64Request{State: test.state, Plan: plan, ConfigValue: test.configured, PlanValue: test.plan, StateValue: test.stored}
				response := planmodifier.Int64Response{PlanValue: request.PlanValue}
				for _, modifier := range attribute.PlanModifiers {
					modifier.PlanModifyInt64(ctx, request, &response)
					request.PlanValue = response.PlanValue
				}
				if response.Diagnostics.HasError() || response.RequiresReplace != test.wantReplace {
					t.Fatalf("requires replacement = %t, want %t; diagnostics = %v", response.RequiresReplace, test.wantReplace, response.Diagnostics)
				}
			})
		}
	}
	attributeGroups := []map[string]resourceschema.Attribute{resourceSchema.Attributes}
	for len(attributeGroups) > 0 {
		attributes := attributeGroups[0]
		attributeGroups = attributeGroups[1:]
		for name, attribute := range attributes {
			switch nested := attribute.(type) {
			case resourceschema.ListNestedAttribute:
				attributeGroups = append(attributeGroups, nested.NestedObject.Attributes)
			case resourceschema.SingleNestedAttribute:
				attributeGroups = append(attributeGroups, nested.Attributes)
			}
			if !attribute.IsOptional() || !attribute.IsComputed() {
				continue
			}
			var count int
			switch typed := attribute.(type) {
			case resourceschema.BoolAttribute:
				count = len(typed.PlanModifiers)
			case resourceschema.Int64Attribute:
				count = len(typed.PlanModifiers)
			case resourceschema.StringAttribute:
				count = len(typed.PlanModifiers)
			case resourceschema.ListAttribute:
				count = len(typed.PlanModifiers)
			case resourceschema.ListNestedAttribute:
				count = len(typed.PlanModifiers)
			case resourceschema.SingleNestedAttribute:
				if len(typed.PlanModifiers) != 0 {
					t.Errorf("%s must not have object plan modifiers", name)
				}
				continue
			default:
				t.Fatalf("unexpected optional-computed attribute %s: %T", name, attribute)
			}
			if count == 0 {
				t.Errorf("%s is missing its state-preserving modifier", name)
			}
		}
	}
}

func TestVlanMvpnVRFPlanning(t *testing.T) {
	ctx := context.Background()
	resourceSchema := vlanTestSchema()
	for _, test := range []struct {
		name            string
		stored, planned map[string]any
		create          bool
		wantUnknown     bool
	}{
		{"create", nil, map[string]any{"isid": 100000, "mac_offset": 1}, true, true},
		{"add MVPN", nil, map[string]any{"isid": 100000, "mac_offset": 1}, false, true},
		{"unchanged MVPN", map[string]any{"isid": 100000, "mac_offset": 1}, map[string]any{"isid": 100000, "mac_offset": 1}, false, false},
		{"change offset", map[string]any{"isid": 100000, "mac_offset": 1}, map[string]any{"isid": 100000, "mac_offset": 2}, false, true},
		{"change I-SID", map[string]any{"isid": 100000, "mac_offset": 1}, map[string]any{"isid": 200000, "mac_offset": 1}, false, true},
		{"remove MVPN", map[string]any{"isid": 100000, "mac_offset": 1}, map[string]any{"isid": -1, "mac_offset": 1}, false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			vrf := "GlobalRouter"
			if test.stored != nil {
				vrf = "l3vsn-100000"
			}
			request := resource.ModifyPlanRequest{
				Config: tfsdk.Config{Schema: resourceSchema, Raw: vlanTestRaw(t, resourceSchema.Type(), map[string]any{"id": 100, "mvpn_isid": test.planned})},
				Plan:   tfsdk.Plan{Schema: resourceSchema, Raw: vlanTestRaw(t, resourceSchema.Type(), map[string]any{"id": 100, "mvpn_isid": test.planned, "vr_name": vrf})},
				State:  tfsdk.State{Schema: resourceSchema, Raw: vlanTestRaw(t, resourceSchema.Type(), map[string]any{"id": 100, "mvpn_isid": test.stored, "vr_name": vrf})},
			}
			if test.create {
				request.State.Raw = tftypes.NewValue(request.State.Raw.Type(), nil)
			}
			response := resource.ModifyPlanResponse{Plan: request.Plan}
			(&vlanResource{}).ModifyPlan(ctx, request, &response)
			if response.Diagnostics.HasError() {
				t.Fatal(response.Diagnostics)
			}
			var plannedVRF types.String
			if diagnostics := response.Plan.GetAttribute(ctx, path.Root("vr_name"), &plannedVRF); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			if plannedVRF.IsUnknown() != test.wantUnknown || (!test.wantUnknown && plannedVRF.ValueString() != vrf) {
				t.Fatalf("planned VRF = %s, want unknown=%t or stored %q", plannedVRF, test.wantUnknown, vrf)
			}
			if len(response.RequiresReplace) != 0 {
				t.Fatalf("unexpected replacement: %v", response.RequiresReplace)
			}
		})
	}
}

func TestVlanMvpnVRFConflict(t *testing.T) {
	ctx := context.Background()
	resourceSchema := vlanTestSchema()
	for _, test := range []struct {
		name      string
		values    map[string]any
		wantError bool
	}{
		{"conflict", map[string]any{"id": 100, "vr_name": "GlobalRouter", "mvpn_isid": map[string]any{"isid": 100000, "mac_offset": 1}}, true},
		{"MVPN only", map[string]any{"id": 100, "mvpn_isid": map[string]any{"isid": 100000, "mac_offset": 1}}, false},
		{"VRF only", map[string]any{"id": 100, "vr_name": "GlobalRouter"}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := tfsdk.Config{Schema: resourceSchema, Raw: vlanTestRaw(t, resourceSchema.Type(), test.values)}
			instance := &vlanResource{}
			var validated resource.ValidateConfigResponse
			instance.ValidateConfig(ctx, resource.ValidateConfigRequest{Config: config}, &validated)
			request := resource.ModifyPlanRequest{
				Config: config,
				Plan:   tfsdk.Plan{Schema: resourceSchema, Raw: vlanTestRaw(t, resourceSchema.Type(), test.values)},
				State:  tfsdk.State{Schema: resourceSchema, Raw: tftypes.NewValue(config.Raw.Type(), nil)},
			}
			planned := resource.ModifyPlanResponse{Plan: request.Plan}
			instance.ModifyPlan(ctx, request, &planned)
			for stage, diagnostics := range map[string]diag.Diagnostics{"validation": validated.Diagnostics, "planning": planned.Diagnostics} {
				if diagnostics.HasError() != test.wantError || (test.wantError && !strings.Contains(fmt.Sprint(diagnostics), "VRF conflicts with MVPN I-SID")) {
					t.Fatalf("%s diagnostics: %v", stage, diagnostics)
				}
			}
		})
	}
}

func TestVlanMvpnReadDeviceVRF(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path == vlanISIDBasePath {
			_, _ = response.Write([]byte(`{"cvlan":[]}`))
			return
		}
		_, _ = response.Write([]byte(`{"vrName":"l3vsn-100000","mvpnIsid":{"isid":100000,"macOffset":1}}`))
	}))
	defer server.Close()
	ctx := context.Background()
	resourceSchema := vlanTestSchema()
	state := tfsdk.State{Schema: resourceSchema, Raw: vlanTestRaw(t, resourceSchema.Type(), map[string]any{"id": 100})}
	response := resource.ReadResponse{State: state}
	(&vlanResource{client: client.New(server.URL, "", "", false)}).Read(ctx, resource.ReadRequest{State: state}, &response)
	if response.Diagnostics.HasError() {
		t.Fatal(response.Diagnostics)
	}
	var vrf types.String
	if diagnostics := response.State.GetAttribute(ctx, path.Root("vr_name"), &vrf); diagnostics.HasError() || vrf.ValueString() != "l3vsn-100000" {
		t.Fatalf("state VRF = %s; %v", vrf, diagnostics)
	}
}

func TestVlanModifyPlanMulticastConfigMode(t *testing.T) {
	for _, test := range []struct {
		name                  string
		configured, prior     types.Bool
		body, wantSummary     string
		status                int
		create, destroy       bool
		noClient, wantRequest bool
	}{
		{name: "enable allowed", configured: types.BoolValue(true), prior: types.BoolValue(false), body: `{"spbmConfigMode":true}`, wantRequest: true},
		{name: "enable blocked", configured: types.BoolValue(true), prior: types.BoolValue(false), body: `{"spbmConfigMode":false}`, wantRequest: true, wantSummary: "SPBM configuration mode is disabled"},
		{name: "create allowed", configured: types.BoolValue(true), body: `{"spbmConfigMode":true}`, create: true, wantRequest: true},
		{name: "create blocked", configured: types.BoolValue(true), body: `{"spbmConfigMode":false}`, create: true, wantRequest: true, wantSummary: "SPBM configuration mode is disabled"},
		{name: "missing mode", configured: types.BoolValue(true), body: `{}`, wantRequest: true, wantSummary: "Cannot verify SPBM configuration mode"},
		{name: "null mode", configured: types.BoolValue(true), body: `{"spbmConfigMode":null}`, wantRequest: true, wantSummary: "Cannot verify SPBM configuration mode"},
		{name: "wrong type", configured: types.BoolValue(true), body: `{"spbmConfigMode":"true"}`, wantRequest: true, wantSummary: "Cannot verify SPBM configuration mode"},
		{name: "malformed JSON", configured: types.BoolValue(true), body: `{`, wantRequest: true, wantSummary: "Cannot verify SPBM configuration mode"},
		{name: "forbidden", configured: types.BoolValue(true), status: http.StatusForbidden, wantRequest: true, wantSummary: "Cannot verify SPBM configuration mode"},
		{name: "endpoint missing", configured: types.BoolValue(true), status: http.StatusNotFound, wantRequest: true, wantSummary: "Cannot verify SPBM configuration mode"},
		{name: "unknown prior", configured: types.BoolValue(true), prior: types.BoolUnknown(), body: `{"spbmConfigMode":true}`, wantRequest: true},
		{name: "already enabled", configured: types.BoolValue(true), prior: types.BoolValue(true)},
		{name: "disable", configured: types.BoolValue(false), prior: types.BoolValue(true)},
		{name: "still disabled", configured: types.BoolValue(false), prior: types.BoolValue(false)},
		{name: "omitted", configured: types.BoolNull(), prior: types.BoolValue(true)},
		{name: "unknown", configured: types.BoolUnknown(), prior: types.BoolValue(false)},
		{name: "destroy", configured: types.BoolValue(true), prior: types.BoolValue(false), destroy: true},
		{name: "unconfigured client", configured: types.BoolValue(true), noClient: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			requests := 0
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				requests++
				if request.Method != http.MethodGet || request.URL.Path != "/v0/configuration/spbm" {
					t.Errorf("unexpected request: %s %s", request.Method, request.URL.Path)
				}
				if test.status != 0 {
					response.WriteHeader(test.status)
				}
				_, _ = fmt.Fprint(response, test.body)
			}))
			defer server.Close()
			ctx := context.Background()
			resourceSchema := vlanTestSchema()
			raw := vlanTestRaw(t, resourceSchema.Type(), map[string]any{
				"id":           100,
				"address_list": []any{map[string]any{"address": map[string]any{"address": "192.0.2.1", "ip_address_type": "IPv4", "mask_length": 24}}},
			})
			plan := tfsdk.Plan{Schema: resourceSchema, Raw: raw}
			state := tfsdk.State{Schema: resourceSchema, Raw: raw}
			if diagnostics := plan.SetAttribute(ctx, path.Root("spb_mcast_enabled"), test.configured); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			if diagnostics := state.SetAttribute(ctx, path.Root("spb_mcast_enabled"), test.prior); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			request := resource.ModifyPlanRequest{Config: tfsdk.Config{Schema: resourceSchema, Raw: plan.Raw}, Plan: plan, State: state}
			if test.create {
				request.State.Raw = tftypes.NewValue(raw.Type(), nil)
			}
			if test.destroy {
				request.Plan.Raw = tftypes.NewValue(raw.Type(), nil)
			}
			instance := &vlanResource{}
			if !test.noClient {
				instance.client = client.New(server.URL, "", "", false)
			}
			response := resource.ModifyPlanResponse{Plan: request.Plan}
			instance.ModifyPlan(ctx, request, &response)
			if response.Diagnostics.HasError() != (test.wantSummary != "") {
				t.Fatalf("diagnostics = %v", response.Diagnostics)
			}
			if test.wantSummary != "" && (len(response.Diagnostics) != 1 || response.Diagnostics[0].Summary() != test.wantSummary) {
				t.Fatalf("diagnostics = %v, want %s", response.Diagnostics, test.wantSummary)
			}
			wantRequests := 0
			if test.wantRequest {
				wantRequests = 1
			}
			if requests != wantRequests {
				t.Fatalf("requests = %d, want %d", requests, wantRequests)
			}
		})
	}
}

func TestVlanModifyPlanMulticastDisableDeviceModel(t *testing.T) {
	ctx := context.Background()
	resourceSchema := vlanTestSchema()
	unknown := tftypes.NewValue(tftypes.Bool, tftypes.UnknownValue)
	multicastRaw := func(value any) tftypes.Value {
		raw := vlanTestRaw(t, resourceSchema.Type(), map[string]any{
			"id": 100, "mvpn_isid": map[string]any{"isid": 600, "mac_offset": 7},
		})
		var attributes map[string]tftypes.Value
		if err := raw.As(&attributes); err != nil {
			t.Fatal(err)
		}
		multicast, ok := value.(tftypes.Value)
		if !ok {
			multicast = tftypes.NewValue(tftypes.Bool, value)
		}
		attributes["spb_mcast_enabled"] = multicast
		return tftypes.NewValue(raw.Type(), attributes)
	}
	for _, test := range []struct {
		name                          string
		model                         string
		prior, planned                any
		create, destroy               bool
		uninitialized                 bool
		omitMvpn, unknownMvpn         bool
		explicitOffset, unknownOffset bool
		unknownPlanMvpn, retainedMvpn bool
		wantUnknown                   bool
		wantModeRead                  bool
	}{
		{name: "matching model disables multicast", model: "7720-32C-FabricEngine", prior: true, planned: false, wantUnknown: true},
		{name: "exact prefix", model: "7720-32C", prior: true, planned: false, wantUnknown: true},
		{name: "previous mock model no longer blocked", model: "7520-48YE-8CE-FabricEngine", prior: true, planned: false},
		{name: "other model", model: "5520-12MW-36W-FabricEngine", prior: true, planned: false},
		{name: "prefix occurs later", model: "other-7720-32C", prior: true, planned: false},
		{name: "already disabled", model: "7720-32C-FabricEngine", prior: false, planned: false},
		{name: "enabling multicast", model: "7720-32C-FabricEngine", prior: false, planned: true, wantModeRead: true},
		{name: "still enabled", model: "7720-32C-FabricEngine", prior: true, planned: true},
		{name: "null planned value", model: "7720-32C-FabricEngine", prior: true},
		{name: "unknown planned value", model: "7720-32C-FabricEngine", prior: true, planned: unknown},
		{name: "null prior value", model: "7720-32C-FabricEngine", planned: false},
		{name: "unknown prior value", model: "7720-32C-FabricEngine", prior: unknown, planned: false},
		{name: "create disabled", model: "7720-32C-FabricEngine", planned: false, create: true},
		{name: "destroy enabled", model: "7720-32C-FabricEngine", prior: true, planned: false, destroy: true},
		{name: "model not discovered", prior: true, planned: false, uninitialized: true},
		{name: "no MVPN object", model: "7720-32C-FabricEngine", prior: true, planned: false, omitMvpn: true},
		{name: "unknown MVPN object", model: "7720-32C-FabricEngine", prior: true, planned: false, unknownMvpn: true},
		{name: "explicit offset preserved", model: "7720-32C-FabricEngine", prior: true, planned: false, explicitOffset: true},
		{name: "unknown configured offset", model: "7720-32C-FabricEngine", prior: true, planned: false, unknownOffset: true},
		{name: "restored MVPN offset becomes unknown", model: "7720-32C-FabricEngine", prior: true, planned: false, unknownPlanMvpn: true, wantUnknown: true},
		{name: "unconfigured retained MVPN", model: "7720-32C-FabricEngine", prior: true, planned: false, retainedMvpn: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			requests := 0
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				requests++
				switch request.URL.Path {
				case "/v0/state/openapi":
					_, _ = response.Write([]byte(`{"application":"0.1.15.9"}`))
				case "/v0/configuration/spbm":
					_, _ = response.Write([]byte(`{"spbmConfigMode":true}`))
				case "/v0/state/system":
					if err := json.NewEncoder(response).Encode(map[string]any{"sysName": test.model}); err != nil {
						t.Error(err)
					}
				default:
					t.Errorf("unexpected request: %s %s", request.Method, request.URL.Path)
					response.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			deviceClient := client.NewWithConfig(client.Config{Host: server.URL, Token: "test-token"})
			if !test.uninitialized {
				if err := deviceClient.Do(ctx, http.MethodGet, "/v0/state/system", nil, nil); err != nil {
					t.Fatal(err)
				}
			}
			requestsBeforePlan := requests
			planned := multicastRaw(test.planned)
			request := resource.ModifyPlanRequest{
				Config: tfsdk.Config{Schema: resourceSchema, Raw: planned},
				Plan:   tfsdk.Plan{Schema: resourceSchema, Raw: planned},
				State:  tfsdk.State{Schema: resourceSchema, Raw: multicastRaw(test.prior)},
			}
			configPlan := request.Plan
			offset := types.Int64Null()
			if test.explicitOffset {
				offset = types.Int64Value(7)
			} else if test.unknownOffset {
				offset = types.Int64Unknown()
			}
			if diagnostics := configPlan.SetAttribute(ctx, path.Root("mvpn_isid").AtName("mac_offset"), offset); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			if test.omitMvpn || test.unknownMvpn || test.retainedMvpn {
				object := gen_vlan.NewMvpnIsidValueNull()
				if test.unknownMvpn {
					object = gen_vlan.NewMvpnIsidValueUnknown()
				}
				if diagnostics := configPlan.SetAttribute(ctx, path.Root("mvpn_isid"), object); diagnostics.HasError() {
					t.Fatal(diagnostics)
				}
				if !test.retainedMvpn {
					request.Plan = configPlan
				}
			}
			request.Config.Raw = configPlan.Raw
			var wantMvpn gen_vlan.MvpnIsidValue
			if diagnostics := request.Plan.GetAttribute(ctx, path.Root("mvpn_isid"), &wantMvpn); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			if test.wantUnknown {
				wantMvpn.MacOffset = types.Int64Unknown()
			}
			if test.unknownPlanMvpn {
				if diagnostics := request.Plan.SetAttribute(ctx, path.Root("mvpn_isid"), gen_vlan.NewMvpnIsidValueUnknown()); diagnostics.HasError() {
					t.Fatal(diagnostics)
				}
			}
			if test.create {
				request.State.Raw = tftypes.NewValue(planned.Type(), nil)
			}
			if test.destroy {
				request.Plan.Raw = tftypes.NewValue(planned.Type(), nil)
			}
			response := resource.ModifyPlanResponse{Plan: request.Plan}
			(&vlanResource{client: deviceClient}).ModifyPlan(ctx, request, &response)
			if response.Diagnostics.HasError() {
				t.Fatal(response.Diagnostics)
			}
			if !test.destroy {
				var gotMvpn gen_vlan.MvpnIsidValue
				if diagnostics := response.Plan.GetAttribute(ctx, path.Root("mvpn_isid"), &gotMvpn); diagnostics.HasError() {
					t.Fatal(diagnostics)
				}
				if !gotMvpn.Equal(wantMvpn) {
					t.Fatalf("planned MVPN = %s, want %s", gotMvpn, wantMvpn)
				}
			}
			wantRequests := requestsBeforePlan
			if test.wantModeRead {
				wantRequests++
			}
			if requests != wantRequests {
				t.Fatalf("ModifyPlan made %d HTTP requests, want %d", requests-requestsBeforePlan, wantRequests-requestsBeforePlan)
			}
		})
	}
}

func TestVlanModifyPlanMvpnIsid(t *testing.T) {
	ctx := context.Background()
	resourceSchema := vlanTestSchema()
	base := vlanTestRaw(t, resourceSchema.Type(), map[string]any{"id": 100, "name": "renamed"})
	objectType := resourceSchema.Attributes["mvpn_isid"].GetType().TerraformType(ctx)
	nullObject := tftypes.NewValue(objectType, nil)
	unknownObject := tftypes.NewValue(objectType, tftypes.UnknownValue)
	knownObject := tftypes.NewValue(objectType, map[string]tftypes.Value{
		"isid":       tftypes.NewValue(tftypes.Number, 600),
		"mac_offset": tftypes.NewValue(tftypes.Number, 1),
	})
	changedObject := tftypes.NewValue(objectType, map[string]tftypes.Value{
		"isid":       tftypes.NewValue(tftypes.Number, 700),
		"mac_offset": tftypes.NewValue(tftypes.Number, 2),
	})
	withObject := func(object tftypes.Value) tftypes.Value {
		var attributes map[string]tftypes.Value
		if err := base.As(&attributes); err != nil {
			t.Fatal(err)
		}
		attributes["mvpn_isid"] = object
		return tftypes.NewValue(base.Type(), attributes)
	}
	for _, test := range []struct {
		name                string
		config, plan, state tftypes.Value
		create, destroy     bool
		want                tftypes.Value
	}{
		{name: "omitted object retains state", config: nullObject, plan: unknownObject, state: knownObject, want: knownObject},
		{name: "null state remains null", config: nullObject, plan: unknownObject, state: nullObject, want: nullObject},
		{name: "unknown state remains unknown", config: nullObject, plan: unknownObject, state: unknownObject, want: unknownObject},
		{name: "explicit change remains", config: changedObject, plan: changedObject, state: knownObject, want: changedObject},
		{name: "unknown expression remains unknown", config: unknownObject, plan: unknownObject, state: knownObject, want: unknownObject},
		{name: "known null plan remains null", config: nullObject, plan: nullObject, state: knownObject, want: nullObject},
		{name: "create remains unknown", config: nullObject, plan: unknownObject, state: nullObject, create: true, want: unknownObject},
		{name: "destroy remains null", config: nullObject, plan: nullObject, state: knownObject, destroy: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := resource.ModifyPlanRequest{
				Config: tfsdk.Config{Schema: resourceSchema, Raw: withObject(test.config)},
				Plan:   tfsdk.Plan{Schema: resourceSchema, Raw: withObject(test.plan)},
				State:  tfsdk.State{Schema: resourceSchema, Raw: withObject(test.state)},
			}
			if test.create {
				request.State.Raw = tftypes.NewValue(base.Type(), nil)
			}
			if test.destroy {
				request.Plan.Raw = tftypes.NewValue(base.Type(), nil)
			}
			response := resource.ModifyPlanResponse{Plan: request.Plan}
			(&vlanResource{}).ModifyPlan(ctx, request, &response)
			if response.Diagnostics.HasError() {
				t.Fatal(response.Diagnostics)
			}
			want := request.Plan.Raw
			if !test.destroy {
				want = withObject(test.want)
			}
			if !response.Plan.Raw.Equal(want) {
				t.Fatalf("plan = %s, want %s", response.Plan.Raw, want)
			}
		})
	}
}

func TestVlanCreateAndRecovery(t *testing.T) {
	for _, test := range []struct {
		name           string
		failRead       bool
		configuredName any
		wantName       string
		multicast      bool
		configuredFlag any
		failPatch      bool
	}{
		{"success", false, "users", "users", false, nil, false},
		{"read_failure", true, "users", "users", false, nil, false},
		{"default_name", false, nil, "VLAN-100", false, nil, false},
		{"default_name_read_failure", true, nil, "VLAN-100", false, nil, false},
		{"multicast with false interface", false, "users", "users", true, false, false},
		{"multicast with true interface", false, "users", "users", true, true, false},
		{"multicast with omitted interface", false, "users", "users", true, nil, false},
		{"interface PATCH failure", false, "users", "users", true, false, true},
		{"interface PATCH and recovery read failure", true, "users", "users", true, false, true},
		{"interface PATCH success then read failure", true, "users", "users", true, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			failRead := test.failRead
			var requests []string
			created := false
			var deviceFlag any
			deviceMulticast := false
			patches := 0
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				requests = append(requests, request.Method+" "+request.URL.EscapedPath())
				if request.URL.Path == vlanISIDBasePath {
					_, _ = response.Write([]byte(`{"cvlan":[],"suni":[],"tuni":[]}`))
					return
				}
				if request.Method == http.MethodPatch {
					var body map[string]any
					if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					patches++
					wantFlags := map[string]any{"spbMcastEnabled": true}
					if patches == 2 {
						wantFlags = map[string]any{"ipInterfaceEnabled": test.configuredFlag}
					}
					if !created || request.URL.Path != vlanBasePath+"/100" || !reflect.DeepEqual(body, wantFlags) {
						t.Errorf("unexpected interface PATCH: created=%t, flag=%v, body=%v", created, deviceFlag, body)
					}
					if test.failPatch && patches == 2 {
						response.WriteHeader(http.StatusForbidden)
						return
					}
					if body["spbMcastEnabled"] == true {
						deviceMulticast, deviceFlag = true, true
					}
					if flag, present := body["ipInterfaceEnabled"]; present {
						deviceFlag = flag
					}
					response.WriteHeader(http.StatusNoContent)
					return
				}
				if request.Method == http.MethodPost {
					var body map[string]any
					if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					if body["id"] != float64(100) || body["vlanType"] != "PORT_MSTP_RSTP" || body["name"] != test.wantName {
						t.Errorf("unexpected create body: %#v", body)
					}
					for _, field := range []string{"vrName", "dynamic", "debug", "debugLvl", "dhcpEnabled", "ipInterfaceEnabled", "spbMcastEnabled"} {
						if _, exists := body[field]; exists {
							t.Errorf("unexpected field %s in create body", field)
						}
					}
					deviceFlag = false
					created = true
					response.WriteHeader(http.StatusNoContent)
					return
				}
				if !created {
					response.WriteHeader(http.StatusNotFound)
					return
				}
				if failRead {
					response.WriteHeader(http.StatusForbidden)
					return
				}
				response.Header().Set("Content-Type", "application/json")
				if err := json.NewEncoder(response).Encode(map[string]any{"name": test.wantName, "vlanType": "PORT_MSTP_RSTP", "vrName": "tenant/a", "dynamic": false, "spbMcastEnabled": deviceMulticast, "ipInterfaceEnabled": deviceFlag, "mvpnIsid": map[string]any{"isid": 600, "macOffset": 1}}); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			ctx := context.Background()
			schema := vlanTestSchema()
			values := map[string]any{"id": 100, "vr_name": "tenant/a", "vlan_type": "PORT_MSTP_RSTP", "name": test.configuredName}
			if test.multicast {
				values["spb_mcast_enabled"], values["ip_interface_enabled"] = true, test.configuredFlag
			}
			config := tfsdk.Config{Schema: schema, Raw: vlanTestRaw(t, schema.Type(), values)}
			if test.multicast && test.configuredFlag == nil {
				values["ip_interface_enabled"] = true
			}
			response := resource.CreateResponse{State: tfsdk.State{Schema: schema, Raw: tftypes.NewValue(schema.Type().TerraformType(ctx), nil)}}
			instance := &vlanResource{client: client.New(server.URL, "", "", false)}
			instance.Create(ctx, resource.CreateRequest{Config: config, Plan: tfsdk.Plan{Schema: schema, Raw: vlanTestRaw(t, schema.Type(), values)}}, &response)
			if response.Diagnostics.HasError() != (failRead || test.failPatch) {
				t.Fatalf("unexpected diagnostics: %v", response.Diagnostics)
			}
			var state vlanResourceModel
			if diagnostics := response.State.Get(ctx, &state); diagnostics.HasError() || state.Id.ValueInt64() != 100 || state.VrName.ValueString() != "tenant/a" || state.Name.ValueString() != test.wantName {
				t.Fatalf("identity not saved: %#v %v", state, diagnostics)
			}
			if test.multicast {
				wantFlag := types.BoolValue(test.configuredFlag != false || test.failPatch)
				if !state.IpInterfaceEnabled.Equal(wantFlag) {
					t.Fatalf("saved interface flag = %s, want %s", state.IpInterfaceEnabled, wantFlag)
				}
			}
			want := []string{"GET /v0/configuration/vlan/100", "POST /v0/configuration/vrf/tenant%2Fa/vlan"}
			if test.multicast {
				want = append(want, "PATCH /v0/configuration/vlan/100")
				if test.configuredFlag != nil {
					want = append(want, "PATCH /v0/configuration/vlan/100")
				}
			}
			want = append(want, "GET /v0/configuration/vlan/100")
			if !failRead {
				want = append(want, "GET "+vlanISIDBasePath)
			}
			if !reflect.DeepEqual(requests, want) {
				t.Fatalf("requests: %v, want %v", requests, want)
			}
		})
	}
}

func TestVlanCreateFlagsBeforeISID(t *testing.T) {
	for _, test := range []struct {
		name      string
		flags     map[string]any
		failPatch bool
	}{
		{"both true", map[string]any{"ipInterfaceEnabled": true, "spbMcastEnabled": true}, false},
		{"multicast with disabled interface", map[string]any{"ipInterfaceEnabled": false, "spbMcastEnabled": true}, false},
		{"interface only", map[string]any{"ipInterfaceEnabled": false}, false},
		{"multicast only", map[string]any{"spbMcastEnabled": true}, false},
		{"disabled multicast only", map[string]any{"spbMcastEnabled": false}, false},
		{"omitted flags", map[string]any{}, false},
		{"flags failure stops binding", map[string]any{"spbMcastEnabled": true}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			created, bound := false, false
			deviceFlags := map[string]any{"ipInterfaceEnabled": false, "spbMcastEnabled": false}
			var writes []string
			var wantPatches []map[string]any
			for _, name := range []string{"spbMcastEnabled", "ipInterfaceEnabled"} {
				if value, present := test.flags[name]; present {
					wantPatches = append(wantPatches, map[string]any{name: value})
				}
			}
			patches := 0
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				if request.Method == http.MethodGet {
					if request.URL.Path == vlanISIDBasePath {
						bindings := []map[string]any{}
						if bound {
							bindings = append(bindings, map[string]any{"isid": 500, "name": "binding", "platformVlanId": 100})
						}
						_ = json.NewEncoder(response).Encode(map[string]any{"cvlan": bindings})
						return
					}
					if !created {
						response.WriteHeader(http.StatusNotFound)
						return
					}
					_ = json.NewEncoder(response).Encode(map[string]any{
						"name": "users", "vlanType": "PORT_MSTP_RSTP", "vrName": "GlobalRouter", "stpName": "0",
						"ipInterfaceEnabled": deviceFlags["ipInterfaceEnabled"], "spbMcastEnabled": deviceFlags["spbMcastEnabled"],
					})
					return
				}
				writes = append(writes, request.Method+" "+request.URL.Path)
				var body map[string]any
				if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				switch request.Method + " " + request.URL.Path {
				case "POST /v0/configuration/vrf/GlobalRouter/vlan":
					for _, flag := range []string{"ipInterfaceEnabled", "spbMcastEnabled"} {
						if _, present := body[flag]; present {
							t.Errorf("create POST contains %s: %v", flag, body)
						}
					}
					created = true
				case "PATCH /v0/configuration/vlan/100":
					patches++
					if !created || bound || patches > len(wantPatches) || !reflect.DeepEqual(body, wantPatches[patches-1]) {
						t.Errorf("unexpected flags PATCH: created=%t bound=%t body=%v", created, bound, body)
					}
					if test.failPatch {
						response.WriteHeader(http.StatusForbidden)
						return
					}
					if body["spbMcastEnabled"] == true {
						deviceFlags["ipInterfaceEnabled"] = true
					}
					for name, value := range body {
						deviceFlags[name] = value
					}
				case "POST /v0/configuration/spbm/l2/isid":
					bound = true
				default:
					t.Errorf("unexpected write: %s %s", request.Method, request.URL.Path)
				}
				response.WriteHeader(http.StatusNoContent)
			}))
			defer server.Close()
			values, ok := vlanTerraformNames(test.flags).(map[string]any)
			if !ok {
				t.Fatal("converted VLAN flags must be an object")
			}
			values["id"], values["name"], values["vlan_type"], values["stp_name"] = 100, "users", "PORT_MSTP_RSTP", "0"
			values["isid"], values["isid_name"] = 500, "binding"
			values["address_list"] = []any{map[string]any{"address": map[string]any{"address": "192.0.2.1", "ip_address_type": "IPv4", "mask_length": 24}}}
			ctx := context.Background()
			resourceSchema := vlanTestSchema()
			raw := vlanTestRaw(t, resourceSchema.Type(), values)
			request := resource.CreateRequest{Config: tfsdk.Config{Schema: resourceSchema, Raw: raw}, Plan: tfsdk.Plan{Schema: resourceSchema, Raw: raw}}
			response := resource.CreateResponse{State: tfsdk.State{Schema: resourceSchema, Raw: tftypes.NewValue(raw.Type(), nil)}}
			instance := &vlanResource{client: client.New(server.URL, "", "", false)}
			instance.Create(ctx, request, &response)
			want := []string{"POST /v0/configuration/vrf/GlobalRouter/vlan"}
			for range wantPatches {
				want = append(want, "PATCH /v0/configuration/vlan/100")
				if test.failPatch {
					break
				}
			}
			if !test.failPatch {
				want = append(want, "POST "+vlanISIDBasePath)
			}
			var id types.Int64
			if diagnostics := response.State.GetAttribute(ctx, path.Root("id"), &id); diagnostics.HasError() || id.ValueInt64() != 100 {
				t.Fatalf("VLAN identity not retained: %s; %v", id, diagnostics)
			}
			if response.Diagnostics.HasError() != test.failPatch || !reflect.DeepEqual(writes, want) {
				t.Fatalf("writes = %v, want %v; diagnostics = %v", writes, want, response.Diagnostics)
			}
		})
	}
}

func TestVlanCreateExistingAndReadError(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var requests []string
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				requests = append(requests, request.Method+" "+request.URL.Path)
				if request.URL.Path == vlanISIDBasePath {
					_, _ = response.Write([]byte(`{"cvlan":[]}`))
					return
				}
				response.Header().Set("Content-Type", "application/json")
				response.WriteHeader(status)
				if status == http.StatusOK {
					_, _ = response.Write([]byte(`{"name":"users","vlanType":"PORT_MSTP_RSTP","vrName":"tenant/a","dynamic":false,"l3Mtu":1500,"mvpnIsid":{"isid":600,"macOffset":1}}`))
				}
			}))
			defer server.Close()
			ctx := context.Background()
			schema := vlanTestSchema()
			values := map[string]any{"id": 100, "vr_name": "tenant/a", "vlan_type": "PORT_MSTP_RSTP", "name": "users"}
			response := resource.CreateResponse{State: tfsdk.State{Schema: schema, Raw: tftypes.NewValue(schema.Type().TerraformType(ctx), nil)}}
			instance := &vlanResource{client: client.New(server.URL, "", "", false)}
			instance.Create(ctx, resource.CreateRequest{Config: tfsdk.Config{Schema: schema, Raw: vlanTestRaw(t, schema.Type(), values)}, Plan: tfsdk.Plan{Schema: schema, Raw: vlanTestRaw(t, schema.Type(), values)}}, &response)
			wantRequests := []string{"GET /v0/configuration/vlan/100"}
			if status == http.StatusOK {
				wantRequests = append(wantRequests, "GET "+vlanISIDBasePath)
			}
			if !reflect.DeepEqual(requests, wantRequests) {
				t.Fatalf("existing VLAN check unexpectedly wrote to the device: %v", requests)
			}
			if response.Diagnostics.HasError() != (status != http.StatusOK) {
				t.Fatalf("unexpected diagnostics: %v", response.Diagnostics)
			}
			if status != http.StatusOK {
				if !response.State.Raw.IsNull() {
					t.Fatal("failed existence check populated state")
				}
				return
			}
			var state vlanResourceModel
			if diagnostics := response.State.Get(ctx, &state); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			if state.Id.ValueInt64() != 100 || state.Name.ValueString() != "users" || state.VrName.ValueString() != "tenant/a" || state.L3mtu.ValueInt64() != 1500 || state.MvpnIsid.IsNull() {
				t.Fatalf("existing VLAN configuration not adopted: %#v", state)
			}
		})
	}
}

func TestVlanCreateAdoptionMismatch(t *testing.T) {
	for _, test := range []struct {
		name       string
		configured map[string]any
		device     map[string]any
		wantPath   string
	}{
		{name: "name", configured: map[string]any{"name": "wanted"}, device: map[string]any{"name": "existing"}, wantPath: "name"},
		{name: "type", configured: map[string]any{"vlan_type": "SPBM_BVLAN"}, device: map[string]any{"vlanType": "PORT_MSTP_RSTP"}, wantPath: "vlan_type"},
		{name: "nested mismatch", configured: map[string]any{"mvpn_isid": map[string]any{"isid": 600}}, device: map[string]any{"mvpnIsid": map[string]any{"isid": 601, "macOffset": 1}}, wantPath: "mvpn_isid.isid"},
		{name: "nested match", configured: map[string]any{"mvpn_isid": map[string]any{"isid": 600}}, device: map[string]any{"mvpnIsid": map[string]any{"isid": 600, "macOffset": 1}}},
		{name: "list nested mismatch", configured: map[string]any{"tagged_interfaces": []any{map[string]any{"interface_name": "1/1"}}}, device: map[string]any{"taggedInterfaces": []any{map[string]any{"interfaceType": "PORT", "interfaceName": "1/2"}}}, wantPath: "tagged_interfaces[0].interface_name"},
		{name: "address mismatch", configured: map[string]any{"address_list": []any{map[string]any{"address": map[string]any{"ip_address_type": "IPv4", "address": "192.0.2.1", "mask_length": 24}}}}, device: map[string]any{"addressList": []any{map[string]any{"address": map[string]any{"ipAddressType": "IPv4", "address": "192.0.2.2", "maskLength": 24}, "dynamic": false}}}, wantPath: "address_list[0].address.address"},
		{name: "address match with computed fields", configured: map[string]any{"address_list": []any{map[string]any{"address": map[string]any{"ip_address_type": "IPv4", "address": "192.0.2.1", "mask_length": 24}}}}, device: map[string]any{"addressList": []any{map[string]any{"address": map[string]any{"ipAddressType": "IPv4", "address": "192.0.2.1", "maskLength": 24}, "dynamic": false}}}},
		{name: "list length", configured: map[string]any{"untagged_interfaces": []any{}}, device: map[string]any{"untaggedInterfaces": []any{map[string]any{"interfaceType": "PORT", "interfaceName": "1/2"}}}, wantPath: "untagged_interfaces"},
		{name: "missing device field", configured: map[string]any{"protocol": "IPv6"}, wantPath: "protocol"},
		{name: "explicit false", configured: map[string]any{"is_mgmt_interface": false}, device: map[string]any{"isMgmtInterface": true}, wantPath: "is_mgmt_interface"},
		{name: "unconfigured values", device: map[string]any{"name": "existing", "vlanType": "PORT_MSTP_RSTP", "l3Mtu": 1500}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var requests []string
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				requests = append(requests, request.Method+" "+request.URL.Path)
				if request.URL.Path == vlanISIDBasePath {
					_, _ = response.Write([]byte(`{"cvlan":[]}`))
					return
				}
				device := map[string]any{"id": 100, "vrName": "GlobalRouter"}
				for name, value := range test.device {
					device[name] = value
				}
				if err := json.NewEncoder(response).Encode(device); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			ctx := context.Background()
			schema := vlanTestSchema()
			values := map[string]any{"id": 100}
			for name, value := range test.configured {
				values[name] = value
			}
			raw := vlanTestRaw(t, schema.Type(), values)
			response := resource.CreateResponse{State: tfsdk.State{Schema: schema, Raw: tftypes.NewValue(schema.Type().TerraformType(ctx), nil)}}
			instance := &vlanResource{client: client.New(server.URL, "", "", false)}
			instance.Create(ctx, resource.CreateRequest{Config: tfsdk.Config{Schema: schema, Raw: raw}, Plan: tfsdk.Plan{Schema: schema, Raw: raw}}, &response)
			if !reflect.DeepEqual(requests, []string{"GET /v0/configuration/vlan/100", "GET " + vlanISIDBasePath}) {
				t.Fatalf("adoption modified the device: %v", requests)
			}
			if test.wantPath == "" {
				if response.Diagnostics.HasError() || response.State.Raw.IsNull() {
					t.Fatalf("matching VLAN was not adopted: %v", response.Diagnostics)
				}
				return
			}
			if !response.State.Raw.IsNull() || len(response.Diagnostics.Errors()) != 1 {
				t.Fatalf("mismatching VLAN must remain unmanaged: %v", response.Diagnostics)
			}
			diagnostic := response.Diagnostics.Errors()[0]
			withPath, ok := diagnostic.(diag.DiagnosticWithPath)
			if !ok || withPath.Path().String() != test.wantPath || !strings.Contains(diagnostic.Detail(), "Import the VLAN") {
				t.Fatalf("missing attribute-specific import guidance: %v", diagnostic)
			}
		})
	}
}

func TestVlanAddressSpellingReplacement(t *testing.T) {
	ctx := context.Background()
	resourceSchema := vlanTestSchema()
	addresses, ok := resourceSchema.Attributes["address_list"].(resourceschema.ListNestedAttribute)
	if !ok {
		t.Fatal("address_list must be a nested list")
	}
	for _, test := range []struct {
		name, address string
		mask          int
		wantReplace   bool
	}{
		{"expanded", "2001:0db8:0000:0000:0000:0000:0000:0001", 64, false},
		{"uppercase", "2001:DB8::0001", 64, false},
		{"different IP", "2001:db8::2", 64, true},
		{"different prefix", "2001:db8::1", 96, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			stored := vlanTestModel(t, map[string]any{"address_list": []any{map[string]any{"address": map[string]any{"address": "2001:db8::1", "ip_address_type": "IPv6", "mask_length": 64}}}})
			configured := vlanTestModel(t, map[string]any{"address_list": []any{map[string]any{"address": map[string]any{"address": test.address, "ip_address_type": "IPv6", "mask_length": test.mask}}}})
			state := tfsdk.State{Schema: resourceSchema, Raw: vlanTestRaw(t, resourceSchema.Type(), map[string]any{"id": 100})}
			request := planmodifier.ListRequest{State: state, Plan: tfsdk.Plan{Schema: resourceSchema, Raw: state.Raw}, Path: path.Root("address_list"), ConfigValue: configured.AddressList, PlanValue: configured.AddressList, StateValue: stored.AddressList}
			response := planmodifier.ListResponse{PlanValue: request.PlanValue}
			for _, modifier := range addresses.PlanModifiers {
				modifier.PlanModifyList(ctx, request, &response)
				request.PlanValue = response.PlanValue
			}
			if response.Diagnostics.HasError() || response.RequiresReplace != test.wantReplace {
				t.Fatalf("replacement = %t, want %t; %v", response.RequiresReplace, test.wantReplace, response.Diagnostics)
			}
		})
	}
}

func TestVlanAdoptionUnknownValues(t *testing.T) {
	attributeTypes := map[string]attr.Type{"name": types.StringType}
	configured := types.ObjectValueMust(attributeTypes, map[string]attr.Value{"name": types.StringUnknown()})
	actual := types.ObjectValueMust(attributeTypes, map[string]attr.Value{"name": types.StringValue("existing")})
	if diagnostics := validateVlanAdoption(context.Background(), configured, actual, path.Empty()); diagnostics.HasError() {
		t.Fatalf("unknown configuration must not reject adoption: %v", diagnostics)
	}
}

func TestVlanRequestWithoutType(t *testing.T) {
	ctx := context.Background()
	model := vlanTestModel(t, map[string]any{"id": 100, "name": "users"})
	for _, create := range []bool{false, true} {
		body, err := vlanRequest(ctx, &model, create)
		if err != nil {
			t.Fatal(err)
		}
		if _, present := body["vlanType"]; present {
			t.Errorf("unconfigured vlanType included in request (create=%t): %#v", create, body)
		}
	}
}

func TestVlanRequestMulticastInterface(t *testing.T) {
	for _, test := range []struct {
		name      string
		create    bool
		multicast bool
		flag      any
		wantFlag  any
	}{
		{"create multicast with true flag", true, true, true, nil},
		{"create multicast with false flag", true, true, false, nil},
		{"create multicast with omitted flag", true, true, nil, nil},
		{"create without multicast", true, false, false, nil},
		{"update with true flag", false, true, true, true},
		{"update with false flag", false, true, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			model := vlanTestModel(t, map[string]any{
				"id": 100, "spb_mcast_enabled": test.multicast, "ip_interface_enabled": test.flag,
			})
			priorFlag := model.IpInterfaceEnabled
			body, err := vlanRequest(context.Background(), &model, test.create)
			if err != nil {
				t.Fatal(err)
			}
			flag, present := body["ipInterfaceEnabled"]
			wantMulticast := any(test.multicast)
			if test.create {
				wantMulticast = nil
			}
			if present != (test.wantFlag != nil) || !reflect.DeepEqual(flag, test.wantFlag) || body["spbMcastEnabled"] != wantMulticast {
				t.Fatalf("unexpected multicast request: %#v", body)
			}
			if !model.IpInterfaceEnabled.Equal(priorFlag) {
				t.Fatal("request building changed the planned interface flag")
			}
		})
	}
}

func TestVlanUpdateEndpoints(t *testing.T) {
	ctx := context.Background()
	state := vlanTestModel(t, map[string]any{
		"id": 100, "name": "old", "vlan_type": "PORT_MSTP_RSTP", "ip_arp_inspection_enabled": true,
		"tagged_interfaces": []any{map[string]any{"interface_type": "PORT", "interface_name": "1/1"}},
		"address_list":      []any{map[string]any{"address": map[string]any{"ip_address_type": "IPv4", "address": "192.0.2.1", "mask_length": 24}, "dynamic": false}},
	})
	plan := vlanTestModel(t, map[string]any{
		"id": 100, "name": "new", "vlan_type": "PORT_MSTP_RSTP", "ip_arp_inspection_enabled": false,
		"tagged_interfaces": []any{map[string]any{"interface_type": "PORT", "interface_name": "1/1"}},
		"address_list":      []any{map[string]any{"address": map[string]any{"ip_address_type": "IPv4", "address": "192.0.2.1", "mask_length": 24}}},
	})
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requests = append(requests, request.Method+" "+request.URL.Path)
		var body any
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if request.Method != http.MethodPatch || !reflect.DeepEqual(body, map[string]any{"name": "new", "ipArpInspectionEnabled": false}) {
			t.Errorf("unexpected request: %s %#v", request.Method, body)
		}
		response.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	instance := &vlanResource{client: client.New(server.URL, "", "", false)}
	if err := instance.update(ctx, &state, &plan, &plan); err != nil {
		t.Fatal(err)
	}
	want := []string{"PATCH /v0/configuration/vlan/100"}
	if !reflect.DeepEqual(requests, want) {
		t.Fatalf("requests: %v, want %v", requests, want)
	}
	requests = nil
	if err := instance.update(ctx, &plan, &plan, &plan); err != nil || len(requests) != 0 {
		t.Fatalf("unchanged state produced requests %v: %v", requests, err)
	}
}

func TestVlanUpdateInterfaceMembership(t *testing.T) {
	port := func(name string) any {
		return map[string]any{"interface_type": "PORT", "interface_name": name}
	}
	for _, test := range []struct {
		name           string
		previous, next map[string]any
		wantOperations []string
		wantPayloads   [][]map[string]any
		failedResult   bool
		missingResults bool
		wantError      bool
	}{
		{
			name:           "replace and retag",
			previous:       map[string]any{"tagged_interfaces": []any{port("1/1"), port("1/2")}, "untagged_interfaces": []any{port("1/3")}},
			next:           map[string]any{"tagged_interfaces": []any{port("1/2"), port("1/3")}, "untagged_interfaces": []any{port("1/4")}},
			wantOperations: []string{"remove", "add"},
			wantPayloads: [][]map[string]any{
				{{"interfaceType": "PORT", "interfaceName": "1/1", "tagType": "TAG"}, {"interfaceType": "PORT", "interfaceName": "1/3", "tagType": "UNTAG"}},
				{{"interfaceType": "PORT", "interfaceName": "1/3", "tagType": "TAG"}, {"interfaceType": "PORT", "interfaceName": "1/4", "tagType": "UNTAG"}},
			},
		},
		{name: "reorder only", previous: map[string]any{"tagged_interfaces": []any{port("1/1"), port("1/2")}}, next: map[string]any{"tagged_interfaces": []any{port("1/2"), port("1/1")}}},
		{name: "omitted preserves membership", previous: map[string]any{"tagged_interfaces": []any{port("1/1")}}, next: map[string]any{}},
		{name: "clear", previous: map[string]any{"tagged_interfaces": []any{port("1/1")}}, next: map[string]any{"tagged_interfaces": []any{}}, wantOperations: []string{"remove"}, wantPayloads: [][]map[string]any{{{"interfaceType": "PORT", "interfaceName": "1/1", "tagType": "TAG"}}}},
		{name: "add LAG", previous: map[string]any{}, next: map[string]any{"untagged_interfaces": []any{map[string]any{"interface_type": "LAG", "interface_name": "10"}}}, wantOperations: []string{"add"}, wantPayloads: [][]map[string]any{{{"interfaceType": "LAG", "interfaceName": "10", "tagType": "UNTAG"}}}},
		{name: "partial failure", previous: map[string]any{}, next: map[string]any{"tagged_interfaces": []any{port("1/1")}}, wantOperations: []string{"add"}, wantPayloads: [][]map[string]any{{{"interfaceType": "PORT", "interfaceName": "1/1", "tagType": "TAG"}}}, failedResult: true, wantError: true},
		{name: "remove failure stops add", previous: map[string]any{"tagged_interfaces": []any{port("1/1")}}, next: map[string]any{"tagged_interfaces": []any{port("1/2")}}, wantOperations: []string{"remove"}, wantPayloads: [][]map[string]any{{{"interfaceType": "PORT", "interfaceName": "1/1", "tagType": "TAG"}}}, failedResult: true, wantError: true},
		{name: "incomplete results", previous: map[string]any{}, next: map[string]any{"tagged_interfaces": []any{port("1/1")}}, wantOperations: []string{"add"}, wantPayloads: [][]map[string]any{{{"interfaceType": "PORT", "interfaceName": "1/1", "tagType": "TAG"}}}, missingResults: true, wantError: true},
		{name: "unchanged ISIS allowed", previous: map[string]any{"tagged_interfaces": []any{map[string]any{"interface_type": "ISIS_LOGICAL_INTERFACE", "interface_name": "1"}}}, next: map[string]any{"tagged_interfaces": []any{map[string]any{"interface_type": "ISIS_LOGICAL_INTERFACE", "interface_name": "1"}}}},
		{name: "ISIS unsupported", previous: map[string]any{}, next: map[string]any{"tagged_interfaces": []any{map[string]any{"interface_type": "ISIS_LOGICAL_INTERFACE", "interface_name": "1"}}}, wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var operations []string
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				operation := strings.TrimPrefix(request.URL.Path, "/v0/operation/vlan/100/interfaces/:")
				operations = append(operations, operation)
				var payload []map[string]any
				if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
					t.Error(err)
				}
				if request.Method != http.MethodPost || len(operations) > len(test.wantPayloads) || !reflect.DeepEqual(payload, test.wantPayloads[len(operations)-1]) {
					t.Errorf("unexpected membership operation: %s %s %v", request.Method, request.URL.Path, payload)
				}
				results := make([]map[string]any, len(payload))
				for index := range payload {
					status := http.StatusOK
					if test.failedResult {
						status = http.StatusForbidden
					}
					results[index] = map[string]any{"statusCode": status, "errorMessage": "test result"}
				}
				if test.missingResults {
					results = results[:0]
				}
				writer.WriteHeader(http.StatusMultiStatus)
				if err := json.NewEncoder(writer).Encode(results); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			test.previous["id"], test.next["id"] = 100, 100
			state, plan := vlanTestModel(t, test.previous), vlanTestModel(t, test.next)
			instance := &vlanResource{client: client.New(server.URL, "", "", false)}
			err := instance.update(context.Background(), &state, &plan, &plan)
			if (err != nil) != test.wantError || !reflect.DeepEqual(operations, test.wantOperations) {
				t.Fatalf("operations = %v, want %v; error = %v", operations, test.wantOperations, err)
			}
		})
	}
}

func TestVlanUpdateMulticastInterfaceOrder(t *testing.T) {
	for _, test := range []struct {
		name                      string
		priorMulticast, priorFlag bool
		flag                      bool
		want                      []map[string]any
		failPatch                 int
	}{
		{"enable multicast", false, false, true, []map[string]any{{"spbMcastEnabled": true}, {"ipInterfaceEnabled": true}}, 0},
		{"enable multicast with disabled interface", false, false, false, []map[string]any{{"spbMcastEnabled": true}, {"ipInterfaceEnabled": false}}, 0},
		{"enable interface after multicast", true, false, true, []map[string]any{{"spbMcastEnabled": true}, {"ipInterfaceEnabled": true}}, 0},
		{"disable interface after multicast", true, true, false, []map[string]any{{"spbMcastEnabled": true}, {"ipInterfaceEnabled": false}}, 0},
		{"multicast PATCH failure", false, false, false, []map[string]any{{"spbMcastEnabled": true}}, 1},
		{"interface PATCH failure", false, false, false, []map[string]any{{"spbMcastEnabled": true}, {"ipInterfaceEnabled": false}}, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			requests := 0
			deviceFlag := test.priorFlag
			deviceMulticast := test.priorMulticast
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				if request.Method == http.MethodGet && request.URL.Path == "/v0/configuration/vlan/100" {
					if err := json.NewEncoder(response).Encode(map[string]any{"id": 100, "spbMcastEnabled": deviceMulticast, "ipInterfaceEnabled": deviceFlag}); err != nil {
						t.Error(err)
					}
					return
				}
				if request.Method == http.MethodGet && request.URL.Path == vlanISIDBasePath {
					_, _ = response.Write([]byte(`{"cvlan":[]}`))
					return
				}
				requests++
				if request.Method != http.MethodPatch || request.URL.Path != "/v0/configuration/vlan/100" {
					t.Errorf("unexpected request: %s %s", request.Method, request.URL.Path)
				}
				var body map[string]any
				if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if requests > len(test.want) || !reflect.DeepEqual(body, test.want[requests-1]) {
					t.Errorf("PATCH %d body = %#v, want sequence %#v", requests, body, test.want)
				}
				if requests == test.failPatch {
					response.WriteHeader(http.StatusForbidden)
					return
				}
				if body["spbMcastEnabled"] == true {
					deviceMulticast = true
					deviceFlag = true
				}
				if flag, present := body["ipInterfaceEnabled"].(bool); present {
					deviceFlag = flag
				}
				response.WriteHeader(http.StatusNoContent)
			}))
			defer server.Close()
			ctx := context.Background()
			resourceSchema := vlanTestSchema()
			planned := vlanTestRaw(t, resourceSchema.Type(), map[string]any{"id": 100, "spb_mcast_enabled": true, "ip_interface_enabled": test.flag})
			request := resource.UpdateRequest{
				Config: tfsdk.Config{Schema: resourceSchema, Raw: planned},
				Plan:   tfsdk.Plan{Schema: resourceSchema, Raw: planned},
				State:  tfsdk.State{Schema: resourceSchema, Raw: vlanTestRaw(t, resourceSchema.Type(), map[string]any{"id": 100, "spb_mcast_enabled": test.priorMulticast, "ip_interface_enabled": test.priorFlag})},
			}
			response := resource.UpdateResponse{State: request.State}
			instance := &vlanResource{client: client.New(server.URL, "", "", false)}
			instance.Update(ctx, request, &response)
			if response.Diagnostics.HasError() != (test.failPatch != 0) {
				t.Fatal(response.Diagnostics)
			}
			var flag types.Bool
			wantFlag := test.flag
			if test.failPatch != 0 {
				wantFlag = test.priorFlag
				if test.failPatch == 2 {
					wantFlag = true
				}
			}
			if diagnostics := response.State.GetAttribute(ctx, path.Root("ip_interface_enabled"), &flag); diagnostics.HasError() || requests != len(test.want) || !flag.Equal(types.BoolValue(wantFlag)) {
				t.Fatalf("PATCH requests = %d, saved flag = %s; %v", requests, flag, diagnostics)
			}
		})
	}
}

func TestVlanUpdateISIDLast(t *testing.T) {
	type patchRequest struct {
		endpoint string
		body     map[string]any
	}
	for _, test := range []struct {
		name      string
		config    map[string]any
		wantFlags map[string]any
		flagsOnly bool
		failPatch int
	}{
		{"both configured", map[string]any{"ip_interface_enabled": false, "spb_mcast_enabled": true}, map[string]any{"ipInterfaceEnabled": false, "spbMcastEnabled": true}, false, 0},
		{"interface only", map[string]any{"ip_interface_enabled": false}, map[string]any{"ipInterfaceEnabled": false}, false, 0},
		{"multicast only", map[string]any{"spb_mcast_enabled": false}, map[string]any{"spbMcastEnabled": false}, false, 0},
		{"omitted flags retain discovered values", map[string]any{}, nil, false, 0},
		{"flags only", map[string]any{"ip_interface_enabled": false, "spb_mcast_enabled": true}, map[string]any{"ipInterfaceEnabled": false, "spbMcastEnabled": true}, true, 0},
		{"main failure stops ISID and flags", map[string]any{"ip_interface_enabled": false}, map[string]any{"ipInterfaceEnabled": false}, false, 1},
		{"flags failure stops ISID", map[string]any{"ip_interface_enabled": false}, map[string]any{"ipInterfaceEnabled": false}, false, 2},
		{"ISID failure returned", map[string]any{"ip_interface_enabled": false}, map[string]any{"ipInterfaceEnabled": false}, false, 3},
	} {
		t.Run(test.name, func(t *testing.T) {
			state := vlanTestModel(t, map[string]any{
				"id": 100, "name": "old", "isid": 500, "isid_name": "old-binding",
				"ip_interface_enabled": false, "spb_mcast_enabled": true,
			})
			plan := vlanTestModel(t, map[string]any{
				"id": 100, "name": "new", "isid": 500, "isid_name": "new-binding",
				"ip_interface_enabled": false, "spb_mcast_enabled": true,
			})
			config := vlanTestModel(t, test.config)
			if !config.SpbMcastEnabled.IsNull() {
				plan.SpbMcastEnabled = config.SpbMcastEnabled
			}
			want := []patchRequest{
				{vlanBasePath + "/100", map[string]any{"name": "new"}},
			}
			if test.flagsOnly {
				plan.Name, plan.IsidName = state.Name, state.IsidName
				want = nil
			}
			for _, name := range []string{"spbMcastEnabled", "ipInterfaceEnabled"} {
				if value, present := test.wantFlags[name]; present {
					want = append(want, patchRequest{vlanBasePath + "/100", map[string]any{name: value}})
				}
			}
			if !test.flagsOnly {
				want = append(want, patchRequest{vlanISIDBasePath + "/500", map[string]any{"name": "new-binding"}})
			}
			if test.failPatch != 0 {
				want = want[:test.failPatch]
			}
			var requests []patchRequest
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				var body map[string]any
				if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if request.Method != http.MethodPatch {
					t.Errorf("unexpected method: %s", request.Method)
				}
				requests = append(requests, patchRequest{request.URL.Path, body})
				if len(requests) == test.failPatch {
					response.WriteHeader(http.StatusForbidden)
					return
				}
				response.WriteHeader(http.StatusNoContent)
			}))
			defer server.Close()
			instance := &vlanResource{client: client.New(server.URL, "", "", false)}
			err := instance.update(context.Background(), &state, &plan, &config)
			if (err != nil) != (test.failPatch != 0) || !reflect.DeepEqual(requests, want) {
				t.Fatalf("requests = %#v, want %#v; error = %v", requests, want, err)
			}
		})
	}
}

func TestVlanUpdateIgnoresReplacementFields(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requests++
		response.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	instance := &vlanResource{client: client.New(server.URL, "", "", false)}
	for _, field := range []string{"address_list"} {
		t.Run(field, func(t *testing.T) {
			state := vlanTestModel(t, map[string]any{"id": 100, "name": "old"})
			plan := vlanTestModel(t, map[string]any{"id": 100, "name": "old", field: []any{}})
			if err := instance.update(context.Background(), &state, &plan, &plan); err != nil {
				t.Fatal(err)
			}
			if requests != 0 {
				t.Fatalf("replacement-only field sent %d requests", requests)
			}
		})
	}
}

func TestVlanDeleteManagementCheck(t *testing.T) {
	for _, test := range []struct {
		name       string
		management bool
		readStatus int
		wantError  bool
		wantDelete bool
	}{
		{name: "management VLAN", management: true, readStatus: http.StatusOK, wantError: true},
		{name: "ordinary VLAN", readStatus: http.StatusOK, wantDelete: true},
		{name: "read forbidden", readStatus: http.StatusForbidden, wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var requests []string
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				requests = append(requests, request.Method+" "+request.URL.EscapedPath())
				if request.URL.Path == vlanISIDBasePath {
					_, _ = response.Write([]byte(`{"cvlan":[]}`))
					return
				}
				if request.Method == http.MethodGet {
					response.WriteHeader(test.readStatus)
					if test.readStatus == http.StatusOK {
						if err := json.NewEncoder(response).Encode(map[string]any{"id": 100, "vrName": "tenant/a", "isMgmtInterface": test.management}); err != nil {
							t.Error(err)
						}
					}
					return
				}
				response.WriteHeader(http.StatusNoContent)
			}))
			defer server.Close()
			ctx := context.Background()
			schema := vlanTestSchema()
			state := tfsdk.State{Schema: schema, Raw: vlanTestRaw(t, schema.Type(), map[string]any{"id": 100, "vr_name": "tenant/a", "is_mgmt_interface": !test.management})}
			instance := &vlanResource{client: client.New(server.URL, "", "", false)}
			var deleted resource.DeleteResponse
			instance.Delete(ctx, resource.DeleteRequest{State: state}, &deleted)
			if deleted.Diagnostics.HasError() != test.wantError {
				t.Fatalf("unexpected delete diagnostics: %v", deleted.Diagnostics)
			}
			wantRequests := []string{"GET /v0/configuration/vlan/100"}
			if test.readStatus == http.StatusOK {
				wantRequests = append(wantRequests, "GET "+vlanISIDBasePath)
			}
			if test.wantDelete {
				wantRequests = append(wantRequests, "DELETE /v0/configuration/vrf/tenant%2Fa/vlan/100")
			}
			if !reflect.DeepEqual(requests, wantRequests) {
				t.Fatalf("unexpected requests: %v", requests)
			}
		})
	}
}

func TestVlanReadDeleteNotFound(t *testing.T) {
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requests = append(requests, request.Method+" "+request.URL.EscapedPath())
		response.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()
	ctx := context.Background()
	schema := vlanTestSchema()
	state := tfsdk.State{Schema: schema, Raw: vlanTestRaw(t, schema.Type(), map[string]any{"id": 100, "vr_name": "tenant/a"})}
	instance := &vlanResource{client: client.New(server.URL, "", "", false)}
	read := resource.ReadResponse{State: state}
	instance.Read(ctx, resource.ReadRequest{State: state}, &read)
	if read.Diagnostics.HasError() || !read.State.Raw.IsNull() {
		t.Fatalf("not-found VLAN not removed: %v", read.Diagnostics)
	}
	var deleted resource.DeleteResponse
	instance.Delete(ctx, resource.DeleteRequest{State: state}, &deleted)
	if deleted.Diagnostics.HasError() {
		t.Fatal(deleted.Diagnostics)
	}
	if !reflect.DeepEqual(requests, []string{"GET /v0/configuration/vlan/100", "GET /v0/configuration/vlan/100"}) {
		t.Fatalf("unexpected requests: %v", requests)
	}
}

func TestVlanIPv6AddressRead(t *testing.T) {
	entry := func(address, family string, mask int, dynamic bool) any {
		return map[string]any{"address": map[string]any{"address": address, "ipAddressType": family, "maskLength": mask}, "dynamic": dynamic}
	}
	configured := entry("2001:db8::1", "IPv6", 64, false)
	expanded := entry("2001:db8:0:0:0:0:0:1", "IPv6", 64, false)
	linkLocal := entry("fe80::1", "IPv6", 64, true)
	for _, test := range []struct {
		name                 string
		prior, current, want []any
	}{
		{"equivalent address with generated link local", []any{configured}, []any{expanded, linkLocal}, []any{configured}},
		{"reordered addresses", []any{configured, entry("2001:db8::2", "IPv6", 64, false)}, []any{linkLocal, entry("2001:db8:0:0:0:0:0:2", "IPv6", 64, false), expanded}, []any{configured, entry("2001:db8::2", "IPv6", 64, false)}},
		{"changed address remains visible", []any{configured}, []any{entry("2001:db8::3", "IPv6", 64, false), linkLocal}, []any{entry("2001:db8::3", "IPv6", 64, false)}},
		{"changed prefix remains visible", []any{configured}, []any{entry("2001:db8::1", "IPv6", 96, false)}, []any{entry("2001:db8::1", "IPv6", 96, false)}},
		{"dynamic global address retained", []any{configured}, []any{expanded, entry("2001:db8::3", "IPv6", 64, true)}, []any{configured, entry("2001:db8::3", "IPv6", 64, true)}},
		{"static link local retained", []any{configured}, []any{expanded, entry("fe80::2", "IPv6", 64, false)}, []any{configured, entry("fe80::2", "IPv6", 64, false)}},
		{"managed link local retained", []any{linkLocal}, []any{linkLocal}, []any{linkLocal}},
		{"import excludes generated link local", nil, []any{expanded, linkLocal}, []any{expanded}},
		{"IPv4 retained", []any{entry("192.0.2.1", "IPv4", 24, false)}, []any{entry("192.0.2.1", "IPv4", 24, false), linkLocal}, []any{entry("192.0.2.1", "IPv4", 24, false)}},
		{"dynamic IPv4 retained", nil, []any{entry("192.0.2.1", "IPv4", 24, true)}, []any{entry("192.0.2.1", "IPv4", 24, true)}},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				if request.Method != http.MethodGet {
					t.Errorf("unexpected write: %s %s", request.Method, request.URL.Path)
				}
				if request.URL.Path == vlanISIDBasePath {
					_, _ = response.Write([]byte(`{"cvlan":[]}`))
					return
				}
				if err := json.NewEncoder(response).Encode(map[string]any{"addressList": test.current, "ipInterfaceEnabled": false}); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			priorValues, ok := vlanTerraformNames(map[string]any{"id": 100, "addressList": test.prior}).(map[string]any)
			if !ok {
				t.Fatal("expected prior VLAN attribute map")
			}
			model := vlanTestModel(t, priorValues)
			instance := &vlanResource{client: client.New(server.URL, "", "", false)}
			if err := instance.read(context.Background(), &model); err != nil {
				t.Fatal(err)
			}
			wantValues, ok := vlanTerraformNames(map[string]any{"addressList": test.want}).(map[string]any)
			if !ok {
				t.Fatal("expected VLAN address attribute map")
			}
			want := vlanTestModel(t, wantValues)
			if !model.AddressList.Equal(want.AddressList) {
				t.Fatalf("addresses = %s, want %s", model.AddressList, want.AddressList)
			}
			if model.IpInterfaceEnabled.ValueBool() {
				t.Fatal("read must preserve the device's false interface flag")
			}
			if err := instance.read(context.Background(), &model); err != nil || !model.AddressList.Equal(want.AddressList) {
				t.Fatalf("repeated refresh changed addresses: %s; %v", model.AddressList, err)
			}
		})
	}
}

func TestVlanMvpnMulticastIPInterface(t *testing.T) {
	ipv6 := []any{map[string]any{"address": map[string]any{"address": "2001:db8::1", "ip_address_type": "IPv6", "mask_length": 64}}}
	mvpn := map[string]any{"isid": 500, "mac_offset": 1}
	for _, test := range []struct {
		name                                                      string
		configMvpn, stateMvpn                                     bool
		configuredMulticast, storedMulticast, configuredInterface any
		want                                                      types.Bool
		wantError                                                 bool
	}{
		{"all config", true, false, true, nil, true, types.BoolValue(true), false},
		{"no addresses all config", true, false, true, nil, true, types.BoolValue(true), false},
		{"no addresses state prerequisites", false, true, nil, true, true, types.BoolValue(true), false},
		{"no addresses config multicast state MVPN", false, true, true, false, true, types.BoolValue(true), false},
		{"empty addresses all config", true, false, true, nil, true, types.BoolValue(true), false},
		{"no addresses missing MVPN", false, false, true, nil, true, types.BoolValue(true), true},
		{"no addresses missing multicast", true, false, nil, false, true, types.BoolValue(true), true},
		{"all state prerequisites", false, true, nil, true, true, types.BoolValue(true), false},
		{"config multicast state MVPN", false, true, true, false, true, types.BoolValue(true), false},
		{"config MVPN state multicast", true, false, nil, true, true, types.BoolValue(true), false},
		{"missing MVPN", false, false, true, nil, true, types.BoolValue(true), true},
		{"missing multicast", true, false, nil, false, true, types.BoolValue(true), true},
		{"false overrides state true", false, true, false, true, true, types.BoolValue(true), true},
		{"auto enable config MVPN", true, false, true, false, nil, types.BoolValue(true), false},
		{"auto enable state MVPN", false, true, true, false, nil, types.BoolValue(true), false},
		{"auto disable config MVPN", true, false, false, true, nil, types.BoolValue(false), false},
		{"auto disable state MVPN", false, true, false, true, nil, types.BoolValue(false), false},
		{"unchanged false config MVPN preserves device interface", true, false, false, false, nil, types.BoolValue(true), false},
		{"unchanged false state MVPN preserves device interface", false, true, false, false, nil, types.BoolValue(true), false},
		{"unknown prior multicast preserves device interface", false, true, false, tftypes.NewValue(tftypes.Bool, tftypes.UnknownValue), nil, types.BoolValue(true), false},
		{"null prior multicast preserves device interface", false, true, false, nil, nil, types.BoolValue(true), false},
		{"auto enable new MVPN", true, false, true, nil, nil, types.BoolValue(true), false},
		{"disabled multicast preserves device interface for new MVPN", true, false, false, nil, nil, types.BoolValue(true), false},
		{"explicit false conflicts with enable", true, false, true, false, false, types.BoolValue(false), true},
		{"matching explicit false", true, false, false, true, false, types.BoolValue(false), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			resourceSchema := vlanTestSchema()
			configured := map[string]any{"id": 100, "address_list": ipv6, "spb_mcast_enabled": test.configuredMulticast, "ip_interface_enabled": test.configuredInterface}
			storedMulticast := test.storedMulticast
			_, unknownMulticast := storedMulticast.(tftypes.Value)
			if unknownMulticast {
				storedMulticast = nil
			}
			stored := map[string]any{"id": 100, "address_list": ipv6, "spb_mcast_enabled": storedMulticast, "ip_interface_enabled": true}
			if strings.HasPrefix(test.name, "no addresses") {
				delete(configured, "address_list")
				delete(stored, "address_list")
			}
			if strings.HasPrefix(test.name, "empty addresses") {
				configured["address_list"], stored["address_list"] = []any{}, []any{}
			}
			if test.configMvpn {
				configured["mvpn_isid"] = mvpn
			}
			if test.stateMvpn {
				stored["mvpn_isid"] = mvpn
			}
			config := tfsdk.Config{Schema: resourceSchema, Raw: vlanTestRaw(t, resourceSchema.Type(), configured)}
			var validated resource.ValidateConfigResponse
			instance := &vlanResource{}
			instance.ValidateConfig(ctx, resource.ValidateConfigRequest{Config: config}, &validated)
			planned := make(map[string]any)
			for name, value := range configured {
				planned[name] = value
			}
			if test.configuredInterface == nil {
				planned["ip_interface_enabled"] = true
			}
			request := resource.ModifyPlanRequest{Config: config, Plan: tfsdk.Plan{Schema: resourceSchema, Raw: vlanTestRaw(t, resourceSchema.Type(), planned)}, State: tfsdk.State{Schema: resourceSchema, Raw: vlanTestRaw(t, resourceSchema.Type(), stored)}}
			if unknownMulticast {
				if diagnostics := request.State.SetAttribute(ctx, path.Root("spb_mcast_enabled"), types.BoolUnknown()); diagnostics.HasError() {
					t.Fatal(diagnostics)
				}
			}
			if strings.Contains(test.name, "new MVPN") {
				request.State.Raw = tftypes.NewValue(request.State.Raw.Type(), nil)
			}
			response := resource.ModifyPlanResponse{Plan: request.Plan}
			instance.ModifyPlan(ctx, request, &response)
			if response.Diagnostics.HasError() != test.wantError {
				t.Fatalf("planning = %v", response.Diagnostics)
			}
			if !test.wantError {
				if validated.Diagnostics.HasError() {
					t.Fatal(validated.Diagnostics)
				}
				var flag types.Bool
				if diagnostics := response.Plan.GetAttribute(ctx, path.Root("ip_interface_enabled"), &flag); diagnostics.HasError() || !flag.Equal(test.want) {
					t.Fatalf("flag = %s, want %s; %v", flag, test.want, diagnostics)
				}
			}
		})
	}
}

func TestVlanMvpnIPv4ConfigConflict(t *testing.T) {
	for _, test := range []struct {
		name, family, address string
		mask                  int
		unknown, wantError    bool
	}{
		{"IPv4 conflict", "IPv4", "192.0.2.1", 24, false, true},
		{"IPv6 allowed", "IPv6", "2001:db8::1", 64, false, false},
		{"unknown addresses defer", "IPv4", "192.0.2.1", 24, true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			resourceSchema := vlanTestSchema()
			plan := tfsdk.Plan{Schema: resourceSchema, Raw: vlanTestRaw(t, resourceSchema.Type(), map[string]any{
				"id": 100, "mvpn_isid": map[string]any{"isid": 500, "mac_offset": 1},
				"address_list": []any{map[string]any{"address": map[string]any{"address": test.address, "ip_address_type": test.family, "mask_length": test.mask}}},
			})}
			if test.unknown {
				var addresses types.List
				if diagnostics := plan.GetAttribute(ctx, path.Root("address_list"), &addresses); diagnostics.HasError() {
					t.Fatal(diagnostics)
				}
				if diagnostics := plan.SetAttribute(ctx, path.Root("address_list"), types.ListUnknown(addresses.ElementType(ctx))); diagnostics.HasError() {
					t.Fatal(diagnostics)
				}
			}
			var response resource.ValidateConfigResponse
			(&vlanResource{}).ValidateConfig(ctx, resource.ValidateConfigRequest{Config: tfsdk.Config{Schema: resourceSchema, Raw: plan.Raw}}, &response)
			if response.Diagnostics.HasError() != test.wantError {
				t.Fatalf("validation = %v", response.Diagnostics)
			}
			if test.wantError && (len(response.Diagnostics) != 1 || response.Diagnostics[0].Summary() != "MVPN conflicts with IPv4") {
				t.Fatal(response.Diagnostics)
			}
		})
	}
}

func TestVlanIPInterfaceIPv4Requirement(t *testing.T) {
	ipv4 := []any{map[string]any{"address": map[string]any{"address": "192.0.2.1", "ip_address_type": "IPv4", "mask_length": 24}}}
	ipv6 := []any{map[string]any{"address": map[string]any{"address": "2001:db8::1", "ip_address_type": "IPv6", "mask_length": 64}}}
	invalid := []any{map[string]any{"address": map[string]any{"address": "invalid", "ip_address_type": "IPv4", "mask_length": 24}}}
	for _, test := range []struct {
		name                               string
		configured, stored                 []any
		create, enabled, mvpn, unknown     bool
		wantValidationError, wantPlanError bool
	}{
		{"configured IPv4", ipv4, nil, true, true, false, false, false, false},
		{"mixed addresses", append(append([]any{}, ipv6...), ipv4...), nil, true, true, false, false, false, false},
		{"IPv6 only", ipv6, nil, true, true, false, false, false, true},
		{"IPv6 replaces state IPv4", ipv6, ipv4, false, true, false, false, false, true},
		{"empty addresses", []any{}, ipv4, false, true, false, false, false, true},
		{"invalid IPv4", invalid, nil, true, true, false, false, true, true},
		{"new omitted addresses", nil, nil, true, true, false, false, false, true},
		{"state IPv4", nil, ipv4, false, true, false, false, false, false},
		{"state IPv6", nil, ipv6, false, true, false, false, false, true},
		{"invalid state IPv4", nil, invalid, false, true, false, false, false, true},
		{"MVPN alone", nil, nil, true, true, true, false, false, true},
		{"MVPN IPv6 only", ipv6, nil, true, true, true, false, false, true},
		{"MVPN with IPv4", ipv4, nil, true, true, true, false, true, false},
		{"disabled interface", ipv6, nil, true, false, false, false, false, false},
		{"unknown addresses", nil, nil, true, true, false, true, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			resourceSchema := vlanTestSchema()
			values := map[string]any{"id": 100, "ip_interface_enabled": test.enabled, "address_list": test.configured}
			if test.mvpn {
				values["mvpn_isid"] = map[string]any{"isid": 500, "mac_offset": 1}
			}
			raw := vlanTestRaw(t, resourceSchema.Type(), values)
			if test.unknown {
				var attributes map[string]tftypes.Value
				if err := raw.As(&attributes); err != nil {
					t.Fatal(err)
				}
				attributes["address_list"] = tftypes.NewValue(attributes["address_list"].Type(), tftypes.UnknownValue)
				raw = tftypes.NewValue(raw.Type(), attributes)
			}
			config := tfsdk.Config{Schema: resourceSchema, Raw: raw}
			instance := &vlanResource{}
			var validated resource.ValidateConfigResponse
			instance.ValidateConfig(ctx, resource.ValidateConfigRequest{Config: config}, &validated)
			stored := vlanTestRaw(t, resourceSchema.Type(), map[string]any{"id": 100, "address_list": test.stored})
			if test.create {
				stored = tftypes.NewValue(stored.Type(), nil)
			}
			request := resource.ModifyPlanRequest{Config: config, Plan: tfsdk.Plan{Schema: resourceSchema, Raw: raw}, State: tfsdk.State{Schema: resourceSchema, Raw: stored}}
			if test.configured == nil && !test.create && !test.unknown {
				var addresses types.List
				if diagnostics := request.Plan.GetAttribute(ctx, path.Root("address_list"), &addresses); diagnostics.HasError() {
					t.Fatal(diagnostics)
				}
				if diagnostics := request.Plan.SetAttribute(ctx, path.Root("address_list"), types.ListUnknown(addresses.ElementType(ctx))); diagnostics.HasError() {
					t.Fatal(diagnostics)
				}
			}
			planned := resource.ModifyPlanResponse{Plan: request.Plan}
			instance.ModifyPlan(ctx, request, &planned)
			if validated.Diagnostics.HasError() != test.wantValidationError || planned.Diagnostics.HasError() != test.wantPlanError {
				t.Fatalf("validation = %v; planning = %v", validated.Diagnostics, planned.Diagnostics)
			}
		})
	}
}

func TestVlanIPInterfaceUnknownIPv4Fields(t *testing.T) {
	for _, field := range []string{"address", "ip_address_type", "mask_length"} {
		t.Run(field, func(t *testing.T) {
			ctx := context.Background()
			resourceSchema := vlanTestSchema()
			raw := vlanTestRaw(t, resourceSchema.Type(), map[string]any{
				"id": 100, "ip_interface_enabled": true,
				"address_list": []any{map[string]any{"address": map[string]any{"address": "192.0.2.1", "ip_address_type": "IPv4", "mask_length": 24}}},
			})
			plan := tfsdk.Plan{Schema: resourceSchema, Raw: raw}
			var value attr.Value = types.StringUnknown()
			if field == "mask_length" {
				value = types.Int64Unknown()
			}
			if diagnostics := plan.SetAttribute(ctx, path.Root("address_list").AtListIndex(0).AtName("address").AtName(field), value); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			config := tfsdk.Config{Schema: resourceSchema, Raw: plan.Raw}
			instance := &vlanResource{}
			var validated resource.ValidateConfigResponse
			instance.ValidateConfig(ctx, resource.ValidateConfigRequest{Config: config}, &validated)
			request := resource.ModifyPlanRequest{Config: config, Plan: plan, State: tfsdk.State{Schema: resourceSchema, Raw: tftypes.NewValue(raw.Type(), nil)}}
			planned := resource.ModifyPlanResponse{Plan: plan}
			instance.ModifyPlan(ctx, request, &planned)
			if validated.Diagnostics.HasError() || planned.Diagnostics.HasError() {
				t.Fatalf("unknown IPv4 field must defer validation: %v; %v", validated.Diagnostics, planned.Diagnostics)
			}
		})
	}
}

func TestVlanMulticastConfigValidation(t *testing.T) {
	ipv4 := []any{map[string]any{"address": map[string]any{"address": "192.0.2.1", "ip_address_type": "IPv4", "mask_length": 24}}}
	ipv6 := []any{map[string]any{"address": map[string]any{"address": "2001:db8::1", "ip_address_type": "IPv6", "mask_length": 64}}}
	mvpn := map[string]any{"isid": 500, "mac_offset": 1}
	for _, test := range []struct {
		name             string
		addresses        []any
		mvpn             any
		multicast        bool
		interfaceEnabled bool
		wantError        bool
	}{
		{"no addresses multicast rejected", nil, nil, true, false, true},
		{"empty addresses multicast rejected", []any{}, nil, true, false, true},
		{"IPv6 multicast rejected", ipv6, nil, true, false, true},
		{"IPv4 multicast allowed", ipv4, nil, true, true, false},
		{"mixed multicast allowed", append(append([]any{}, ipv6...), ipv4...), nil, true, true, false},
		{"MVPN multicast controls omitted interface", nil, mvpn, true, false, false},
		{"IPv6 MVPN multicast allowed", ipv6, mvpn, true, true, false},
		{"IPv4 interface without multicast", ipv4, nil, false, true, false},
		{"IPv4 disabled interface allowed", ipv4, nil, false, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			resourceSchema := vlanTestSchema()
			config := tfsdk.Config{Schema: resourceSchema, Raw: vlanTestRaw(t, resourceSchema.Type(), map[string]any{
				"id": 100, "address_list": test.addresses, "mvpn_isid": test.mvpn,
				"spb_mcast_enabled": test.multicast, "ip_interface_enabled": test.interfaceEnabled,
			})}
			if test.mvpn != nil && test.addresses == nil {
				plan := tfsdk.Plan{Schema: resourceSchema, Raw: config.Raw}
				if diagnostics := plan.SetAttribute(ctx, path.Root("ip_interface_enabled"), types.BoolNull()); diagnostics.HasError() {
					t.Fatal(diagnostics)
				}
				config.Raw = plan.Raw
			}
			var response resource.ValidateConfigResponse
			(&vlanResource{}).ValidateConfig(ctx, resource.ValidateConfigRequest{Config: config}, &response)
			if response.Diagnostics.HasError() {
				t.Fatalf("unexpected config validation error: %v", response.Diagnostics)
			}
			request := resource.ModifyPlanRequest{
				Config: config,
				Plan:   tfsdk.Plan{Schema: resourceSchema, Raw: config.Raw},
				State:  tfsdk.State{Schema: resourceSchema, Raw: tftypes.NewValue(config.Raw.Type(), nil)},
			}
			planned := resource.ModifyPlanResponse{Plan: request.Plan}
			(&vlanResource{}).ModifyPlan(ctx, request, &planned)
			if planned.Diagnostics.HasError() != test.wantError {
				t.Fatalf("planning = %v, want error = %t", planned.Diagnostics, test.wantError)
			}
		})
	}
	for _, unknown := range []string{"address_list", "mvpn_isid", "spb_mcast_enabled"} {
		t.Run("unknown "+unknown, func(t *testing.T) {
			ctx := context.Background()
			resourceSchema := vlanTestSchema()
			addresses := ipv6
			if unknown == "spb_mcast_enabled" {
				addresses = ipv4
			}
			raw := vlanTestRaw(t, resourceSchema.Type(), map[string]any{
				"id": 100, "address_list": addresses, "spb_mcast_enabled": true, "ip_interface_enabled": false,
			})
			var values map[string]tftypes.Value
			if err := raw.As(&values); err != nil {
				t.Fatal(err)
			}
			values[unknown] = tftypes.NewValue(values[unknown].Type(), tftypes.UnknownValue)
			config := tfsdk.Config{Schema: resourceSchema, Raw: tftypes.NewValue(raw.Type(), values)}
			var response resource.ValidateConfigResponse
			(&vlanResource{}).ValidateConfig(ctx, resource.ValidateConfigRequest{Config: config}, &response)
			if response.Diagnostics.HasError() {
				t.Fatalf("unknown prerequisite must defer validation: %v", response.Diagnostics)
			}
		})
	}
}

func TestVlanIPv6InterfaceFlagPlan(t *testing.T) {
	address := func(family, ip string) any {
		mask := 64
		if family == "IPv4" {
			mask = 24
		}
		return map[string]any{"address": map[string]any{"address": ip, "ip_address_type": family, "mask_length": mask}}
	}
	ipv4 := []any{address("IPv4", "192.0.2.1")}
	ipv6 := []any{address("IPv6", "2001:db8::1")}
	mixed := []any{address("IPv4", "192.0.2.1"), address("IPv6", "2001:db8::1")}
	for _, test := range []struct {
		name             string
		prior, addresses []any
		configured       any
		stored           bool
		create           bool
		want             types.Bool
		wantError        bool
		multicast        any
		priorMulticast   any
	}{
		{"new IPv6", nil, ipv6, nil, true, true, types.BoolValue(true), false, false, nil},
		{"IPv4 to IPv6", ipv4, ipv6, nil, true, false, types.BoolValue(true), false, false, false},
		{"unchanged IPv6", ipv6, ipv6, nil, false, false, types.BoolValue(false), false, false, false},
		{"explicit false", ipv4, ipv6, false, true, false, types.BoolValue(false), false, false, false},
		{"IPv6 explicit true", ipv4, ipv6, true, true, false, types.BoolValue(true), true, false, false},
		{"mixed explicit true", ipv4, mixed, true, true, false, types.BoolValue(true), false, false, false},
		{"mixed omitted flag", ipv4, mixed, nil, true, false, types.BoolValue(true), false, false, false},
		{"IPv4 true allowed without multicast", ipv4, ipv4, true, true, false, types.BoolValue(true), false, false, false},
		{"IPv4 true allowed with multicast", ipv4, ipv4, true, true, false, types.BoolValue(true), false, true, true},
		{"no addresses true rejected", nil, nil, true, true, true, types.BoolValue(true), true, false, nil},
		{"multicast from state without IPv4 rejects true", ipv6, nil, true, true, false, types.BoolValue(true), true, nil, true},
		{"IPv6 multicast rejects explicit true", ipv6, ipv6, true, true, false, types.BoolValue(true), true, true, true},
		{"state IPv6 configured multicast true", ipv6, nil, nil, true, false, types.BoolValue(true), true, true, true},
		{"state IPv6 configured multicast false", ipv6, nil, nil, true, false, types.BoolValue(true), false, false, false},
		{"configured IPv6 only", ipv6, ipv6, nil, true, false, types.BoolValue(true), false, nil, nil},
		{"configured multicast true only", ipv4, ipv4, nil, false, false, types.BoolValue(false), false, true, true},
		{"configured multicast false only", ipv4, ipv4, nil, true, false, types.BoolValue(true), false, false, false},
		{"IPv6 multicast without MVPN rejects explicit false", ipv6, ipv6, false, false, false, types.BoolValue(false), true, true, false},
		{"unchanged IPv6 multicast without MVPN rejected", ipv6, ipv6, false, false, false, types.BoolValue(false), true, true, true},
		{"multicast transition without IPv4 rejects explicit true", ipv6, ipv6, true, false, false, types.BoolValue(true), true, true, false},
		{"state IPv6 explicit true rejected", ipv6, nil, true, true, false, types.BoolValue(true), true, false, false},
		{"state IPv6 only", ipv6, nil, nil, true, false, types.BoolValue(true), false, nil, nil},
		{"neither configured", ipv4, ipv4, nil, false, false, types.BoolValue(false), false, nil, nil},
		{"unknown multicast defers", ipv4, ipv4, true, true, false, types.BoolValue(true), false, tftypes.UnknownValue, false},
		{"new IPv4 omitted multicast accepts true", nil, ipv4, true, false, true, types.BoolValue(true), false, nil, nil},
		{"new IPv6 omitted multicast rejects true", nil, ipv6, true, false, true, types.BoolValue(true), true, nil, nil},
		{"new addressless omitted multicast rejects true", nil, nil, true, false, true, types.BoolValue(true), true, nil, nil},
		{"new unknown configured multicast defers", nil, ipv4, true, false, true, types.BoolValue(true), false, tftypes.UnknownValue, nil},
		{"new multicast without IPv4 rejects true", nil, nil, true, false, true, types.BoolValue(true), true, true, nil},
		{"new multicast without addresses rejected", nil, nil, nil, false, true, types.BoolValue(false), true, true, nil},
		{"new multicast without addresses rejects false", nil, nil, false, false, true, types.BoolValue(false), true, true, nil},
		{"new IPv6 multicast without MVPN rejected", nil, ipv6, nil, false, true, types.BoolValue(false), true, true, nil},
		{"non-MVPN multicast does not force interface", ipv4, ipv4, nil, false, false, types.BoolValue(false), false, true, false},
		{"IPv6 multicast false to true without MVPN rejected", ipv6, ipv6, nil, false, false, types.BoolValue(false), true, true, false},
		{"multicast true to false", ipv4, ipv4, nil, true, false, types.BoolValue(true), false, false, true},
		{"multicast first configured", ipv4, ipv4, nil, false, false, types.BoolValue(false), false, false, nil},
		{"IPv6 address changed", ipv6, []any{address("IPv6", "2001:db8::2")}, nil, false, false, types.BoolValue(false), false, nil, nil},
		{"IPv6 spelling only", ipv6, []any{address("IPv6", "2001:0DB8:0:0:0:0:0:1")}, nil, false, false, types.BoolValue(false), false, nil, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			resourceSchema := vlanTestSchema()
			plannedFlag := test.configured
			if plannedFlag == nil {
				plannedFlag = test.stored
			}
			request := resource.ModifyPlanRequest{
				Config: tfsdk.Config{Schema: resourceSchema, Raw: vlanTestRaw(t, resourceSchema.Type(), map[string]any{"id": 100, "address_list": test.addresses, "ip_interface_enabled": test.configured, "spb_mcast_enabled": test.multicast})},
				Plan:   tfsdk.Plan{Schema: resourceSchema, Raw: vlanTestRaw(t, resourceSchema.Type(), map[string]any{"id": 100, "address_list": test.addresses, "ip_interface_enabled": plannedFlag, "spb_mcast_enabled": test.multicast})},
				State:  tfsdk.State{Schema: resourceSchema, Raw: vlanTestRaw(t, resourceSchema.Type(), map[string]any{"id": 100, "address_list": test.prior, "ip_interface_enabled": test.stored, "spb_mcast_enabled": test.priorMulticast})},
			}
			if test.addresses == nil && !test.create {
				request.Plan.Raw = request.State.Raw
			}
			if test.multicast == tftypes.UnknownValue {
				for _, raw := range []*tftypes.Value{&request.Config.Raw, &request.Plan.Raw} {
					var values map[string]tftypes.Value
					if err := raw.As(&values); err != nil {
						t.Fatal(err)
					}
					values["spb_mcast_enabled"] = tftypes.NewValue(tftypes.Bool, tftypes.UnknownValue)
					*raw = tftypes.NewValue(raw.Type(), values)
				}
			}
			if test.create {
				request.State.Raw = tftypes.NewValue(request.State.Raw.Type(), nil)
				if test.multicast == nil {
					if diagnostics := request.Plan.SetAttribute(ctx, path.Root("spb_mcast_enabled"), types.BoolUnknown()); diagnostics.HasError() {
						t.Fatal(diagnostics)
					}
				}
			}
			instance := &vlanResource{}
			response := resource.ModifyPlanResponse{Plan: request.Plan}
			instance.ModifyPlan(ctx, request, &response)
			if response.Diagnostics.HasError() != test.wantError {
				t.Fatalf("planning=%v; want error=%t", response.Diagnostics, test.wantError)
			}
			var flag types.Bool
			if diagnostics := response.Plan.GetAttribute(ctx, path.Root("ip_interface_enabled"), &flag); diagnostics.HasError() || !flag.Equal(test.want) {
				t.Fatalf("planned flag = %s, want %s; %v", flag, test.want, diagnostics)
			}
			if (test.name == "state IPv6 only" || test.name == "unchanged IPv6") && !response.Plan.Raw.Equal(request.State.Raw) {
				t.Fatal("unchanged IPv6 must not introduce a plan difference")
			}
		})
	}
}

func TestVlanInterfaceNameConfigValidation(t *testing.T) {
	ctx := context.Background()
	resourceSchema := vlanTestSchema()
	for _, attribute := range []string{"tagged_interfaces", "untagged_interfaces"} {
		for _, test := range []struct {
			name, kind, port, unknown string
			wantError                 bool
		}{
			{name: "colon port", kind: "PORT", port: "1:3"},
			{name: "multi-digit port", kind: "PORT", port: "12:48"},
			{name: "slash port", kind: "PORT", port: "1/3", wantError: true},
			{name: "missing separator", kind: "PORT", port: "13", wantError: true},
			{name: "nonnumeric", kind: "PORT", port: "slot:3", wantError: true},
			{name: "extra separator", kind: "PORT", port: "1:3:4", wantError: true},
			{name: "whitespace", kind: "PORT", port: "1:3 ", wantError: true},
			{name: "empty", kind: "PORT", wantError: true},
			{name: "LAG unchanged", kind: "LAG", port: "10"},
			{name: "ISIS unchanged", kind: "ISIS_LOGICAL_INTERFACE", port: "1"},
			{name: "unknown name", kind: "PORT", unknown: "interface_name"},
			{name: "unknown type", port: "1/3", unknown: "interface_type"},
		} {
			t.Run(attribute+"/"+test.name, func(t *testing.T) {
				raw := vlanTestRaw(t, resourceSchema.Type(), map[string]any{attribute: []any{map[string]any{"interface_type": test.kind, "interface_name": test.port}}})
				if test.unknown != "" {
					var root, fields map[string]tftypes.Value
					var entries []tftypes.Value
					if err := raw.As(&root); err != nil {
						t.Fatal(err)
					}
					if err := root[attribute].As(&entries); err != nil {
						t.Fatal(err)
					}
					if err := entries[0].As(&fields); err != nil {
						t.Fatal(err)
					}
					fields[test.unknown] = tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
					entries[0] = tftypes.NewValue(entries[0].Type(), fields)
					root[attribute] = tftypes.NewValue(root[attribute].Type(), entries)
					raw = tftypes.NewValue(raw.Type(), root)
				}
				var response resource.ValidateConfigResponse
				(&vlanResource{}).ValidateConfig(ctx, resource.ValidateConfigRequest{Config: tfsdk.Config{Schema: resourceSchema, Raw: raw}}, &response)
				if response.Diagnostics.HasError() != test.wantError {
					t.Fatalf("unexpected diagnostics: %v", response.Diagnostics)
				}
				if test.wantError {
					if len(response.Diagnostics) != 1 {
						t.Fatal(response.Diagnostics)
					}
					diagnostic, ok := response.Diagnostics[0].(diag.DiagnosticWithPath)
					if !ok || !diagnostic.Path().Equal(path.Root(attribute).AtListIndex(0).AtName("interface_name")) || !strings.Contains(diagnostic.Detail(), "1:3") {
						t.Fatalf("missing port format guidance at interface_name: %v", response.Diagnostics)
					}
				}
			})
		}
	}
}

func TestVlanNameConfigValidation(t *testing.T) {
	for _, test := range []struct {
		name      string
		value     any
		unknown   bool
		wantError bool
	}{
		{"omitted", nil, false, false},
		{"empty", "", false, true},
		{"custom", "my-vlan", false, false},
		{"default", "VLAN-100", false, false},
		{"unknown", nil, true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			resourceSchema := vlanTestSchema()
			raw := vlanTestRaw(t, resourceSchema.Type(), map[string]any{"id": 100, "name": test.value})
			if test.unknown {
				var values map[string]tftypes.Value
				if err := raw.As(&values); err != nil {
					t.Fatal(err)
				}
				values["name"] = tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
				raw = tftypes.NewValue(raw.Type(), values)
			}
			var response resource.ValidateConfigResponse
			(&vlanResource{}).ValidateConfig(ctx, resource.ValidateConfigRequest{Config: tfsdk.Config{Schema: resourceSchema, Raw: raw}}, &response)
			if response.Diagnostics.HasError() != test.wantError {
				t.Fatalf("unexpected name diagnostics: %v", response.Diagnostics)
			}
		})
	}
}

func TestVlanIPv6ConfigValidation(t *testing.T) {
	for _, test := range []struct {
		name, family, address string
		mask                  int
		flag                  any
		wantError             bool
	}{
		{"compressed", "IPv6", "2001:db8::1", 64, nil, false},
		{"expanded", "IPv6", "2001:db8:0:0:0:0:0:1", 64, false, false},
		{"IPv6 explicit true", "IPv6", "2001:db8::1", 64, true, true},
		{"IPv4 flag allowed without multicast", "IPv4", "192.0.2.1", 24, true, false},
		{"invalid IPv6", "IPv6", "2001:db8:::1", 64, nil, true},
		{"IPv6 wrong family", "IPv4", "2001:db8::1", 24, nil, true},
		{"IPv6 prefix too long", "IPv6", "2001:db8::1", 129, nil, true},
		{"IPv6 prefix too short", "IPv6", "2001:db8::1", 0, nil, true},
		{"IPv6 host prefix", "IPv6", "2001:db8::1", 128, nil, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			resourceSchema := vlanTestSchema()
			values := map[string]any{
				"id": 100, "ip_interface_enabled": test.flag, "spb_mcast_enabled": false,
				"address_list": []any{map[string]any{"address": map[string]any{"address": test.address, "ip_address_type": test.family, "mask_length": test.mask}}},
			}
			var response resource.ValidateConfigResponse
			(&vlanResource{}).ValidateConfig(ctx, resource.ValidateConfigRequest{Config: tfsdk.Config{Schema: resourceSchema, Raw: vlanTestRaw(t, resourceSchema.Type(), values)}}, &response)
			if response.Diagnostics.HasError() != test.wantError {
				t.Fatalf("unexpected validation diagnostics: %v", response.Diagnostics)
			}
		})
	}
}

func TestVlanSpbmSTPConfig(t *testing.T) {
	for _, test := range []struct {
		name, vlanType, unknown string
		stp                     any
		wantError               bool
	}{
		{"backbone STP 62", "SPBM_BVLAN", "", "62", false},
		{"backbone STP 0", "SPBM_BVLAN", "", "0", true},
		{"backbone STP missing", "SPBM_BVLAN", "", nil, true},
		{"backbone STP unknown", "SPBM_BVLAN", "stp_name", nil, false},
		{"VLAN type unknown", "", "vlan_type", "0", false},
		{"port STP 0", "PORT_MSTP_RSTP", "", "0", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			resourceSchema := vlanTestSchema()
			raw := vlanTestRaw(t, resourceSchema.Type(), map[string]any{"id": 100, "vlan_type": test.vlanType, "stp_name": test.stp})
			if test.unknown != "" {
				var values map[string]tftypes.Value
				if err := raw.As(&values); err != nil {
					t.Fatal(err)
				}
				values[test.unknown] = tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
				raw = tftypes.NewValue(raw.Type(), values)
			}
			var response resource.ValidateConfigResponse
			(&vlanResource{}).ValidateConfig(ctx, resource.ValidateConfigRequest{Config: tfsdk.Config{Schema: resourceSchema, Raw: raw}}, &response)
			if response.Diagnostics.HasError() != test.wantError {
				t.Fatalf("unexpected STP validation diagnostics: %v", response.Diagnostics)
			}
		})
	}
}

func TestVlanTypeAndSecondaryConfig(t *testing.T) {
	for _, test := range []struct {
		name, configuredType, storedType string
		secondary                        []any
		unknown                          bool
		configError, planError           bool
	}{
		{"port", "PORT_MSTP_RSTP", "", nil, false, false, false},
		{"protocol", "PROTOCOL_MSTP_RSTP", "", nil, false, false, false},
		{"isolated subscriber", "PVLAN_ISOLATED_SUBSCRIBER", "", nil, false, true, false},
		{"nonisolated subscriber", "PVLAN_NONISOLATED_SUBSCRIBER", "", nil, false, true, false},
		{"private network", "PVLAN_NETWORK", "", nil, false, true, false},
		{"VMAN", "VMAN", "", nil, false, true, false},
		{"VLAN", "VLAN", "", nil, false, true, false},
		{"private missing IDs", "PVLAN_MSTP_RSTP", "", nil, false, true, true},
		{"private empty IDs", "PVLAN_MSTP_RSTP", "", []any{}, false, true, true},
		{"private IDs provided", "PVLAN_MSTP_RSTP", "", []any{101}, false, false, false},
		{"private unknown IDs", "PVLAN_MSTP_RSTP", "", nil, true, false, false},
		{"state private missing IDs", "PORT_MSTP_RSTP", "PVLAN_MSTP_RSTP", nil, false, false, true},
		{"state private empty IDs", "PORT_MSTP_RSTP", "PVLAN_MSTP_RSTP", []any{}, false, false, true},
		{"state private IDs provided", "PORT_MSTP_RSTP", "PVLAN_MSTP_RSTP", []any{101}, false, false, false},
		{"state private unknown IDs", "PORT_MSTP_RSTP", "PVLAN_MSTP_RSTP", nil, true, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			resourceSchema := vlanTestSchema()
			raw := vlanTestRaw(t, resourceSchema.Type(), map[string]any{"id": 100, "vlan_type": test.configuredType, "stp_name": "0", "protocol": "IPv6", "secondary_id_list": test.secondary})
			if test.unknown {
				var values map[string]tftypes.Value
				if err := raw.As(&values); err != nil {
					t.Fatal(err)
				}
				values["secondary_id_list"] = tftypes.NewValue(values["secondary_id_list"].Type(), tftypes.UnknownValue)
				raw = tftypes.NewValue(raw.Type(), values)
			}
			state := tftypes.NewValue(raw.Type(), nil)
			if test.storedType != "" {
				state = vlanTestRaw(t, resourceSchema.Type(), map[string]any{"id": 100, "vlan_type": test.storedType, "stp_name": "0", "secondary_id_list": []any{101}})
			}
			instance := &vlanResource{}
			config := tfsdk.Config{Schema: resourceSchema, Raw: raw}
			var validation resource.ValidateConfigResponse
			instance.ValidateConfig(ctx, resource.ValidateConfigRequest{Config: config}, &validation)
			request := resource.ModifyPlanRequest{Config: config, Plan: tfsdk.Plan{Schema: resourceSchema, Raw: raw}, State: tfsdk.State{Schema: resourceSchema, Raw: state}}
			planning := resource.ModifyPlanResponse{Plan: request.Plan}
			instance.ModifyPlan(ctx, request, &planning)
			if validation.Diagnostics.HasError() != test.configError || planning.Diagnostics.HasError() != test.planError {
				t.Fatalf("config diagnostics = %v; plan diagnostics = %v", validation.Diagnostics, planning.Diagnostics)
			}
		})
	}
}

func TestVlanValidationAndImport(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct {
		name         string
		vlanType     string
		secondaryIDs []any
		unknown      bool
		valid        bool
	}{
		{name: "null", vlanType: "PVLAN_MSTP_RSTP", valid: true},
		{name: "empty", vlanType: "PVLAN_MSTP_RSTP", secondaryIDs: []any{}, valid: true},
		{name: "single", vlanType: "PVLAN_MSTP_RSTP", secondaryIDs: []any{101}, valid: true},
		{name: "multiple", vlanType: "PVLAN_MSTP_RSTP", secondaryIDs: []any{101, 102}, valid: false},
		{name: "other type", vlanType: "PORT_MSTP_RSTP", secondaryIDs: []any{101, 102}, valid: true},
		{name: "unknown", vlanType: "PVLAN_MSTP_RSTP", unknown: true, valid: true},
	} {
		t.Run("secondary IDs/"+test.name, func(t *testing.T) {
			model := vlanTestModel(t, map[string]any{"vlan_type": test.vlanType, "secondary_id_list": test.secondaryIDs})
			if test.unknown {
				model.SecondaryIdList = types.ListUnknown(types.Int64Type)
			}
			if diagnostics := validateVlan(ctx, &model); diagnostics.HasError() == test.valid {
				t.Errorf("unexpected validation result: %v", diagnostics)
			}
		})
	}
	for _, test := range []struct {
		family, address string
		mask            int
		valid           bool
	}{
		{"IPv4", "192.0.2.1", 24, true},
		{"IPv6", "2001:db8::1", 64, true},
		{"IPv4", "2001:db8::1", 24, false},
		{"IPv6", "192.0.2.1", 64, false},
		{"IPv4", "192.0.2.1", 64, false},
		{"IPv4", "not-an-address", 24, false},
	} {
		model := vlanTestModel(t, map[string]any{"address_list": []any{map[string]any{"address": map[string]any{"ip_address_type": test.family, "address": test.address, "mask_length": test.mask}}}})
		if diagnostics := validateVlan(ctx, &model); diagnostics.HasError() == test.valid {
			t.Errorf("address %s/%d (%s): %v", test.address, test.mask, test.family, diagnostics)
		}
	}
	for _, id := range []string{"100", "0", "4095", "not-a-vlan"} {
		schema := vlanTestSchema()
		response := resource.ImportStateResponse{State: tfsdk.State{Schema: schema, Raw: tftypes.NewValue(schema.Type().TerraformType(ctx), nil)}}
		(&vlanResource{}).ImportState(ctx, resource.ImportStateRequest{ID: id}, &response)
		if response.Diagnostics.HasError() != (id != "100") {
			t.Errorf("import %s: %v", id, response.Diagnostics)
		}
	}
}

func TestVlanISIDNameSchemaValidation(t *testing.T) {
	ctx := context.Background()
	attribute, ok := vlanTestSchema().Attributes["isid_name"].(resourceschema.StringAttribute)
	if !ok {
		t.Fatal("isid_name must be a string")
	}
	for _, test := range []struct {
		name      string
		value     types.String
		wantError bool
	}{
		{name: "empty", value: types.StringValue("")},
		{name: "ASCII", value: types.StringValue("ISID-123_test.example !")},
		{name: "maximum ASCII name", value: types.StringValue(strings.Repeat("a", 64))},
		{name: "ASCII boundaries", value: types.StringValue("\x00\x7f")},
		{name: "reported accented name", value: types.StringValue("ISID-\u00f1"), wantError: true},
		{name: "non ASCII boundary", value: types.StringValue("\u0080"), wantError: true},
		{name: "non Latin", value: types.StringValue("\u4e2d"), wantError: true},
		{name: "null", value: types.StringNull()},
		{name: "unknown", value: types.StringUnknown()},
	} {
		t.Run(test.name, func(t *testing.T) {
			var diagnostics diag.Diagnostics
			for _, check := range attribute.Validators {
				var response validator.StringResponse
				check.ValidateString(ctx, validator.StringRequest{Path: path.Root("isid_name"), ConfigValue: test.value}, &response)
				diagnostics.Append(response.Diagnostics...)
			}
			if diagnostics.HasError() != test.wantError {
				t.Fatalf("unexpected isid_name schema diagnostics: %v", diagnostics)
			}
		})
	}
}

func TestVlanISIDConfigValidation(t *testing.T) {
	ctx := context.Background()
	resourceSchema := vlanTestSchema()
	for _, test := range []struct {
		name      string
		values    map[string]any
		wantError bool
	}{
		{name: "omitted", values: map[string]any{}},
		{name: "minimum", values: map[string]any{"isid": 1, "isid_name": ""}},
		{name: "maximum configurable", values: map[string]any{"isid": 15999999, "isid_name": "service"}},
		{name: "zero", values: map[string]any{"isid": 0}, wantError: true},
		{name: "delete sentinel", values: map[string]any{"isid": -1}},
		{name: "negative", values: map[string]any{"isid": -2}, wantError: true},
		{name: "first reserved", values: map[string]any{"isid": 16000000}, wantError: true},
		{name: "maximum reserved", values: map[string]any{"isid": 16777215}, wantError: true},
		{name: "outside API range", values: map[string]any{"isid": 16777216}, wantError: true},
		{name: "maximum name", values: map[string]any{"isid_name": strings.Repeat("a", 64)}},
		{name: "long name", values: map[string]any{"isid_name": strings.Repeat("a", 65)}, wantError: true},
		{name: "unicode characters", values: map[string]any{"isid_name": strings.Repeat("\u00e9", 64)}},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := resource.ValidateConfigRequest{Config: tfsdk.Config{Schema: resourceSchema, Raw: vlanTestRaw(t, resourceSchema.Type(), test.values)}}
			var response resource.ValidateConfigResponse
			(&vlanResource{}).ValidateConfig(ctx, request, &response)
			if response.Diagnostics.HasError() != test.wantError {
				t.Fatalf("unexpected validation diagnostics: %v", response.Diagnostics)
			}
		})
	}
}

func TestVlanISIDModifyPlan(t *testing.T) {
	ctx := context.Background()
	resourceSchema := vlanTestSchema()
	for _, test := range []struct {
		name      string
		config    map[string]any
		state     map[string]any
		unknown   string
		wantError bool
	}{
		{name: "omitted on create", config: map[string]any{}},
		{name: "pair on create", config: map[string]any{"isid": 200, "isid_name": "service"}},
		{name: "empty name on create", config: map[string]any{"isid": 200, "isid_name": ""}},
		{name: "missing name on create", config: map[string]any{"isid": 200}, wantError: true},
		{name: "unbound on create", config: map[string]any{"isid": -1}},
		{name: "remove binding without name", config: map[string]any{"isid": -1}, state: map[string]any{"isid": 100, "isid_name": "prior"}},
		{name: "unbound from state", config: map[string]any{}, state: map[string]any{"isid": -1}},
		{name: "missing id on create", config: map[string]any{"isid_name": "service"}, wantError: true},
		{name: "name from state", config: map[string]any{"isid": 200}, state: map[string]any{"isid": 100, "isid_name": "prior"}},
		{name: "id from state", config: map[string]any{"isid_name": "renamed"}, state: map[string]any{"isid": 100, "isid_name": "prior"}},
		{name: "both from state", config: map[string]any{}, state: map[string]any{"isid": 100, "isid_name": "prior"}},
		{name: "missing name in state", config: map[string]any{"isid": 200}, state: map[string]any{}, wantError: true},
		{name: "unknown id defers pair", config: map[string]any{}, unknown: "isid"},
		{name: "unknown name defers pair", config: map[string]any{"isid": 200}, unknown: "isid_name"},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.config["id"] = 100
			raw := vlanTestRaw(t, resourceSchema.Type(), test.config)
			if test.unknown != "" {
				var values map[string]tftypes.Value
				if err := raw.As(&values); err != nil {
					t.Fatal(err)
				}
				values[test.unknown] = tftypes.NewValue(resourceSchema.Attributes[test.unknown].GetType().TerraformType(ctx), tftypes.UnknownValue)
				raw = tftypes.NewValue(raw.Type(), values)
			}
			stored := tftypes.NewValue(raw.Type(), nil)
			if test.state != nil {
				test.state["id"] = 100
				stored = vlanTestRaw(t, resourceSchema.Type(), test.state)
			}
			request := resource.ModifyPlanRequest{
				Config: tfsdk.Config{Schema: resourceSchema, Raw: raw},
				Plan:   tfsdk.Plan{Schema: resourceSchema, Raw: raw},
				State:  tfsdk.State{Schema: resourceSchema, Raw: stored},
			}
			response := resource.ModifyPlanResponse{Plan: request.Plan}
			(&vlanResource{}).ModifyPlan(ctx, request, &response)
			if response.Diagnostics.HasError() != test.wantError {
				t.Fatalf("unexpected plan diagnostics: %v", response.Diagnostics)
			}
		})
	}
}

func TestVlanISIDDuplicatePlanning(t *testing.T) {
	for _, test := range []struct {
		name      string
		response  string
		status    int
		replace   bool
		wantError bool
	}{
		{name: "available", response: `{"cvlan":[],"suni":[],"tuni":[]}`, status: 200},
		{name: "own binding", response: `{"cvlan":[{"isid":200,"platformVlanId":100,"name":"service"}]}`, status: 200},
		{name: "own binding during VLAN replacement", response: `{"cvlan":[{"isid":200,"platformVlanId":99,"name":"service"}]}`, status: 200, replace: true},
		{name: "other VLAN", response: `{"cvlan":[{"isid":200,"platformVlanId":101}]}`, status: 200, wantError: true},
		{name: "SUNI", response: `{"cvlan":[],"suni":[{"isid":200}]}`, status: 200, wantError: true},
		{name: "TUNI", response: `{"cvlan":[],"tuni":[{"isid":200}]}`, status: 200, wantError: true},
		{name: "lookup failure", status: 403, wantError: true},
		{name: "missing array", response: `{}`, status: 200, wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				calls++
				if request.Method != http.MethodGet || request.URL.Path != vlanISIDBasePath {
					t.Errorf("unexpected request: %s %s", request.Method, request.URL.Path)
				}
				writer.WriteHeader(test.status)
				_, _ = writer.Write([]byte(test.response))
			}))
			defer server.Close()
			ctx := context.Background()
			resourceSchema := vlanTestSchema()
			raw := vlanTestRaw(t, resourceSchema.Type(), map[string]any{"id": 100, "isid": 200, "isid_name": "service"})
			request := resource.ModifyPlanRequest{
				Config: tfsdk.Config{Schema: resourceSchema, Raw: raw},
				Plan:   tfsdk.Plan{Schema: resourceSchema, Raw: raw},
				State:  tfsdk.State{Schema: resourceSchema, Raw: tftypes.NewValue(raw.Type(), nil)},
			}
			if test.replace {
				request.State.Raw = vlanTestRaw(t, resourceSchema.Type(), map[string]any{"id": 99, "isid": 200, "isid_name": "service"})
			}
			response := resource.ModifyPlanResponse{Plan: request.Plan}
			instance := &vlanResource{client: client.New(server.URL, "", "", false)}
			instance.ModifyPlan(ctx, request, &response)
			if response.Diagnostics.HasError() != test.wantError || calls != 1 {
				t.Fatalf("unexpected duplicate check: %v, calls=%d", response.Diagnostics, calls)
			}
		})
	}
}

func TestDeleteVlanISIDConfigMode(t *testing.T) {
	for _, test := range []struct {
		name, body, noBinding string
		status, deleteStatus  int
		wantError, wantDelete bool
	}{
		{name: "enabled", body: `{"spbmConfigMode":true}`, wantDelete: true},
		{name: "disabled", body: `{"spbmConfigMode":false}`},
		{name: "missing flag", body: `{}`, wantError: true},
		{name: "null flag", body: `{"spbmConfigMode":null}`, wantError: true},
		{name: "invalid flag", body: `{"spbmConfigMode":"false"}`, wantError: true},
		{name: "malformed JSON", body: `{`, wantError: true},
		{name: "mode read forbidden", status: http.StatusForbidden, wantError: true},
		{name: "mode endpoint missing", status: http.StatusNotFound, wantError: true},
		{name: "binding delete forbidden", body: `{"spbmConfigMode":true}`, deleteStatus: http.StatusForbidden, wantError: true, wantDelete: true},
		{name: "binding already absent", body: `{"spbmConfigMode":true}`, deleteStatus: http.StatusNotFound, wantDelete: true},
		{name: "null I-SID", noBinding: "null"},
		{name: "unknown I-SID", noBinding: "unknown"},
		{name: "unbound I-SID", noBinding: "unbound"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var requests []string
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				requests = append(requests, request.Method+" "+request.URL.Path)
				switch {
				case request.Method == http.MethodGet && request.URL.Path == "/v0/configuration/spbm":
					if test.status != 0 {
						response.WriteHeader(test.status)
					}
					fmt.Fprint(response, test.body)
				case request.Method == http.MethodDelete && request.URL.Path == vlanISIDBasePath+"/100/cvlan/100":
					status := test.deleteStatus
					if status == 0 {
						status = http.StatusNoContent
					}
					response.WriteHeader(status)
				default:
					t.Errorf("unexpected request: %s %s", request.Method, request.URL)
					response.WriteHeader(http.StatusBadRequest)
				}
			}))
			defer server.Close()
			instance := &vlanResource{client: client.New(server.URL, "", "", false)}
			model := vlanTestModel(t, map[string]any{"id": 100, "isid": 100})
			switch test.noBinding {
			case "null":
				model.Isid = types.Int64Null()
			case "unknown":
				model.Isid = types.Int64Unknown()
			case "unbound":
				model.Isid = types.Int64Value(-1)
			}
			err := instance.deleteVlanISID(context.Background(), &model)
			if (err != nil) != test.wantError {
				t.Fatalf("error = %v, want error = %t", err, test.wantError)
			}
			if err != nil && client.NotFound(err) {
				t.Fatal("mode lookup failures must not look like a missing resource")
			}
			var wantRequests []string
			if test.noBinding == "" {
				wantRequests = append(wantRequests, "GET /v0/configuration/spbm")
			}
			if test.wantDelete {
				wantRequests = append(wantRequests, "DELETE "+vlanISIDBasePath+"/100/cvlan/100")
			}
			if !reflect.DeepEqual(requests, wantRequests) {
				t.Fatalf("requests = %v, want %v", requests, wantRequests)
			}
		})
	}
}

func TestVlanISIDLifecycle(t *testing.T) {
	for _, test := range []struct {
		name             string
		operation        string
		priorISID        int64
		omitStateBinding bool
		autoISID         bool
		plannedISID      int64
		plannedName      string
		failMethod       string
		failRead         bool
		wantError        bool
		wantStateISID    int64
		wantRequests     []string
	}{
		{name: "create", operation: "create", plannedISID: 200, plannedName: "service", wantStateISID: 200, wantRequests: []string{
			"GET /v0/configuration/vlan/100", "GET " + vlanISIDBasePath,
			"POST /v0/configuration/vrf/GlobalRouter/vlan", "POST " + vlanISIDBasePath,
			"GET /v0/configuration/vlan/100", "GET " + vlanISIDBasePath,
		}},
		{name: "binding create failure retains VLAN", operation: "create", plannedISID: 200, plannedName: "service", failMethod: "POST", wantError: true, wantStateISID: -1, wantRequests: []string{
			"GET /v0/configuration/vlan/100", "GET " + vlanISIDBasePath,
			"POST /v0/configuration/vrf/GlobalRouter/vlan", "POST " + vlanISIDBasePath,
			"GET /v0/configuration/vlan/100", "GET " + vlanISIDBasePath,
		}},
		{name: "read failure retains created binding", operation: "create", plannedISID: 200, plannedName: "service", failRead: true, wantError: true, wantStateISID: 200, wantRequests: []string{
			"GET /v0/configuration/vlan/100", "GET " + vlanISIDBasePath,
			"POST /v0/configuration/vrf/GlobalRouter/vlan", "POST " + vlanISIDBasePath,
			"GET /v0/configuration/vlan/100",
		}},
		{name: "rename", operation: "update", priorISID: 100, plannedISID: 100, plannedName: "renamed", wantStateISID: 100, wantRequests: []string{
			"PATCH " + vlanISIDBasePath + "/100", "GET /v0/configuration/vlan/100", "GET " + vlanISIDBasePath,
		}},
		{name: "change id", operation: "update", priorISID: 100, plannedISID: 200, plannedName: "service", wantStateISID: 200, wantRequests: []string{
			"GET " + vlanISIDBasePath, "GET /v0/configuration/spbm", "DELETE " + vlanISIDBasePath + "/100/cvlan/100", "POST " + vlanISIDBasePath,
			"GET /v0/configuration/vlan/100", "GET " + vlanISIDBasePath,
		}},
		{name: "add binding", operation: "update", plannedISID: 200, plannedName: "service", wantStateISID: 200, wantRequests: []string{
			"GET " + vlanISIDBasePath, "POST " + vlanISIDBasePath,
			"GET /v0/configuration/vlan/100", "GET " + vlanISIDBasePath,
		}},
		{name: "remove binding", operation: "update", priorISID: 100, plannedISID: -1, wantStateISID: -1, wantRequests: []string{
			"GET /v0/configuration/spbm", "DELETE " + vlanISIDBasePath + "/100/cvlan/100", "GET /v0/configuration/vlan/100", "GET " + vlanISIDBasePath,
		}},
		{name: "remove binding failure", operation: "update", priorISID: 100, plannedISID: -1, failMethod: "DELETE", wantError: true, wantStateISID: 100, wantRequests: []string{
			"GET /v0/configuration/spbm", "DELETE " + vlanISIDBasePath + "/100/cvlan/100", "GET /v0/configuration/vlan/100", "GET " + vlanISIDBasePath,
		}},
		{name: "create unbound", operation: "create", plannedISID: -1, wantStateISID: -1, wantRequests: []string{
			"GET /v0/configuration/vlan/100", "POST /v0/configuration/vrf/GlobalRouter/vlan",
			"GET /v0/configuration/vlan/100", "GET " + vlanISIDBasePath,
		}},
		{name: "already unbound", operation: "update", priorISID: -1, plannedISID: -1, wantStateISID: -1, wantRequests: []string{
			"GET /v0/configuration/vlan/100", "GET " + vlanISIDBasePath,
		}},
		{name: "add binding from unbound state", operation: "update", priorISID: -1, plannedISID: 200, plannedName: "service", wantStateISID: 200, wantRequests: []string{
			"GET " + vlanISIDBasePath, "POST " + vlanISIDBasePath,
			"GET /v0/configuration/vlan/100", "GET " + vlanISIDBasePath,
		}},
		{name: "destroy unbound", operation: "delete", priorISID: -1, wantRequests: []string{
			"GET /v0/configuration/vlan/100", "GET " + vlanISIDBasePath, "DELETE /v0/configuration/vrf/GlobalRouter/vlan/100",
		}},
		{name: "rebind create failure refreshes cleared binding", operation: "update", priorISID: 100, plannedISID: 200, plannedName: "service", failMethod: "POST", wantError: true, wantStateISID: -1, wantRequests: []string{
			"GET " + vlanISIDBasePath, "GET /v0/configuration/spbm", "DELETE " + vlanISIDBasePath + "/100/cvlan/100", "POST " + vlanISIDBasePath,
			"GET /v0/configuration/vlan/100", "GET " + vlanISIDBasePath,
		}},
		{name: "rebind delete failure stops creation", operation: "update", priorISID: 100, plannedISID: 200, plannedName: "service", failMethod: "DELETE", wantError: true, wantStateISID: 100, wantRequests: []string{
			"GET " + vlanISIDBasePath, "GET /v0/configuration/spbm", "DELETE " + vlanISIDBasePath + "/100/cvlan/100",
			"GET /v0/configuration/vlan/100", "GET " + vlanISIDBasePath,
		}},
		{name: "destroy", operation: "delete", priorISID: 100, wantRequests: []string{
			"GET /v0/configuration/vlan/100", "GET " + vlanISIDBasePath,
			"GET /v0/configuration/spbm", "DELETE " + vlanISIDBasePath + "/100/cvlan/100", "DELETE /v0/configuration/vrf/GlobalRouter/vlan/100",
		}},
		{name: "destroy with automatic I-SID management", operation: "delete", priorISID: 100, autoISID: true, wantRequests: []string{
			"GET /v0/configuration/vlan/100", "GET " + vlanISIDBasePath,
			"GET /v0/configuration/spbm", "DELETE /v0/configuration/vrf/GlobalRouter/vlan/100",
		}},
		{name: "destroy externally added binding", operation: "delete", priorISID: 100, omitStateBinding: true, wantRequests: []string{
			"GET /v0/configuration/vlan/100", "GET " + vlanISIDBasePath,
			"GET /v0/configuration/spbm", "DELETE " + vlanISIDBasePath + "/100/cvlan/100", "DELETE /v0/configuration/vrf/GlobalRouter/vlan/100",
		}},
		{name: "binding delete failure protects VLAN", operation: "delete", priorISID: 100, failMethod: "DELETE", wantError: true, wantRequests: []string{
			"GET /v0/configuration/vlan/100", "GET " + vlanISIDBasePath, "GET /v0/configuration/spbm", "DELETE " + vlanISIDBasePath + "/100/cvlan/100",
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			resourceSchema := vlanTestSchema()
			vlanExists := test.operation != "create"
			var binding *vlanISIDBinding
			if test.priorISID > 0 {
				binding = &vlanISIDBinding{Isid: test.priorISID, Name: "prior", PlatformVlanId: 100}
			}
			var requests []string
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				requests = append(requests, request.Method+" "+request.URL.Path)
				if request.Method == http.MethodGet {
					if request.URL.Path == "/v0/configuration/spbm" {
						if err := json.NewEncoder(writer).Encode(map[string]any{"spbmConfigMode": !test.autoISID}); err != nil {
							t.Error(err)
						}
						return
					}
					if request.URL.Path == vlanISIDBasePath {
						bindings := vlanISIDBindings{Cvlan: []vlanISIDBinding{}}
						if binding != nil {
							bindings.Cvlan = append(bindings.Cvlan, *binding)
						}
						if err := json.NewEncoder(writer).Encode(bindings); err != nil {
							t.Error(err)
						}
						return
					}
					if !vlanExists {
						writer.WriteHeader(http.StatusNotFound)
						return
					}
					if test.failRead {
						writer.WriteHeader(http.StatusForbidden)
						return
					}
					_, _ = writer.Write([]byte(`{"id":100,"name":"users","vrName":"GlobalRouter"}`))
					return
				}
				isISIDRequest := strings.HasPrefix(request.URL.Path, vlanISIDBasePath)
				if isISIDRequest && request.Method == test.failMethod {
					writer.WriteHeader(http.StatusForbidden)
					return
				}
				var body map[string]any
				if request.Method == http.MethodPost || request.Method == http.MethodPatch {
					if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
						t.Error(err)
					}
				}
				if !isISIDRequest {
					if _, present := body["isid"]; present {
						t.Error("I-SID was included in the VLAN request")
					}
					switch request.Method {
					case http.MethodPost:
						vlanExists = true
					case http.MethodDelete:
						if binding != nil && !test.autoISID {
							t.Error("VLAN deleted before I-SID binding")
						}
						if test.autoISID {
							binding = nil
						}
						vlanExists = false
					}
				} else {
					switch request.Method {
					case http.MethodPost:
						wantBody := map[string]any{"isidType": "CVLAN", "isid": float64(test.plannedISID), "name": test.plannedName, "platformVlanId": float64(100)}
						if !vlanExists || binding != nil || !reflect.DeepEqual(body, wantBody) {
							t.Errorf("invalid binding create: VLAN exists=%t, binding=%v, body=%v", vlanExists, binding, body)
						}
						binding = &vlanISIDBinding{Isid: test.plannedISID, Name: test.plannedName, PlatformVlanId: 100}
					case http.MethodPatch:
						if !reflect.DeepEqual(body, map[string]any{"name": test.plannedName}) || binding == nil {
							t.Errorf("invalid I-SID rename: %v", body)
							return
						}
						binding.Name = test.plannedName
					case http.MethodDelete:
						binding = nil
					}
				}
				writer.WriteHeader(http.StatusNoContent)
			}))
			defer server.Close()
			instance := &vlanResource{client: client.New(server.URL, "", "", false)}
			priorValues := map[string]any{"id": 100, "name": "users", "vr_name": "GlobalRouter"}
			if test.priorISID != 0 && !test.omitStateBinding {
				priorValues["isid"], priorValues["isid_name"] = test.priorISID, "prior"
			}
			plannedValues := map[string]any{"id": 100, "name": "users", "vr_name": "GlobalRouter", "isid": test.plannedISID, "isid_name": test.plannedName}
			if test.plannedISID == -1 {
				delete(plannedValues, "isid_name")
			}
			prior := tfsdk.State{Schema: resourceSchema, Raw: vlanTestRaw(t, resourceSchema.Type(), priorValues)}
			rawPlan := vlanTestRaw(t, resourceSchema.Type(), plannedValues)
			config := tfsdk.Config{Schema: resourceSchema, Raw: rawPlan}
			plan := tfsdk.Plan{Schema: resourceSchema, Raw: rawPlan}
			var diagnostics diag.Diagnostics
			var resulting tfsdk.State
			switch test.operation {
			case "create":
				response := resource.CreateResponse{State: tfsdk.State{Schema: resourceSchema, Raw: tftypes.NewValue(rawPlan.Type(), nil)}}
				instance.Create(ctx, resource.CreateRequest{Config: config, Plan: plan}, &response)
				diagnostics, resulting = response.Diagnostics, response.State
			case "update":
				response := resource.UpdateResponse{State: prior}
				instance.Update(ctx, resource.UpdateRequest{Config: config, Plan: plan, State: prior}, &response)
				diagnostics, resulting = response.Diagnostics, response.State
			case "delete":
				var response resource.DeleteResponse
				instance.Delete(ctx, resource.DeleteRequest{State: prior}, &response)
				diagnostics = response.Diagnostics
			}
			if diagnostics.HasError() != test.wantError {
				t.Fatalf("unexpected diagnostics: %v", diagnostics)
			}
			if !reflect.DeepEqual(requests, test.wantRequests) {
				t.Fatalf("requests: %v, want %v", requests, test.wantRequests)
			}
			if test.operation != "delete" {
				var actual vlanResourceModel
				if conversion := resulting.Get(ctx, &actual); conversion.HasError() {
					t.Fatal(conversion)
				}
				if actual.Id.ValueInt64() != 100 || actual.Isid.ValueInt64() != test.wantStateISID || (test.wantStateISID == 0 && !actual.Isid.IsNull()) {
					t.Fatalf("incorrect recovery state: %+v", actual)
				}
				if !diagnostics.HasError() && actual.IsidName.ValueString() != test.plannedName {
					t.Fatalf("incorrect I-SID name: %s", actual.IsidName)
				}
			}
		})
	}
}

func TestVlanISIDReadExternalBinding(t *testing.T) {
	for _, test := range []struct {
		name      string
		response  string
		status    int
		wantISID  int64
		wantError bool
	}{
		{name: "external binding", response: `{"cvlan":[{"isid":200,"name":"external","platformVlanId":100},{"isid":300,"name":"other","platformVlanId":101}],"suni":[],"tuni":[]}`, status: 200, wantISID: 200},
		{name: "ignore non CVLAN", response: `{"cvlan":[],"suni":[{"isid":200,"platformVlanId":100}],"tuni":[]}`, status: 200, wantISID: -1},
		{name: "clear stale binding", response: `{"cvlan":[]}`, status: 200, wantISID: -1},
		{name: "I-SID endpoint missing retains VLAN", status: 404, wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				if request.URL.Path == vlanISIDBasePath {
					writer.WriteHeader(test.status)
					_, _ = writer.Write([]byte(test.response))
					return
				}
				_, _ = writer.Write([]byte(`{"id":100,"vrName":"GlobalRouter"}`))
			}))
			defer server.Close()
			ctx := context.Background()
			resourceSchema := vlanTestSchema()
			values := map[string]any{"id": 100}
			if test.name == "clear stale binding" {
				values["isid"], values["isid_name"] = 999, "stale"
			}
			state := tfsdk.State{Schema: resourceSchema, Raw: vlanTestRaw(t, resourceSchema.Type(), values)}
			response := resource.ReadResponse{State: state}
			instance := &vlanResource{client: client.New(server.URL, "", "", false)}
			instance.Read(ctx, resource.ReadRequest{State: state}, &response)
			if response.Diagnostics.HasError() != test.wantError || response.State.Raw.IsNull() {
				t.Fatalf("unexpected read result: %v", response.Diagnostics)
			}
			if test.wantError {
				return
			}
			var actual vlanResourceModel
			if diagnostics := response.State.Get(ctx, &actual); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			if actual.Isid.IsNull() || actual.Isid.ValueInt64() != test.wantISID || (test.wantISID == -1 && !actual.IsidName.IsNull()) {
				t.Fatalf("unexpected binding: %s %s", actual.Isid, actual.IsidName)
			}
		})
	}
}

func TestVlanLacpPortForm(t *testing.T) {
	port := func(name string) any { return map[string]any{"interfaceType": "PORT", "interfaceName": name} }
	lag := func(name string) any { return map[string]any{"interfaceType": "LAG", "interfaceName": name} }
	// LAG 13 and 14 are LACP LAGs, every other LAG is STATIC or missing.
	lags := map[string][]string{"13": {"1:13", "1:14"}, "14": {"1:15"}}
	for _, test := range []struct {
		name               string
		previous, reported []any
		want               []any
		wantLookups        []string
	}{
		{name: "same ports", previous: []any{port("1:13")}, reported: []any{port("1:13")}, want: []any{port("1:13")}},
		{name: "LACP up", previous: []any{port("1:13")}, reported: []any{lag("13")}, want: []any{port("1:13")}, wantLookups: []string{"13"}},
		{name: "previous order", previous: []any{port("1:14"), port("1:1"), port("1:13")}, reported: []any{port("1:1"), lag("13")}, want: []any{port("1:1"), port("1:14"), port("1:13")}, wantLookups: []string{"13"}},
		{name: "two LAGs", previous: []any{port("1:15"), port("1:13")}, reported: []any{lag("13"), lag("14")}, want: []any{port("1:13"), port("1:15")}, wantLookups: []string{"13", "14"}},
		{name: "LAG in previous stays", previous: []any{lag("13"), port("1:2")}, reported: []any{lag("13")}, want: []any{lag("13")}},
		{name: "no previous port missing", previous: []any{port("1:1")}, reported: []any{port("1:1"), lag("13")}, want: []any{port("1:1"), lag("13")}},
		{name: "no LAG reported", previous: []any{port("1:13")}, reported: []any{}, want: []any{}},
		{name: "empty previous", previous: []any{}, reported: []any{lag("13")}, want: []any{lag("13")}},
		{name: "static LAG", previous: []any{port("1:20")}, reported: []any{lag("20")}, want: []any{lag("20")}, wantLookups: []string{"20"}},
		{name: "member not in previous is not invented", previous: []any{port("1:13")}, reported: []any{lag("13")}, want: []any{port("1:13")}, wantLookups: []string{"13"}},
		{name: "port of no LAG stays missing", previous: []any{port("1:13"), port("1:2")}, reported: []any{lag("13")}, want: []any{port("1:13")}, wantLookups: []string{"13"}},
		{name: "LAG without a previous member stays", previous: []any{port("1:2")}, reported: []any{lag("13")}, want: []any{lag("13")}, wantLookups: []string{"13"}},
		{name: "extra port stays", previous: []any{port("1:13")}, reported: []any{lag("13"), port("1:20")}, want: []any{port("1:13"), port("1:20")}, wantLookups: []string{"13"}},
		{name: "no lookup once every port is found", previous: []any{port("1:13")}, reported: []any{lag("13"), lag("14")}, want: []any{port("1:13"), lag("14")}, wantLookups: []string{"13"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var lookups []string
			got, err := vlanLacpPortForm(test.previous, test.reported, func(id string) ([]string, error) {
				lookups = append(lookups, id)
				return lags[id], nil
			})
			if err != nil || !reflect.DeepEqual(got, test.want) || !reflect.DeepEqual(lookups, test.wantLookups) {
				t.Fatalf("got %v with lookups %v, want %v with lookups %v; error = %v", got, lookups, test.want, test.wantLookups, err)
			}
		})
	}
	if _, err := vlanLacpPortForm([]any{port("1:13")}, []any{lag("13")}, func(string) ([]string, error) { return nil, fmt.Errorf("lookup failed") }); err == nil {
		t.Fatal("a failed LAG lookup must be returned")
	}
}

// vlanLacpTestServer is a device with VLAN 100 and its interface lists, LACP
// LAG 13 (1:13, 1:14), VLACP LAG 14 (1:15) and STATIC LAG 20 (1:20). LAG 50
// cannot be read. It records the requests and answers membership operations.
func vlanLacpTestServer(t *testing.T, vlan map[string]any, requests *[]string) *httptest.Server {
	t.Helper()
	lags := map[string]string{
		"13": `{"mode":"LACP","memberPorts":["1:13","1:14"]}`,
		"14": `{"mode":"VLACP","memberPorts":["1:15"]}`,
		"20": `{"mode":"STATIC","memberPorts":["1:20"]}`,
	}
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		*requests = append(*requests, request.Method+" "+request.URL.Path)
		lagID, isLag := strings.CutPrefix(request.URL.Path, "/v0/configuration/lag/")
		switch {
		case request.URL.Path == vlanISIDBasePath:
			_, _ = response.Write([]byte(`{"cvlan":[]}`))
		case isLag && lagID == "50":
			response.WriteHeader(http.StatusInternalServerError)
		case isLag && lags[lagID] == "":
			response.WriteHeader(http.StatusNotFound)
		case isLag:
			_, _ = response.Write([]byte(lags[lagID]))
		case request.Method == http.MethodPost:
			var payload []any
			if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
				t.Error(err)
			}
			*requests = append(*requests, fmt.Sprint(payload))
			results := make([]map[string]any, len(payload))
			for index := range results {
				results[index] = map[string]any{"statusCode": http.StatusOK}
			}
			response.WriteHeader(http.StatusMultiStatus)
			if err := json.NewEncoder(response).Encode(results); err != nil {
				t.Error(err)
			}
		default:
			device := map[string]any{"id": 100, "vrName": "GlobalRouter"}
			for name, value := range vlan {
				device[name] = value
			}
			if err := json.NewEncoder(response).Encode(device); err != nil {
				t.Error(err)
			}
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestVlanReadLacpLagMembers(t *testing.T) {
	entry := func(kind, name string) any { return map[string]any{"interface_type": kind, "interface_name": name} }
	reported := func(kind, name string) any { return map[string]any{"interfaceType": kind, "interfaceName": name} }
	const vlanGet, isidGet, lagGet = "GET /v0/configuration/vlan/100", "GET " + vlanISIDBasePath, "GET /v0/configuration/lag/"
	for _, test := range []struct {
		name                       string
		prior                      map[string]any
		tagged, untagged           []any
		wantTagged, wantUntagged   []any
		wantRequests               []string
		wantError, anyRequestOrder bool
	}{
		{
			name:     "ports without LAG make no extra request",
			prior:    map[string]any{"tagged_interfaces": []any{entry("PORT", "1:1")}, "untagged_interfaces": []any{entry("PORT", "1:2")}},
			tagged:   []any{reported("PORT", "1:1")},
			untagged: []any{reported("PORT", "1:2")}, wantTagged: []any{reported("PORT", "1:1")}, wantUntagged: []any{reported("PORT", "1:2")},
			wantRequests: []string{vlanGet, isidGet},
		},
		{
			name:     "LAG of the prior value makes no extra request",
			prior:    map[string]any{"tagged_interfaces": []any{entry("LAG", "13")}, "untagged_interfaces": []any{entry("LAG", "20")}},
			tagged:   []any{reported("LAG", "13")},
			untagged: []any{reported("LAG", "20")}, wantTagged: []any{reported("LAG", "13")}, wantUntagged: []any{reported("LAG", "20")},
			wantRequests: []string{vlanGet, isidGet},
		},
		{
			name:     "no prior value makes no extra request",
			prior:    map[string]any{},
			tagged:   []any{reported("LAG", "13")},
			untagged: []any{reported("LAG", "14")}, wantTagged: []any{reported("LAG", "13")}, wantUntagged: []any{reported("LAG", "14")},
			wantRequests: []string{vlanGet, isidGet},
		},
		{
			name:     "new LAG without a missing port makes no extra request",
			prior:    map[string]any{"tagged_interfaces": []any{entry("PORT", "1:1")}, "untagged_interfaces": []any{}},
			tagged:   []any{reported("PORT", "1:1"), reported("LAG", "13")},
			untagged: []any{reported("LAG", "14")}, wantTagged: []any{reported("PORT", "1:1"), reported("LAG", "13")}, wantUntagged: []any{reported("LAG", "14")},
			wantRequests: []string{vlanGet, isidGet},
		},
		{
			name:       "LACP and VLACP up in both lists",
			prior:      map[string]any{"tagged_interfaces": []any{entry("PORT", "1:14"), entry("PORT", "1:1"), entry("PORT", "1:13")}, "untagged_interfaces": []any{entry("PORT", "1:15")}},
			tagged:     []any{reported("PORT", "1:1"), reported("LAG", "13")},
			untagged:   []any{reported("LAG", "14")},
			wantTagged: []any{reported("PORT", "1:14"), reported("PORT", "1:1"), reported("PORT", "1:13")}, wantUntagged: []any{reported("PORT", "1:15")},
			wantRequests: []string{vlanGet, lagGet + "13", lagGet + "14", isidGet}, anyRequestOrder: true,
		},
		{
			name:       "one LAG in both lists is read once",
			prior:      map[string]any{"tagged_interfaces": []any{entry("PORT", "1:13")}, "untagged_interfaces": []any{entry("PORT", "1:14")}},
			tagged:     []any{reported("LAG", "13")},
			untagged:   []any{reported("LAG", "13")},
			wantTagged: []any{reported("PORT", "1:13")}, wantUntagged: []any{reported("PORT", "1:14")},
			wantRequests: []string{vlanGet, lagGet + "13", isidGet},
		},
		{
			name:       "static and missing LAGs are not replaced",
			prior:      map[string]any{"tagged_interfaces": []any{entry("PORT", "1:20")}, "untagged_interfaces": []any{entry("PORT", "1:30")}},
			tagged:     []any{reported("LAG", "20")},
			untagged:   []any{reported("LAG", "30")},
			wantTagged: []any{reported("LAG", "20")}, wantUntagged: []any{reported("LAG", "30")},
			wantRequests: []string{vlanGet, lagGet + "20", lagGet + "30", isidGet}, anyRequestOrder: true,
		},
		{
			name:       "differences stay visible",
			prior:      map[string]any{"tagged_interfaces": []any{entry("PORT", "1:13"), entry("PORT", "1:2")}, "untagged_interfaces": []any{entry("PORT", "1:15")}},
			tagged:     []any{reported("LAG", "13")},
			untagged:   []any{reported("LAG", "14"), reported("PORT", "1:3")},
			wantTagged: []any{reported("PORT", "1:13")}, wantUntagged: []any{reported("PORT", "1:15"), reported("PORT", "1:3")},
			wantRequests: []string{vlanGet, lagGet + "13", lagGet + "14", isidGet}, anyRequestOrder: true,
		},
		{
			name:         "LAG that cannot be read",
			prior:        map[string]any{"tagged_interfaces": []any{entry("PORT", "1:13")}},
			tagged:       []any{reported("LAG", "50")},
			wantRequests: []string{vlanGet, lagGet + "50"}, wantError: true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var requests []string
			vlan := map[string]any{}
			if test.tagged != nil {
				vlan["taggedInterfaces"] = test.tagged
			}
			if test.untagged != nil {
				vlan["untaggedInterfaces"] = test.untagged
			}
			server := vlanLacpTestServer(t, vlan, &requests)
			test.prior["id"] = 100
			model := vlanTestModel(t, test.prior)
			err := (&vlanResource{client: client.New(server.URL, "", "", false)}).read(context.Background(), &model)
			if test.anyRequestOrder { // the two lists are read in no fixed order
				slices.Sort(requests)
				slices.Sort(test.wantRequests)
			}
			if (err != nil) != test.wantError || !reflect.DeepEqual(requests, test.wantRequests) {
				t.Fatalf("requests = %v, want %v; error = %v", requests, test.wantRequests, err)
			}
			if test.wantError {
				return
			}
			for name, list := range map[string]types.List{"tagged": model.TaggedInterfaces, "untagged": model.UntaggedInterfaces} {
				want := test.wantTagged
				if name == "untagged" {
					want = test.wantUntagged
				}
				if got, err := vlanAPIValue(context.Background(), list); err != nil || !reflect.DeepEqual(got, any(want)) {
					t.Errorf("%s interfaces = %v, want %v; error = %v", name, got, want, err)
				}
			}
		})
	}
}

// TestVlanUpdateLacpLagMembers checks that state in the LAG form and a plan
// in the port form are the same membership: nothing is removed or added.
func TestVlanUpdateLacpLagMembers(t *testing.T) {
	entry := func(kind, name string) any { return map[string]any{"interface_type": kind, "interface_name": name} }
	const lagGet, remove, add = "GET /v0/configuration/lag/", "POST /v0/operation/vlan/100/interfaces/:remove", "POST /v0/operation/vlan/100/interfaces/:add"
	payload := func(kind, name, tag string) string {
		return fmt.Sprint([]any{map[string]any{"interfaceType": kind, "interfaceName": name, "tagType": tag}})
	}
	for _, test := range []struct {
		name         string
		state, plan  map[string]any
		wantRequests []string
		wantError    bool
	}{
		{
			name:         "LAG form to port form",
			state:        map[string]any{"untagged_interfaces": []any{entry("LAG", "13")}, "tagged_interfaces": []any{entry("LAG", "14")}},
			plan:         map[string]any{"untagged_interfaces": []any{entry("PORT", "1:14"), entry("PORT", "1:13")}, "tagged_interfaces": []any{entry("PORT", "1:15")}},
			wantRequests: []string{lagGet + "14", lagGet + "13"},
		},
		{
			name:         "LAG form to one of its ports",
			state:        map[string]any{"untagged_interfaces": []any{entry("LAG", "13")}},
			plan:         map[string]any{"untagged_interfaces": []any{entry("PORT", "1:13")}},
			wantRequests: []string{lagGet + "13"},
		},
		{
			name:         "another port is added",
			state:        map[string]any{"untagged_interfaces": []any{entry("LAG", "13")}},
			plan:         map[string]any{"untagged_interfaces": []any{entry("PORT", "1:13"), entry("PORT", "1:2")}},
			wantRequests: []string{lagGet + "13", add, payload("PORT", "1:2", "UNTAG")},
		},
		{
			name:         "LAG replaced by a port that is not its member",
			state:        map[string]any{"untagged_interfaces": []any{entry("LAG", "13")}},
			plan:         map[string]any{"untagged_interfaces": []any{entry("PORT", "1:2")}},
			wantRequests: []string{lagGet + "13", remove, payload("LAG", "13", "UNTAG"), add, payload("PORT", "1:2", "UNTAG")},
		},
		{
			name:         "static LAG replaced by its port",
			state:        map[string]any{"untagged_interfaces": []any{entry("LAG", "20")}},
			plan:         map[string]any{"untagged_interfaces": []any{entry("PORT", "1:20")}},
			wantRequests: []string{lagGet + "20", remove, payload("LAG", "20", "UNTAG"), add, payload("PORT", "1:20", "UNTAG")},
		},
		{
			name:         "LAG removed makes no extra request",
			state:        map[string]any{"untagged_interfaces": []any{entry("LAG", "13"), entry("PORT", "1:2")}},
			plan:         map[string]any{"untagged_interfaces": []any{entry("PORT", "1:2")}},
			wantRequests: []string{remove, payload("LAG", "13", "UNTAG")},
		},
		{
			name:         "LAG that cannot be read stops the update",
			state:        map[string]any{"untagged_interfaces": []any{entry("LAG", "50")}},
			plan:         map[string]any{"untagged_interfaces": []any{entry("PORT", "1:13")}},
			wantRequests: []string{lagGet + "50"}, wantError: true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var requests []string
			server := vlanLacpTestServer(t, nil, &requests)
			test.state["id"], test.plan["id"] = 100, 100
			state, plan := vlanTestModel(t, test.state), vlanTestModel(t, test.plan)
			err := (&vlanResource{client: client.New(server.URL, "", "", false)}).update(context.Background(), &state, &plan, &plan)
			if (err != nil) != test.wantError || !reflect.DeepEqual(requests, test.wantRequests) {
				t.Fatalf("requests = %v, want %v; error = %v", requests, test.wantRequests, err)
			}
		})
	}
}

// TestVlanCreateAdoptsLacpLagMembers checks that an existing VLAN whose
// configured ports the switch reports as their LACP LAG is adopted.
func TestVlanCreateAdoptsLacpLagMembers(t *testing.T) {
	for _, test := range []struct {
		name      string
		ports     []string
		wantError bool
	}{
		{name: "members", ports: []string{"1:14", "1:13"}},
		{name: "another port", ports: []string{"1:13", "1:2"}, wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var requests []string
			server := vlanLacpTestServer(t, map[string]any{"untaggedInterfaces": []any{map[string]any{"interfaceType": "LAG", "interfaceName": "13"}}}, &requests)
			ctx := context.Background()
			schema := vlanTestSchema()
			configured := []any{}
			for _, port := range test.ports {
				configured = append(configured, map[string]any{"interface_type": "PORT", "interface_name": port})
			}
			raw := vlanTestRaw(t, schema.Type(), map[string]any{"id": 100, "untagged_interfaces": configured})
			response := resource.CreateResponse{State: tfsdk.State{Schema: schema, Raw: tftypes.NewValue(schema.Type().TerraformType(ctx), nil)}}
			instance := &vlanResource{client: client.New(server.URL, "", "", false)}
			instance.Create(ctx, resource.CreateRequest{Config: tfsdk.Config{Schema: schema, Raw: raw}, Plan: tfsdk.Plan{Schema: schema, Raw: raw}}, &response)
			if want := []string{"GET /v0/configuration/vlan/100", "GET /v0/configuration/lag/13", "GET " + vlanISIDBasePath}; !reflect.DeepEqual(requests, want) {
				t.Fatalf("requests = %v, want %v", requests, want)
			}
			if response.Diagnostics.HasError() != test.wantError {
				t.Fatalf("diagnostics = %v, want error %t", response.Diagnostics, test.wantError)
			}
			if test.wantError {
				return
			}
			var state vlanResourceModel
			if diagnostics := response.State.Get(ctx, &state); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			if got, want := state.UntaggedInterfaces, vlanTestModel(t, map[string]any{"id": 100, "untagged_interfaces": configured}).UntaggedInterfaces; !got.Equal(want) {
				t.Fatalf("untagged_interfaces = %s, want %s", got, want)
			}
		})
	}
}
