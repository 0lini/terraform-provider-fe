// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package spbm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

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
	genResource "terraform-provider-fe/internal/provider/spbm/generated/resource_spbm_global_settings"
)

func TestSpbmResourceSchema(t *testing.T) {
	ctx := context.Background()
	var schemaResponse resource.SchemaResponse
	NewSpbmGlobalsettingsResource().Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
	resourceSchema := schemaResponse.Schema
	if diagnostics := resourceSchema.ValidateImplementation(ctx); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	if len(resourceSchema.Attributes) != 4 {
		t.Fatal("expected exactly the four SPBM settings, without id or debug attributes")
	}
	for name, attribute := range resourceSchema.Attributes {
		if !attribute.IsOptional() || !attribute.IsComputed() {
			t.Errorf("resource %s must be optional and computed", name)
		}
		switch typed := attribute.(type) {
		case resourceschema.BoolAttribute:
			if typed.Default != nil {
				t.Errorf("resource %s has a default", name)
			}
			if len(typed.PlanModifiers) == 0 {
				t.Errorf("resource %s must have a state-preserving plan modifier", name)
			}
		case resourceschema.StringAttribute:
			if typed.Default != nil {
				t.Errorf("resource %s has a default", name)
			}
			if len(typed.PlanModifiers) == 0 {
				t.Errorf("resource %s must have a state-preserving plan modifier", name)
			}
		default:
			t.Fatalf("unexpected resource attribute %s: %T", name, attribute)
		}
	}
	var resourceMetadata resource.MetadataResponse
	NewSpbmGlobalsettingsResource().Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "fe"}, &resourceMetadata)
	if resourceMetadata.TypeName != "fe_spbm_global_settings" {
		t.Fatalf("incorrect metadata: %s", resourceMetadata.TypeName)
	}
}

func spbmAreaTestState(t *testing.T, instance resource.Resource, values map[string]any) tfsdk.State {
	t.Helper()
	ctx := context.Background()
	var response resource.SchemaResponse
	instance.Schema(ctx, resource.SchemaRequest{}, &response)
	state := tfsdk.State{Schema: response.Schema}
	var diagnostics diag.Diagnostics
	spbmSetState(ctx, &state, values, &diagnostics)
	if diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	return state
}

func TestSpbmAreaResourceSchemas(t *testing.T) {
	ctx := context.Background()
	for _, instance := range []resource.Resource{NewSpbmInstanceResource(), NewIsisGlobalSettingsResource()} {
		var response resource.SchemaResponse
		instance.Schema(ctx, resource.SchemaRequest{}, &response)
		if diagnostics := response.Schema.ValidateImplementation(ctx); diagnostics.HasError() {
			t.Fatal(diagnostics)
		}
		if !response.Schema.Attributes["area_type"].IsRequired() {
			t.Fatal("area_type must be explicitly configured")
		}
		for name, attribute := range response.Schema.Attributes {
			switch attribute := attribute.(type) {
			case resourceschema.BoolAttribute:
				if attribute.Default != nil {
					t.Errorf("%s retains a generated default", name)
				}
			case resourceschema.StringAttribute:
				if attribute.Default != nil {
					t.Errorf("%s retains a generated default", name)
				}
			case resourceschema.Int64Attribute:
				if attribute.Default != nil {
					t.Errorf("%s retains a generated default", name)
				}
			}
		}
		if _, found := response.Schema.Attributes["spbm_id"]; found {
			t.Fatal("spbm_id must not be exposed; use id for SPBM instances")
		}
		for _, name := range []string{"origin"} {
			if attribute, found := response.Schema.Attributes[name]; found && (!attribute.IsComputed() || attribute.IsOptional()) {
				t.Fatalf("%s must be read-only", name)
			}
		}
	}
}

func TestSpbmAreaResourceValidation(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct {
		name      string
		instance  bool
		values    map[string]any
		unknown   string
		wantError bool
	}{
		{name: "home single VLAN", instance: true, values: map[string]any{"area_type": "HOME", "id": 7, "vlans": []int{100}}},
		{name: "home two VLANs", instance: true, values: map[string]any{"area_type": "HOME", "id": 7, "vlans": []int{100, 200}, "primary_vlan": 200}},
		{name: "home omitted VLANs deferred to plan", instance: true, values: map[string]any{"area_type": "HOME", "id": 7}},
		{name: "home empty VLANs", instance: true, values: map[string]any{"area_type": "HOME", "id": 7, "vlans": []int{}}, wantError: true},
		{name: "home too many VLANs", instance: true, values: map[string]any{"area_type": "HOME", "id": 7, "vlans": []int{100, 200, 300}}, wantError: true},
		{name: "invalid VLAN", instance: true, values: map[string]any{"area_type": "HOME", "id": 7, "vlans": []int{4095}}, wantError: true},
		{name: "duplicate VLANs", instance: true, values: map[string]any{"area_type": "HOME", "id": 7, "vlans": []int{100, 100}}, wantError: true},
		{name: "invalid primary", instance: true, values: map[string]any{"area_type": "HOME", "id": 7, "vlans": []int{100, 200}, "primary_vlan": 300}, wantError: true},
		{name: "single VLAN primary zero", instance: true, values: map[string]any{"area_type": "HOME", "id": 7, "vlans": []int{100}, "primary_vlan": 0}},
		{name: "remote instance", instance: true, values: map[string]any{"area_type": "REMOTE", "id": 7, "node_nickname": "1.00.07"}},
		{name: "nickname lowercase", instance: true, values: map[string]any{"area_type": "HOME", "id": 7, "node_nickname": "a.bc.de"}},
		{name: "nickname uppercase", instance: true, values: map[string]any{"area_type": "REMOTE", "id": 7, "node_nickname": "F.AB.CD"}},
		{name: "nickname zero", instance: true, values: map[string]any{"area_type": "HOME", "id": 7, "node_nickname": "0.00.00"}},
		{name: "nickname empty", instance: true, values: map[string]any{"area_type": "HOME", "id": 7, "node_nickname": ""}, wantError: true},
		{name: "nickname first group too long", instance: true, values: map[string]any{"area_type": "REMOTE", "id": 7, "node_nickname": "12.34.56"}, wantError: true},
		{name: "nickname second group too short", instance: true, values: map[string]any{"area_type": "HOME", "id": 7, "node_nickname": "1.2.34"}, wantError: true},
		{name: "nickname last group too long", instance: true, values: map[string]any{"area_type": "REMOTE", "id": 7, "node_nickname": "1.23.456"}, wantError: true},
		{name: "nickname nonhex", instance: true, values: map[string]any{"area_type": "HOME", "id": 7, "node_nickname": "g.12.34"}, wantError: true},
		{name: "nickname wrong separators", instance: true, values: map[string]any{"area_type": "REMOTE", "id": 7, "node_nickname": "1:23:45"}, wantError: true},
		{name: "nickname trailing newline", instance: true, values: map[string]any{"area_type": "HOME", "id": 7, "node_nickname": "1.23.45\n"}, wantError: true},
		{name: "nickname leading whitespace", instance: true, values: map[string]any{"area_type": "REMOTE", "id": 7, "node_nickname": " 1.23.45"}, wantError: true},
		{name: "nickname unknown", instance: true, values: map[string]any{"area_type": "REMOTE", "id": 7}, unknown: "node_nickname"},
		{name: "nickname invalid with unknown area", instance: true, values: map[string]any{"id": 7, "node_nickname": "invalid"}, unknown: "area_type", wantError: true},
		{name: "remote VLANs", instance: true, values: map[string]any{"area_type": "REMOTE", "id": 7, "vlans": []int{100}}, wantError: true},
		{name: "remote explicit false", instance: true, values: map[string]any{"area_type": "REMOTE", "id": 7, "multicast_enabled": false}, wantError: true},
		{name: "remote global settings", values: map[string]any{"area_type": "REMOTE", "sys_admin_state": "ON", "area_name": "remote"}},
		{name: "remote backbone", values: map[string]any{"area_type": "REMOTE", "backbone_enabled": false}, wantError: true},
		{name: "IPv4", values: map[string]any{"area_type": "HOME", "ip_source_address": "192.0.2.7"}},
		{name: "IPv6 rejected", values: map[string]any{"area_type": "HOME", "ip_source_address": "2001:db8::7"}, wantError: true},
		{name: "unknown area", instance: true, values: map[string]any{"id": 7}, unknown: "area_type"},
		{name: "unknown VLANs", instance: true, values: map[string]any{"area_type": "HOME", "id": 7}, unknown: "vlans"},
	} {
		t.Run(test.name, func(t *testing.T) {
			instance := NewIsisGlobalSettingsResource()
			if test.instance {
				instance = NewSpbmInstanceResource()
			}
			state := spbmAreaTestState(t, instance, test.values)
			if test.unknown != "" {
				var values map[string]tftypes.Value
				if err := state.Raw.As(&values); err != nil {
					t.Fatal(err)
				}
				values[test.unknown] = tftypes.NewValue(values[test.unknown].Type(), tftypes.UnknownValue)
				state.Raw = tftypes.NewValue(state.Raw.Type(), values)
			}
			validator, ok := instance.(resource.ResourceWithValidateConfig)
			if !ok {
				t.Fatal("missing ValidateConfig")
			}
			var response resource.ValidateConfigResponse
			validator.ValidateConfig(ctx, resource.ValidateConfigRequest{Config: tfsdk.Config(state)}, &response)
			if response.Diagnostics.HasError() != test.wantError {
				t.Fatal(response.Diagnostics)
			}
		})
	}
}

func TestIsisGlobalSettingsConstraintValidation(t *testing.T) {
	ctx := context.Background()
	type constraintCase struct {
		name      string
		value     any
		unknown   bool
		wantError bool
	}
	for _, group := range []struct {
		attribute string
		cases     []constraintCase
	}{
		{attribute: "manual_area_address", cases: []constraintCase{
			{name: "one byte", value: "49"},
			{name: "three bytes", value: "49.0001"},
			{name: "thirteen bytes", value: "ab.CDEF.0123.4567.89ab.cdef.0123"},
			{name: "fifteen bytes", value: "49" + strings.Repeat(".0001", 7), wantError: true},
			{name: "empty", value: "", wantError: true},
			{name: "short first group", value: "4.0001", wantError: true},
			{name: "long first group", value: "4900.0001", wantError: true},
			{name: "short trailing group", value: "49.001", wantError: true},
			{name: "wrong separator", value: "49:0001", wantError: true},
			{name: "nonhex", value: "49.000g", wantError: true},
			{name: "trailing newline", value: "49.0001\n", wantError: true},
			{name: "null"},
			{name: "unknown", unknown: true},
		}},
		{attribute: "sys_level_set_overload_threshold", cases: []constraintCase{
			{name: "minimum", value: 15},
			{name: "maximum", value: 3600},
			{name: "in range", value: 120},
			{name: "below minimum", value: 14, wantError: true},
			{name: "above maximum", value: 3601, wantError: true},
			{name: "zero", value: 0, wantError: true},
			{name: "negative", value: -1, wantError: true},
			{name: "null"},
			{name: "unknown", unknown: true},
		}},
		{attribute: "area_vnode_nickname", cases: []constraintCase{
			{name: "lowercase", value: "a.bc.de"},
			{name: "uppercase", value: "F.AB.CD"},
			{name: "zero", value: "0.00.00"},
			{name: "empty", value: "", wantError: true},
			{name: "long first group", value: "12.34.56", wantError: true},
			{name: "short second group", value: "1.2.34", wantError: true},
			{name: "long last group", value: "1.23.456", wantError: true},
			{name: "nonhex", value: "g.12.34", wantError: true},
			{name: "wrong separators", value: "1:23:45", wantError: true},
			{name: "leading whitespace", value: " 1.23.45", wantError: true},
			{name: "trailing newline", value: "1.23.45\n", wantError: true},
			{name: "null"},
			{name: "unknown", unknown: true},
		}},
	} {
		t.Run(group.attribute, func(t *testing.T) {
			for _, test := range group.cases {
				t.Run(test.name, func(t *testing.T) {
					instance := &isisGlobalSettingsResource{}
					config := spbmAreaTestState(t, instance, map[string]any{"area_type": "HOME", group.attribute: test.value})
					if test.unknown {
						var attributes map[string]tftypes.Value
						if err := config.Raw.As(&attributes); err != nil {
							t.Fatal(err)
						}
						attributes[group.attribute] = tftypes.NewValue(attributes[group.attribute].Type(), tftypes.UnknownValue)
						config.Raw = tftypes.NewValue(config.Raw.Type(), attributes)
					}
					var response resource.ValidateConfigResponse
					instance.ValidateConfig(ctx, resource.ValidateConfigRequest{Config: tfsdk.Config(config)}, &response)
					if response.Diagnostics.HasError() != test.wantError {
						t.Fatalf("diagnostics = %v, want error = %t", response.Diagnostics, test.wantError)
					}
					if test.wantError {
						if len(response.Diagnostics) != 1 {
							t.Fatalf("expected one diagnostic: %v", response.Diagnostics)
						}
						attributeDiagnostic, ok := response.Diagnostics[0].(diag.DiagnosticWithPath)
						if !ok || !attributeDiagnostic.Path().Equal(path.Root(group.attribute)) {
							t.Fatalf("expected diagnostic on %s: %v", group.attribute, response.Diagnostics)
						}
					}
				})
			}
		})
	}
}

func TestIsisSysNameSchemaValidation(t *testing.T) {
	ctx := context.Background()
	var schemaResponse resource.SchemaResponse
	NewIsisGlobalSettingsResource().Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
	attribute, ok := schemaResponse.Schema.Attributes["sys_name"].(resourceschema.StringAttribute)
	if !ok {
		t.Fatal("sys_name must be a string")
	}
	for _, test := range []struct {
		name      string
		value     types.String
		wantError bool
	}{
		{name: "empty", value: types.StringValue("")},
		{name: "maximum", value: types.StringValue(strings.Repeat("a", 255))},
		{name: "over maximum", value: types.StringValue(strings.Repeat("a", 256)), wantError: true},
		{name: "300 characters", value: types.StringValue(strings.Repeat("a", 300)), wantError: true},
		{name: "null", value: types.StringNull()},
		{name: "unknown", value: types.StringUnknown()},
	} {
		t.Run(test.name, func(t *testing.T) {
			var diagnostics diag.Diagnostics
			for _, check := range attribute.Validators {
				var response validator.StringResponse
				check.ValidateString(ctx, validator.StringRequest{Path: path.Root("sys_name"), ConfigValue: test.value}, &response)
				diagnostics.Append(response.Diagnostics...)
			}
			if diagnostics.HasError() != test.wantError {
				t.Fatalf("unexpected sys_name validation diagnostics: %v", diagnostics)
			}
		})
	}
}

func TestSpbmInstanceVlanOrder(t *testing.T) {
	ctx := context.Background()
	instance := &spbmInstanceResource{}
	var schemaResponse resource.SchemaResponse
	instance.Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
	for _, test := range []struct {
		name       string
		configured []int
		wantChange bool
	}{
		{name: "same order", configured: []int{4051, 4052}},
		{name: "reordered", configured: []int{4052, 4051}},
		{name: "different VLAN", configured: []int{4051, 4053}, wantChange: true},
		{name: "removed VLAN", configured: []int{4051}, wantChange: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			state := spbmAreaTestState(t, instance, map[string]any{"id": 7, "area_type": "HOME", "vlans": []int{4051, 4052}})
			configured := spbmAreaTestState(t, instance, map[string]any{"id": 7, "area_type": "HOME", "vlans": test.configured})
			attribute, ok := schemaResponse.Schema.Attributes["vlans"].(resourceschema.SetAttribute)
			if !ok {
				t.Fatal("VLANs must have unordered set semantics")
			}
			var stateValue, configValue types.Set
			if diagnostics := state.GetAttribute(ctx, path.Root("vlans"), &stateValue); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			if diagnostics := configured.GetAttribute(ctx, path.Root("vlans"), &configValue); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			response := planmodifier.SetResponse{PlanValue: configValue}
			for _, modifier := range attribute.PlanModifiers {
				modifier.PlanModifySet(ctx, planmodifier.SetRequest{
					Path: path.Root("vlans"), State: state, Plan: tfsdk.Plan(configured), Config: tfsdk.Config(configured),
					StateValue: stateValue, PlanValue: response.PlanValue, ConfigValue: configValue,
				}, &response)
				if response.Diagnostics.HasError() {
					t.Fatal(response.Diagnostics)
				}
			}
			if response.RequiresReplace {
				t.Fatal("VLAN membership changes must update in place")
			}
			if !test.wantChange && (!response.PlanValue.Equal(stateValue) || !configured.Raw.Equal(state.Raw)) {
				t.Fatal("reordering VLANs must not produce a planned change")
			}
		})
	}
}

func TestSpbmInstancePrimaryVlanSchemaValidation(t *testing.T) {
	ctx := context.Background()
	var schemaResponse resource.SchemaResponse
	NewSpbmInstanceResource().Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
	attribute, ok := schemaResponse.Schema.Attributes["primary_vlan"].(resourceschema.Int64Attribute)
	if !ok {
		t.Fatal("primary_vlan must be an integer")
	}
	for _, primary := range []int64{-1, 0, 1, 4094, 4095} {
		t.Run(fmt.Sprint(primary), func(t *testing.T) {
			var diagnostics diag.Diagnostics
			for _, check := range attribute.Validators {
				var response validator.Int64Response
				check.ValidateInt64(ctx, validator.Int64Request{Path: path.Root("primary_vlan"), ConfigValue: types.Int64Value(primary)}, &response)
				diagnostics.Append(response.Diagnostics...)
			}
			if diagnostics.HasError() != (primary < 0 || primary > 4094) {
				t.Fatalf("primary_vlan=%d diagnostics=%v", primary, diagnostics)
			}
		})
	}
}

func TestIsisGlobalSettingsMultiAreaModifyPlan(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct {
		name, area, body, wantSummary string
		status                        int
		unknown, destroy, existing    bool
		invalidPeer                   bool
		wantRequests                  int
	}{
		{name: "multi-area create", area: "REMOTE", body: `[{"areaType":"HOME","sysAdminState":"OFF"},{"areaType":"REMOTE","sysAdminState":"OFF"}]`, wantRequests: 1},
		{name: "multi-area update", area: "REMOTE", body: `[{"areaType":"REMOTE"},{"areaType":"HOME"}]`, existing: true, wantRequests: 1},
		{name: "single-area device", area: "REMOTE", body: `[{"areaType":"HOME"}]`, wantRequests: 1, wantSummary: "Multi-area SPBM is not supported"},
		{name: "empty collection", area: "REMOTE", body: `[]`, wantRequests: 1, wantSummary: "Multi-area SPBM is not supported"},
		{name: "request forbidden", area: "REMOTE", status: http.StatusForbidden, body: `{"message":"access denied"}`, wantRequests: 1, wantSummary: "Cannot verify multi-area SPBM support"},
		{name: "endpoint missing", area: "REMOTE", status: http.StatusNotFound, body: `{"message":"not found"}`, wantRequests: 1, wantSummary: "Cannot verify multi-area SPBM support"},
		{name: "malformed JSON", area: "REMOTE", body: `[`, wantRequests: 1, wantSummary: "Cannot verify multi-area SPBM support"},
		{name: "unexpected response shape", area: "REMOTE", body: `{"areaType":"REMOTE"}`, wantRequests: 1, wantSummary: "Cannot verify multi-area SPBM support"},
		{name: "HOME skips capability check", area: "HOME"},
		{name: "unknown area skips capability check", unknown: true},
		{name: "null area skips capability check"},
		{name: "destroy skips capability check", area: "REMOTE", destroy: true},
		{name: "invalid peer skips capability check", area: "REMOTE", invalidPeer: true, wantSummary: "Missing vIST VLAN"},
	} {
		t.Run(test.name, func(t *testing.T) {
			requests := 0
			instance := &isisGlobalSettingsResource{client: spbmAreaTestClient(t, func(response http.ResponseWriter, request *http.Request) {
				requests++
				if request.Method != http.MethodGet || request.URL.Path != isisPath {
					t.Errorf("unexpected request: %s %s", request.Method, request.URL)
					response.WriteHeader(http.StatusBadRequest)
					return
				}
				if test.status != 0 {
					response.WriteHeader(test.status)
				}
				fmt.Fprint(response, test.body)
			})}
			values := map[string]any{}
			if test.area != "" {
				values["area_type"] = test.area
			}
			if test.invalidPeer {
				values["peer_ip_address"] = map[string]any{"ip_address_type": "IPv4", "address": "192.0.2.1"}
			}
			config := spbmAreaTestState(t, instance, values)
			if test.unknown {
				var attributes map[string]tftypes.Value
				if err := config.Raw.As(&attributes); err != nil {
					t.Fatal(err)
				}
				attributes["area_type"] = tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
				config.Raw = tftypes.NewValue(config.Raw.Type(), attributes)
			}
			plan := tfsdk.Plan(config)
			state := config
			if !test.existing {
				state.Raw = tftypes.NewValue(state.Raw.Type(), nil)
			}
			if test.destroy {
				plan.Raw = tftypes.NewValue(plan.Raw.Type(), nil)
			}
			response := resource.ModifyPlanResponse{Plan: plan}
			instance.ModifyPlan(ctx, resource.ModifyPlanRequest{Config: tfsdk.Config(config), Plan: plan, State: state}, &response)
			if response.Diagnostics.HasError() != (test.wantSummary != "") {
				t.Fatalf("diagnostics = %v, want summary = %q", response.Diagnostics, test.wantSummary)
			}
			if test.wantSummary != "" {
				if len(response.Diagnostics) != 1 || response.Diagnostics[0].Summary() != test.wantSummary {
					t.Fatalf("unexpected diagnostics: %v", response.Diagnostics)
				}
				attributeDiagnostic, ok := response.Diagnostics[0].(diag.DiagnosticWithPath)
				if !test.invalidPeer && (!ok || !attributeDiagnostic.Path().Equal(path.Root("area_type"))) {
					t.Fatalf("expected area_type diagnostic: %v", response.Diagnostics)
				}
			}
			if requests != test.wantRequests {
				t.Fatalf("requests = %d, want %d", requests, test.wantRequests)
			}
			if !response.Plan.Raw.Equal(plan.Raw) {
				t.Fatal("capability check changed the plan")
			}
		})
	}
}

func TestSpbmInstanceMultiAreaModifyPlan(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct {
		name, area, body, wantSummary string
		status                        int
		unknown, destroy, existing    bool
		invalidRemote                 bool
		wantRequests                  int
	}{
		{name: "multi-area create", area: "REMOTE", body: `[{"areaType":"HOME","spbm":{"id":1}},{"areaType":"REMOTE","spbm":{"id":1}}]`, wantRequests: 1},
		{name: "multi-area update", area: "REMOTE", body: `[{"areaType":"REMOTE"},{"areaType":"HOME"}]`, existing: true, wantRequests: 1},
		{name: "single-area device", area: "REMOTE", body: `[{"areaType":"HOME"}]`, wantRequests: 1, wantSummary: "Multi-area SPBM is not supported"},
		{name: "empty collection", area: "REMOTE", body: `[]`, wantRequests: 1, wantSummary: "Multi-area SPBM is not supported"},
		{name: "request forbidden", area: "REMOTE", status: http.StatusForbidden, body: `{"message":"access denied"}`, wantRequests: 1, wantSummary: "Cannot verify multi-area SPBM support"},
		{name: "endpoint missing", area: "REMOTE", status: http.StatusNotFound, body: `{"message":"not found"}`, wantRequests: 1, wantSummary: "Cannot verify multi-area SPBM support"},
		{name: "malformed JSON", area: "REMOTE", body: `[`, wantRequests: 1, wantSummary: "Cannot verify multi-area SPBM support"},
		{name: "unexpected response shape", area: "REMOTE", body: `{"areaType":"REMOTE"}`, wantRequests: 1, wantSummary: "Cannot verify multi-area SPBM support"},
		{name: "HOME skips capability check", area: "HOME"},
		{name: "unknown area skips capability check", unknown: true},
		{name: "null area skips capability check"},
		{name: "destroy skips capability check", area: "REMOTE", destroy: true},
		{name: "invalid REMOTE config skips capability check", area: "REMOTE", invalidRemote: true, wantSummary: "HOME-only ISIS setting"},
	} {
		t.Run(test.name, func(t *testing.T) {
			requests := 0
			instance := &spbmInstanceResource{client: spbmAreaTestClient(t, func(response http.ResponseWriter, request *http.Request) {
				requests++
				if request.Method != http.MethodGet || request.URL.Path != isisPath {
					t.Errorf("unexpected request: %s %s", request.Method, request.URL)
					response.WriteHeader(http.StatusBadRequest)
					return
				}
				if test.status != 0 {
					response.WriteHeader(test.status)
				}
				fmt.Fprint(response, test.body)
			})}
			values := map[string]any{"id": 7}
			if test.area != "" {
				values["area_type"] = test.area
			}
			if test.area == "HOME" {
				values["vlans"] = []int{100}
			}
			if test.invalidRemote {
				values["multicast_enabled"] = false
			}
			config := spbmAreaTestState(t, instance, values)
			if test.unknown {
				var attributes map[string]tftypes.Value
				if err := config.Raw.As(&attributes); err != nil {
					t.Fatal(err)
				}
				attributes["area_type"] = tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
				config.Raw = tftypes.NewValue(config.Raw.Type(), attributes)
			}
			plan := tfsdk.Plan(config)
			state := config
			if !test.existing {
				state.Raw = tftypes.NewValue(state.Raw.Type(), nil)
			}
			if test.destroy {
				plan.Raw = tftypes.NewValue(plan.Raw.Type(), nil)
			}
			response := resource.ModifyPlanResponse{Plan: plan}
			instance.ModifyPlan(ctx, resource.ModifyPlanRequest{Config: tfsdk.Config(config), Plan: plan, State: state}, &response)
			if response.Diagnostics.HasError() != (test.wantSummary != "") {
				t.Fatalf("diagnostics = %v, want summary = %q", response.Diagnostics, test.wantSummary)
			}
			if test.wantSummary != "" {
				if len(response.Diagnostics) != 1 || response.Diagnostics[0].Summary() != test.wantSummary {
					t.Fatalf("unexpected diagnostics: %v", response.Diagnostics)
				}
				attributeDiagnostic, ok := response.Diagnostics[0].(diag.DiagnosticWithPath)
				if !test.invalidRemote && (!ok || !attributeDiagnostic.Path().Equal(path.Root("area_type"))) {
					t.Fatalf("expected area_type diagnostic: %v", response.Diagnostics)
				}
			}
			if requests != test.wantRequests {
				t.Fatalf("requests = %d, want %d", requests, test.wantRequests)
			}
			if !response.Plan.Raw.Equal(plan.Raw) {
				t.Fatal("capability check changed the plan")
			}
		})
	}
}

func TestSpbmInstanceRemovedVlansModifyPlan(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct {
		name, body, wantSummary    string
		prior, desired             []int
		primary                    any
		status, wantRequests       int
		create, destroy, replaceID bool
		unknownPlan, unknownPrior  bool
	}{
		{name: "removed VLAN still exists", body: `[{"id":200}]`, wantRequests: 1, wantSummary: "Cannot remove SPBM VLAN binding"},
		{name: "removed VLAN no longer exists", body: `[{"id":100},{"id":300}]`, wantRequests: 1},
		{name: "empty VLAN list", body: `[]`, wantRequests: 1},
		{name: "primary zero still checks removal", primary: 0, body: `[{"id":200}]`, wantRequests: 1, wantSummary: "Cannot remove SPBM VLAN binding"},
		{name: "primary configured still checks removal", primary: 100, body: `[{"id":200}]`, wantRequests: 1, wantSummary: "Cannot remove SPBM VLAN binding"},
		{name: "forbidden", status: http.StatusForbidden, body: `{"message":"access denied"}`, wantRequests: 1, wantSummary: "Cannot verify removed SPBM VLANs"},
		{name: "not found", status: http.StatusNotFound, body: `{"message":"not found"}`, wantRequests: 1, wantSummary: "Cannot verify removed SPBM VLANs"},
		{name: "malformed JSON", body: `[`, wantRequests: 1, wantSummary: "Cannot verify removed SPBM VLANs"},
		{name: "wrong shape", body: `{"id":200}`, wantRequests: 1, wantSummary: "Cannot verify removed SPBM VLANs"},
		{name: "null response", body: `null`, wantRequests: 1, wantSummary: "Cannot verify removed SPBM VLANs"},
		{name: "missing VLAN id", body: `[{"name":"unknown"}]`, wantRequests: 1, wantSummary: "Cannot verify removed SPBM VLANs"},
		{name: "same membership", desired: []int{100, 200}},
		{name: "reorder only", desired: []int{200, 100}},
		{name: "addition only", prior: []int{100}, desired: []int{100, 200}},
		{name: "creation", create: true},
		{name: "destruction", destroy: true},
		{name: "identity replacement", replaceID: true},
		{name: "unknown planned VLANs", unknownPlan: true},
		{name: "unknown saved VLANs", unknownPrior: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			requests := 0
			instance := &spbmInstanceResource{client: spbmAreaTestClient(t, func(response http.ResponseWriter, request *http.Request) {
				requests++
				if request.Method != http.MethodGet || request.URL.Path != "/v0/configuration/vlan" {
					t.Errorf("unexpected request: %s %s", request.Method, request.URL)
					response.WriteHeader(http.StatusBadRequest)
					return
				}
				if test.status != 0 {
					response.WriteHeader(test.status)
				}
				fmt.Fprint(response, test.body)
			})}
			prior, desired := test.prior, test.desired
			if prior == nil {
				prior = []int{100, 200}
			}
			if desired == nil {
				desired = []int{100, 300}
			}
			state := spbmAreaTestState(t, instance, map[string]any{"id": 7, "area_type": "HOME", "vlans": prior})
			values := map[string]any{"id": 7, "area_type": "HOME", "vlans": desired, "primary_vlan": test.primary}
			if test.replaceID {
				values["id"] = 8
			}
			plan := tfsdk.Plan(spbmAreaTestState(t, instance, values))
			if test.unknownPlan {
				if diagnostics := plan.SetAttribute(ctx, path.Root("vlans"), types.SetUnknown(types.Int64Type)); diagnostics.HasError() {
					t.Fatal(diagnostics)
				}
			}
			if test.unknownPrior {
				if diagnostics := state.SetAttribute(ctx, path.Root("vlans"), types.SetUnknown(types.Int64Type)); diagnostics.HasError() {
					t.Fatal(diagnostics)
				}
			}
			config := tfsdk.Config(plan)
			if test.create {
				state.Raw = tftypes.NewValue(state.Raw.Type(), nil)
			}
			if test.destroy {
				plan.Raw = tftypes.NewValue(plan.Raw.Type(), nil)
			}
			response := resource.ModifyPlanResponse{Plan: plan}
			instance.ModifyPlan(ctx, resource.ModifyPlanRequest{Config: config, Plan: plan, State: state}, &response)
			if response.Diagnostics.HasError() != (test.wantSummary != "") {
				t.Fatalf("diagnostics = %v, want summary = %q", response.Diagnostics, test.wantSummary)
			}
			if test.wantSummary != "" {
				if len(response.Diagnostics) != 1 || response.Diagnostics[0].Summary() != test.wantSummary {
					t.Fatalf("unexpected diagnostics: %v", response.Diagnostics)
				}
				attributeDiagnostic, ok := response.Diagnostics[0].(diag.DiagnosticWithPath)
				if !ok || !attributeDiagnostic.Path().Equal(path.Root("vlans")) {
					t.Fatalf("expected diagnostic on vlans: %v", response.Diagnostics)
				}
				if test.wantSummary == "Cannot remove SPBM VLAN binding" && (!strings.Contains(response.Diagnostics[0].Detail(), "VLAN 200") || !strings.Contains(response.Diagnostics[0].Detail(), "Delete VLAN before de-associate VLAN from SPBM instance")) {
					t.Fatalf("diagnostic must identify the VLAN and device restriction: %v", response.Diagnostics)
				}
			}
			if requests != test.wantRequests {
				t.Fatalf("requests = %d, want %d", requests, test.wantRequests)
			}
			if !response.Plan.Raw.Equal(plan.Raw) {
				t.Fatal("VLAN removal validation changed the plan")
			}
		})
	}
}

func TestSpbmInstancePrimaryVlanModifyPlan(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct {
		name       string
		primary    int
		configured []int
		saved      []int
		unknown    string
		destroy    bool
		wantError  bool
	}{
		{name: "single VLAN zero", configured: []int{100}},
		{name: "configured pair", primary: 100, configured: []int{100, 200}},
		{name: "state pair", primary: 100, saved: []int{100, 200}},
		{name: "state single zero", saved: []int{100}},
		{name: "missing VLANs", primary: 100, wantError: true},
		{name: "missing VLANs zero", wantError: true},
		{name: "configured single", primary: 100, configured: []int{100}, wantError: true},
		{name: "state single", primary: 100, saved: []int{100}, wantError: true},
		{name: "config overrides state", primary: 100, configured: []int{100}, saved: []int{100, 200}, wantError: true},
		{name: "primary not a member", primary: 300, saved: []int{100, 200}, wantError: true},
		{name: "unknown VLANs defer to apply", primary: 100, saved: []int{100}, unknown: "vlans"},
		{name: "unknown primary defer to apply", configured: []int{100}, unknown: "primary_vlan"},
		{name: "destroy skips validation", primary: 100, destroy: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			instance := &spbmInstanceResource{}
			values := map[string]any{"id": 7, "area_type": "HOME", "primary_vlan": test.primary}
			if test.configured != nil {
				values["vlans"] = test.configured
			}
			config := spbmAreaTestState(t, instance, values)
			if test.unknown != "" {
				var attributes map[string]tftypes.Value
				if err := config.Raw.As(&attributes); err != nil {
					t.Fatal(err)
				}
				attributes[test.unknown] = tftypes.NewValue(attributes[test.unknown].Type(), tftypes.UnknownValue)
				config.Raw = tftypes.NewValue(config.Raw.Type(), attributes)
			}
			state := spbmAreaTestState(t, instance, map[string]any{"id": 7, "area_type": "HOME", "vlans": test.saved})
			if test.saved == nil {
				state.Raw = tftypes.NewValue(state.Raw.Type(), nil)
			}
			plan := tfsdk.Plan(config)
			if test.destroy {
				plan.Raw = tftypes.NewValue(plan.Raw.Type(), nil)
			}
			var response resource.ModifyPlanResponse
			instance.ModifyPlan(ctx, resource.ModifyPlanRequest{Config: tfsdk.Config(config), Plan: plan, State: state}, &response)
			if response.Diagnostics.HasError() != test.wantError {
				t.Fatalf("diagnostics=%v", response.Diagnostics)
			}
		})
	}
}

func TestSpbmInstanceResolvedModifyPlan(t *testing.T) {
	ctx := context.Background()
	instance := &spbmInstanceResource{}
	config := spbmAreaTestState(t, instance, map[string]any{"id": 7})
	var values map[string]tftypes.Value
	if err := config.Raw.As(&values); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"area_type", "multicast_enabled"} {
		values[name] = tftypes.NewValue(values[name].Type(), tftypes.UnknownValue)
	}
	config.Raw = tftypes.NewValue(config.Raw.Type(), values)
	plan := spbmAreaTestState(t, instance, map[string]any{"id": 7, "area_type": "REMOTE", "multicast_enabled": false})
	var validation resource.ValidateConfigResponse
	instance.ValidateConfig(ctx, resource.ValidateConfigRequest{Config: tfsdk.Config(config)}, &validation)
	if validation.Diagnostics.HasError() {
		t.Fatal(validation.Diagnostics)
	}
	var response resource.ModifyPlanResponse
	instance.ModifyPlan(ctx, resource.ModifyPlanRequest{Config: tfsdk.Config(config), Plan: tfsdk.Plan(plan)}, &response)
	if !response.Diagnostics.HasError() {
		t.Fatal("HOME-only resolved configuration must fail during planning")
	}
}

func TestSpbmInstanceUpdateVlanBindings(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct {
		name     string
		vlans    []int
		primary  any
		nickname string
		failure  string
		wantPut  bool
	}{
		{name: "reorder no-op", vlans: []int{200, 100}},
		{name: "VLANs only preserve primary", vlans: []int{100, 300}, wantPut: true},
		{name: "primary only preserves VLANs", primary: 200, wantPut: true},
		{name: "both bindings", vlans: []int{300, 400}, primary: 400, wantPut: true},
		{name: "single VLAN reset primary", vlans: []int{300}, primary: 0, wantPut: true},
		{name: "PUT then PATCH", vlans: []int{100, 300}, nickname: "1.00.08", wantPut: true},
		{name: "failed PUT stops PATCH", vlans: []int{100, 300}, nickname: "1.00.08", failure: "PUT", wantPut: true},
		{name: "failed PATCH retains PUT", vlans: []int{100, 300}, nickname: "1.00.08", failure: "PATCH", wantPut: true},
		{name: "failed refresh retains PUT", vlans: []int{100, 300}, failure: "refresh", wantPut: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			current := map[string]any{"areaType": "HOME", "id": 7, "vlans": []any{100, 200}, "primaryVlan": 100, "nodeNickname": "1.00.07"}
			var requests []string
			var putBody, patchBody map[string]any
			reads := 0
			instance := &spbmInstanceResource{client: spbmAreaTestClient(t, func(response http.ResponseWriter, request *http.Request) {
				requests = append(requests, request.Method+" "+request.URL.Path)
				switch {
				case request.Method == http.MethodGet && request.URL.Path == spbmPath:
					fmt.Fprint(response, `{"spbmConfigMode":true}`)
				case request.Method == http.MethodGet && request.URL.Path == isisPath+"/7":
					reads++
					if reads > 1 && test.failure == "refresh" {
						response.WriteHeader(http.StatusForbidden)
						return
					}
					if err := json.NewEncoder(response).Encode([]any{current}); err != nil {
						t.Error(err)
					}
				case request.Method == http.MethodPut && request.URL.Path == isisPath+"/7/areas/HOME/vlans":
					if err := json.NewDecoder(request.Body).Decode(&putBody); err != nil {
						t.Error(err)
					}
					if test.failure == "PUT" {
						response.WriteHeader(http.StatusBadRequest)
						return
					}
					for name, value := range putBody {
						current[name] = value
					}
					response.WriteHeader(http.StatusNoContent)
				case request.Method == http.MethodPatch && request.URL.Path == isisPath+"/7/areas/HOME":
					if err := json.NewDecoder(request.Body).Decode(&patchBody); err != nil {
						t.Error(err)
					}
					if test.failure == "PATCH" {
						response.WriteHeader(http.StatusBadRequest)
						return
					}
					for name, value := range patchBody {
						current[name] = value
					}
					response.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("unexpected request: %s %s", request.Method, request.URL)
					response.WriteHeader(http.StatusBadRequest)
				}
			})}
			saved := map[string]any{"area_type": "HOME", "id": 7, "vlans": []int{100, 200}, "primary_vlan": 100, "node_nickname": "1.00.07"}
			state := spbmAreaTestState(t, instance, saved)
			configured := map[string]any{"area_type": "HOME", "id": 7}
			for name, value := range map[string]any{"vlans": test.vlans, "primary_vlan": test.primary, "node_nickname": test.nickname} {
				if (name == "vlans" && test.vlans == nil) || value == nil || (name == "node_nickname" && test.nickname == "") {
					continue
				}
				configured[name], saved[name] = value, value
			}
			plan := spbmAreaTestState(t, instance, saved)
			config := spbmAreaTestState(t, instance, configured)
			response := resource.UpdateResponse{State: state}
			instance.Update(ctx, resource.UpdateRequest{State: state, Plan: tfsdk.Plan(plan), Config: tfsdk.Config(config)}, &response)
			if response.Diagnostics.HasError() != (test.failure != "") {
				t.Fatalf("diagnostics = %v, failure = %q", response.Diagnostics, test.failure)
			}
			wantRequests := []string{"GET " + spbmPath, "GET " + isisPath + "/7"}
			if test.wantPut {
				wantRequests = append(wantRequests, "PUT "+isisPath+"/7/areas/HOME/vlans")
				wantVlans, wantPrimary := any([]int{100, 200}), any(100)
				if test.vlans != nil {
					wantVlans = test.vlans
				}
				if test.primary != nil {
					wantPrimary = test.primary
				}
				if !spbmValuesEqual(putBody, map[string]any{"vlans": wantVlans, "primaryVlan": wantPrimary}) {
					t.Fatalf("unexpected PUT body: %v", putBody)
				}
			}
			if test.nickname != "" && test.failure != "PUT" {
				wantRequests = append(wantRequests, "PATCH "+isisPath+"/7/areas/HOME")
				if !spbmValuesEqual(patchBody, map[string]any{"areaType": "HOME", "nodeNickname": test.nickname}) {
					t.Fatalf("unexpected PATCH body: %v", patchBody)
				}
			}
			if test.wantPut && test.failure != "PUT" && test.failure != "PATCH" {
				wantRequests = append(wantRequests, "GET "+isisPath+"/7")
			}
			if !reflect.DeepEqual(requests, wantRequests) {
				t.Fatalf("requests = %v, want %v", requests, wantRequests)
			}
			var diagnostics diag.Diagnostics
			actual := spbmKnownValues(ctx, response.State, &diagnostics)
			if diagnostics.HasError() || !spbmVLANsEqual(actual["vlans"], spbmTerraformValues(current["vlans"])) || !spbmValuesEqual(actual["primary_vlan"], current["primaryVlan"]) || actual["node_nickname"] != current["nodeNickname"] {
				t.Fatalf("state = %v, device = %v, diagnostics = %v", actual, current, diagnostics)
			}
		})
	}
}

func TestSpbmInstanceConfigMode(t *testing.T) {
	ctx := context.Background()
	for _, operation := range []string{"create", "update", "delete"} {
		for _, area := range []string{"HOME", "REMOTE"} {
			for _, test := range []struct {
				name, body, wantSummary string
				status                  int
			}{
				{name: "enabled", body: `{"enabled":false,"spbmConfigMode":true}`},
				{name: "disabled", body: `{"enabled":true,"spbmConfigMode":false}`, wantSummary: "SPBM configuration mode is disabled"},
				{name: "missing flag", body: `{"enabled":true}`, wantSummary: "Cannot verify SPBM configuration mode"},
				{name: "null flag", body: `{"spbmConfigMode":null}`, wantSummary: "Cannot verify SPBM configuration mode"},
				{name: "wrong flag type", body: `{"spbmConfigMode":"true"}`, wantSummary: "Cannot verify SPBM configuration mode"},
				{name: "malformed JSON", body: `{`, wantSummary: "Cannot verify SPBM configuration mode"},
				{name: "forbidden", status: http.StatusForbidden, body: `{"message":"access denied"}`, wantSummary: "Cannot verify SPBM configuration mode"},
				{name: "not found", status: http.StatusNotFound, body: `{"message":"not found"}`, wantSummary: "Cannot verify SPBM configuration mode"},
			} {
				t.Run(operation+"/"+area+"/"+test.name, func(t *testing.T) {
					var requests []string
					var current map[string]any
					if operation != "create" {
						current = map[string]any{"areaType": area, "id": 7, "nodeNickname": "1.00.06"}
						if area == "HOME" {
							current["vlans"] = []int{100}
						}
					}
					instance := &spbmInstanceResource{client: spbmAreaTestClient(t, func(response http.ResponseWriter, request *http.Request) {
						requests = append(requests, request.Method+" "+request.URL.Path)
						switch {
						case request.Method == http.MethodGet && request.URL.Path == spbmPath:
							if test.status != 0 {
								response.WriteHeader(test.status)
							}
							fmt.Fprint(response, test.body)
						case request.Method == http.MethodGet && request.URL.Path == isisPath+"/7":
							if current != nil {
								if err := json.NewEncoder(response).Encode([]any{current}); err != nil {
									t.Error(err)
								}
							} else if area == "REMOTE" {
								fmt.Fprint(response, `[{"areaType":"HOME","id":7}]`)
							} else {
								response.WriteHeader(http.StatusNotFound)
							}
						case area == "HOME" && request.Method == http.MethodPost && request.URL.Path == isisPath+"/areas/HOME",
							request.Method == http.MethodPatch && request.URL.Path == isisPath+"/7/areas/"+area:
							if err := json.NewDecoder(request.Body).Decode(&current); err != nil {
								t.Error(err)
							}
							current["id"] = 7
							response.WriteHeader(http.StatusNoContent)
						case area == "HOME" && request.Method == http.MethodDelete && request.URL.Path == isisPath+"/7/areas/HOME":
							current = nil
							response.WriteHeader(http.StatusNoContent)
						default:
							t.Errorf("unexpected request: %s %s", request.Method, request.URL)
							response.WriteHeader(http.StatusBadRequest)
						}
					})}
					values := map[string]any{"area_type": area, "id": 7, "node_nickname": "1.00.07"}
					if area == "HOME" {
						values["vlans"] = []int{100}
					}
					planned := spbmAreaTestState(t, instance, values)
					var diagnostics diag.Diagnostics
					var resultState tfsdk.State
					switch operation {
					case "create":
						response := resource.CreateResponse{State: tfsdk.State{Schema: planned.Schema}}
						instance.Create(ctx, resource.CreateRequest{Config: tfsdk.Config(planned), Plan: tfsdk.Plan(planned)}, &response)
						diagnostics, resultState = response.Diagnostics, response.State
					case "update":
						response := resource.UpdateResponse{State: planned}
						instance.Update(ctx, resource.UpdateRequest{State: planned, Config: tfsdk.Config(planned), Plan: tfsdk.Plan(planned)}, &response)
						diagnostics, resultState = response.Diagnostics, response.State
					case "delete":
						response := resource.DeleteResponse{State: planned}
						instance.Delete(ctx, resource.DeleteRequest{State: planned}, &response)
						diagnostics, resultState = response.Diagnostics, response.State
					}
					if diagnostics.HasError() != (test.wantSummary != "") {
						t.Fatalf("diagnostics = %v, want summary = %q", diagnostics, test.wantSummary)
					}
					if test.wantSummary != "" {
						if len(diagnostics) != 1 || diagnostics[0].Summary() != test.wantSummary {
							t.Fatalf("unexpected diagnostics: %v", diagnostics)
						}
						if operation == "create" && !resultState.Raw.IsNull() {
							t.Fatal("failed prerequisite must not create instance state")
						}
						if operation != "create" && !resultState.Raw.Equal(planned.Raw) {
							t.Fatal("failed prerequisite must preserve instance state")
						}
						if !reflect.DeepEqual(requests, []string{"GET " + spbmPath}) {
							t.Fatalf("instance requests made after failed prerequisite: %v", requests)
						}
					} else {
						mutation := "POST " + isisPath + "/areas/HOME"
						if area == "REMOTE" || operation == "update" {
							mutation = "PATCH " + isisPath + "/7/areas/" + area
						}
						wantRequests := []string{"GET " + spbmPath, "GET " + isisPath + "/7", mutation, "GET " + isisPath + "/7"}
						if operation == "delete" {
							wantRequests = []string{"GET " + spbmPath}
							if area == "HOME" {
								wantRequests = append(wantRequests, "DELETE "+isisPath+"/7/areas/HOME")
							}
						}
						if !reflect.DeepEqual(requests, wantRequests) || resultState.Raw.IsNull() != (operation == "delete") {
							t.Fatalf("requests = %v, state = %s", requests, resultState.Raw)
						}
					}
				})
			}
		}
	}
}

func TestSpbmAreaResourceLifecycle(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct {
		name, area, endpoint string
		instance             bool
	}{
		{"global home", "HOME", isisPath, false}, {"global remote", "REMOTE", isisPath, false},
		{"instance home", "HOME", isisPath + "/7", true}, {"instance remote", "REMOTE", isisPath + "/7", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			current := map[string]map[string]any{}
			if !test.instance {
				current["HOME"] = map[string]any{"areaType": "HOME", "sysAdminState": "OFF", "sysId": "0011.2233.4455"}
				current["REMOTE"] = map[string]any{"areaType": "REMOTE", "sysAdminState": "OFF"}
			} else if test.area == "REMOTE" {
				current["HOME"] = map[string]any{"areaType": "HOME", "id": float64(7), "vlans": []any{float64(100)}}
			}
			var methods []string
			var bodies []map[string]any
			apiClient := spbmAreaTestClient(t, func(response http.ResponseWriter, request *http.Request) {
				if request.Method == http.MethodGet && request.URL.Path == spbmPath {
					fmt.Fprint(response, `{"spbmConfigMode":true}`)
					return
				}
				if request.Method == http.MethodGet && request.URL.Path == mlagPeersPath && !test.instance {
					fmt.Fprint(response, `[]`)
					return
				}
				methods = append(methods, request.Method)
				switch request.Method {
				case http.MethodGet:
					if request.URL.Path != test.endpoint {
						t.Errorf("unexpected GET path %s", request.URL.Path)
					}
					if len(current) == 0 {
						response.WriteHeader(http.StatusNotFound)
						return
					}
					areas := []any{}
					for _, area := range []string{"HOME", "REMOTE"} {
						if settings, found := current[area]; found {
							areas = append(areas, settings)
						}
					}
					if err := json.NewEncoder(response).Encode(areas); err != nil {
						t.Error(err)
					}
				case http.MethodPost, http.MethodPatch:
					wantPath := test.endpoint + "/areas/" + test.area
					if request.Method == http.MethodPost {
						wantPath = isisPath + "/areas/HOME"
					}
					if request.URL.Path != wantPath {
						t.Errorf("unexpected mutation path %s", request.URL.Path)
					}
					var body map[string]any
					if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					bodies = append(bodies, body)
					if current[test.area] == nil {
						current[test.area] = map[string]any{}
					}
					for name, value := range body {
						current[test.area][name] = value
					}
					if test.instance {
						current[test.area]["id"] = float64(7)
						if test.area == "HOME" {
							current[test.area]["origin"] = "CONFIG"
							current[test.area]["primaryVlan"] = float64(0)
						}
					}
					response.WriteHeader(http.StatusNoContent)
				case http.MethodDelete:
					if request.URL.Path != test.endpoint+"/areas/HOME" {
						t.Errorf("unexpected delete path %s", request.URL.Path)
					}
					delete(current, "HOME")
					response.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("unexpected method %s", request.Method)
				}
			})
			var instance resource.Resource = &isisGlobalSettingsResource{client: apiClient}
			configValues := map[string]any{"area_type": test.area, "sys_admin_state": "ON"}
			mutable, apiMutable := "sys_admin_state", "sysAdminState"
			if test.instance {
				instance = &spbmInstanceResource{client: apiClient}
				configValues = map[string]any{"area_type": test.area, "id": 7, "node_nickname": "1.00.07"}
				mutable, apiMutable = "node_nickname", "nodeNickname"
				if test.area == "HOME" {
					configValues["vlans"] = []int{100}
				}
			}
			planned := spbmAreaTestState(t, instance, configValues)
			created := resource.CreateResponse{State: tfsdk.State{Schema: planned.Schema}}
			instance.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan(planned), Config: tfsdk.Config(planned)}, &created)
			if created.Diagnostics.HasError() {
				t.Fatal(created.Diagnostics)
			}
			wantMethod := "PATCH"
			if test.instance && test.area == "HOME" {
				wantMethod = "POST"
			}
			if !reflect.DeepEqual(methods, []string{"GET", wantMethod, "GET"}) || bodies[0]["areaType"] != test.area {
				t.Fatalf("methods=%v bodies=%v", methods, bodies)
			}
			if test.instance {
				var model spbmInstanceResourceModel
				if diagnostics := created.State.Get(ctx, &model); diagnostics.HasError() || model.Id.ValueInt64() != 7 {
					t.Fatalf("model=%#v diagnostics=%v", model, diagnostics)
				}
			} else {
				var model isisGlobalSettingsResourceModel
				if diagnostics := created.State.Get(ctx, &model); diagnostics.HasError() || model.SysAdminState.ValueString() != "ON" {
					t.Fatalf("model=%#v diagnostics=%v", model, diagnostics)
				}
			}
			newValue := "OFF"
			if test.instance {
				newValue = "1.00.08"
			}
			configValues[mutable] = newValue
			config := spbmAreaTestState(t, instance, configValues)
			var diagnostics diag.Diagnostics
			planValues := spbmKnownValues(ctx, created.State, &diagnostics)
			planValues[mutable] = newValue
			planned = spbmAreaTestState(t, instance, planValues)
			updated := resource.UpdateResponse{State: created.State}
			instance.Update(ctx, resource.UpdateRequest{State: created.State, Plan: tfsdk.Plan(planned), Config: tfsdk.Config(config)}, &updated)
			if updated.Diagnostics.HasError() || len(bodies) != 2 || !reflect.DeepEqual(bodies[1], map[string]any{"areaType": test.area, apiMutable: newValue}) {
				t.Fatalf("bodies=%v diagnostics=%v", bodies, updated.Diagnostics)
			}
			before := len(methods)
			instance.Update(ctx, resource.UpdateRequest{State: updated.State, Plan: tfsdk.Plan(updated.State), Config: tfsdk.Config(config)}, &updated)
			if updated.Diagnostics.HasError() || len(methods) != before+1 || methods[len(methods)-1] != "GET" {
				t.Fatalf("no-op methods=%v diagnostics=%v", methods, updated.Diagnostics)
			}
			current[test.area][apiMutable] = "drift"
			read := resource.ReadResponse{State: updated.State}
			instance.Read(ctx, resource.ReadRequest{State: updated.State}, &read)
			var actual types.String
			if diagnostics := read.State.GetAttribute(ctx, path.Root(mutable), &actual); diagnostics.HasError() || actual.ValueString() != "drift" {
				t.Fatalf("read=%v diagnostics=%v", actual, diagnostics)
			}
			before = len(methods)
			deleted := resource.DeleteResponse{State: read.State}
			instance.Delete(ctx, resource.DeleteRequest{State: read.State}, &deleted)
			wantRequests := 0
			if test.instance && test.area == "HOME" {
				wantRequests = 1
			}
			if deleted.Diagnostics.HasError() || !deleted.State.Raw.IsNull() || len(methods) != before+wantRequests {
				t.Fatalf("delete methods=%v diagnostics=%v", methods, deleted.Diagnostics)
			}
		})
	}
}

func TestSpbmAreaMutationErrors(t *testing.T) {
	ctx := context.Background()
	for _, instanceType := range []bool{false, true} {
		for _, failure := range []string{"initial read", "mutation", "refresh"} {
			t.Run(fmt.Sprintf("instance=%t/%s", instanceType, failure), func(t *testing.T) {
				gets, writes := 0, 0
				apiClient := spbmAreaTestClient(t, func(response http.ResponseWriter, request *http.Request) {
					if request.Method == http.MethodGet && request.URL.Path == spbmPath {
						fmt.Fprint(response, `{"spbmConfigMode":true}`)
						return
					}
					if request.Method == http.MethodGet && request.URL.Path == mlagPeersPath && failure != "initial read" {
						fmt.Fprint(response, `[]`)
						return
					}
					if request.Method == http.MethodGet {
						gets++
						if failure == "initial read" || (failure == "refresh" && gets == 2) {
							response.WriteHeader(http.StatusForbidden)
							return
						}
						if instanceType {
							response.WriteHeader(http.StatusNotFound)
							return
						}
						fmt.Fprint(response, `[{"areaType":"HOME","sysAdminState":"OFF"}]`)
						return
					}
					writes++
					if failure == "mutation" {
						response.WriteHeader(http.StatusBadRequest)
					} else {
						response.WriteHeader(http.StatusNoContent)
					}
				})
				var instance resource.Resource = &isisGlobalSettingsResource{client: apiClient}
				values := map[string]any{"area_type": "HOME", "sys_admin_state": "ON"}
				if instanceType {
					instance = &spbmInstanceResource{client: apiClient}
					values = map[string]any{"area_type": "HOME", "id": 7, "vlans": []int{100}}
				}
				planned := spbmAreaTestState(t, instance, values)
				response := resource.CreateResponse{State: tfsdk.State{Schema: planned.Schema}}
				instance.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan(planned), Config: tfsdk.Config(planned)}, &response)
				if !response.Diagnostics.HasError() {
					t.Fatal("expected an API error")
				}
				if (failure == "refresh") == response.State.Raw.IsNull() {
					t.Fatalf("recovery state=%s diagnostics=%v", response.State.Raw, response.Diagnostics)
				}
				if failure == "initial read" && writes != 0 {
					t.Fatal("must not write after failed initial read")
				}
			})
		}
	}
}

func TestSpbmAreaImportAndMissing(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct {
		instance resource.Resource
		id       string
		valid    bool
	}{
		{NewSpbmInstanceResource(), "HOME/7", true}, {NewSpbmInstanceResource(), "REMOTE/7", true},
		{NewSpbmInstanceResource(), "HOME/101", false}, {NewSpbmInstanceResource(), "7", false},
		{NewIsisGlobalSettingsResource(), "HOME", true}, {NewIsisGlobalSettingsResource(), "REMOTE", true},
		{NewIsisGlobalSettingsResource(), "global", false},
	} {
		t.Run(fmt.Sprintf("%T/%s", test.instance, test.id), func(t *testing.T) {
			importer, ok := test.instance.(resource.ResourceWithImportState)
			if !ok {
				t.Fatal("missing ImportState")
			}
			state := spbmAreaTestState(t, test.instance, map[string]any{})
			response := resource.ImportStateResponse{State: state}
			importer.ImportState(ctx, resource.ImportStateRequest{ID: test.id}, &response)
			if response.Diagnostics.HasError() == test.valid {
				t.Fatal(response.Diagnostics)
			}
		})
	}
	for _, body := range []string{`[]`, `[{"areaType":"REMOTE"}]`} {
		apiClient := spbmAreaTestClient(t, func(response http.ResponseWriter, _ *http.Request) { fmt.Fprint(response, body) })
		instance := &isisGlobalSettingsResource{client: apiClient}
		state := spbmAreaTestState(t, instance, map[string]any{"area_type": "HOME"})
		read := resource.ReadResponse{State: state}
		instance.Read(ctx, resource.ReadRequest{State: state}, &read)
		if read.Diagnostics.HasError() || !read.State.Raw.IsNull() {
			t.Fatal(read.Diagnostics)
		}
	}
}

func TestSpbmUseStateForUnknown(t *testing.T) {
	ctx := context.Background()
	var schemaResponse resource.SchemaResponse
	NewSpbmGlobalsettingsResource().Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
	existingState := tfsdk.State{Raw: tftypes.NewValue(tftypes.Object{}, map[string]tftypes.Value{})}
	mode, ok := schemaResponse.Schema.Attributes["spbm_config_mode"].(resourceschema.BoolAttribute)
	if !ok {
		t.Fatalf("spbm_config_mode must be a bool attribute, got %T", schemaResponse.Schema.Attributes["spbm_config_mode"])
	}
	for _, test := range []struct {
		name         string
		config, plan types.Bool
		state        tfsdk.State
		expected     types.Bool
	}{
		{"unconfigured update", types.BoolNull(), types.BoolUnknown(), existingState, types.BoolValue(true)},
		{"explicit change", types.BoolValue(false), types.BoolValue(false), existingState, types.BoolValue(false)},
		{"unknown expression", types.BoolUnknown(), types.BoolUnknown(), existingState, types.BoolUnknown()},
		{"new resource", types.BoolNull(), types.BoolUnknown(), tfsdk.State{}, types.BoolUnknown()},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := planmodifier.BoolRequest{ConfigValue: test.config, PlanValue: test.plan, StateValue: types.BoolValue(true), State: test.state}
			response := planmodifier.BoolResponse{PlanValue: test.plan}
			for _, modifier := range mode.PlanModifiers {
				modifier.PlanModifyBool(ctx, request, &response)
				request.PlanValue = response.PlanValue
			}
			if response.Diagnostics.HasError() || !response.PlanValue.Equal(test.expected) {
				t.Fatalf("planned SPBM boot mode = %s, want %s; diagnostics = %v", response.PlanValue, test.expected, response.Diagnostics)
			}
		})
	}
	prefix, ok := schemaResponse.Schema.Attributes["nickname_server_prefix"].(resourceschema.StringAttribute)
	if !ok {
		t.Fatalf("nickname_server_prefix must be a string attribute, got %T", schemaResponse.Schema.Attributes["nickname_server_prefix"])
	}
	request := planmodifier.StringRequest{ConfigValue: types.StringNull(), PlanValue: types.StringUnknown(), StateValue: types.StringValue("A.00.00"), State: existingState}
	response := planmodifier.StringResponse{PlanValue: request.PlanValue}
	for _, modifier := range prefix.PlanModifiers {
		modifier.PlanModifyString(ctx, request, &response)
		request.PlanValue = response.PlanValue
	}
	if response.Diagnostics.HasError() || !response.PlanValue.Equal(request.StateValue) {
		t.Fatalf("unconfigured nickname prefix must keep its prior value: %s, diagnostics = %v", response.PlanValue, response.Diagnostics)
	}
}

func TestSpbmNicknameServerPrefixValidation(t *testing.T) {
	for _, test := range []struct {
		name      string
		prefix    types.String
		wantError bool
	}{
		{"minimum", types.StringValue("0.00.00"), false},
		{"maximum", types.StringValue("F.F0.00"), false},
		{"default", types.StringValue("A.00.00"), false},
		{"hexadecimal second digit", types.StringValue("1.A0.00"), false},
		{"nonhex Z", types.StringValue("Z.00.00"), true},
		{"nonhex G", types.StringValue("G.00.00"), true},
		{"invalid middle suffix", types.StringValue("A.01.00"), true},
		{"invalid final group", types.StringValue("A.00.01"), true},
		{"arbitrary string", types.StringValue("abc"), true},
		{"empty", types.StringValue(""), true},
		{"lowercase", types.StringValue("b.10.00"), false},
		{"mixed case", types.StringValue("a.F0.00"), false},
		{"whitespace", types.StringValue(" A.00.00 "), true},
		{"wrong separators", types.StringValue("A-00-00"), true},
		{"oversized first group", types.StringValue("AA.00.00"), true},
		{"noncanonical zero", types.StringValue("0.0.0.0"), true},
		{"null", types.StringNull(), false},
		{"unknown", types.StringUnknown(), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			state := spbmTestState(t, spbmGlobalsettingsResourceModel{NicknameServerPrefix: test.prefix})
			var response resource.ValidateConfigResponse
			(&spbmGlobalsettingsResource{}).ValidateConfig(context.Background(), resource.ValidateConfigRequest{Config: tfsdk.Config(state)}, &response)
			if response.Diagnostics.HasError() != test.wantError {
				t.Fatalf("diagnostics = %v, want error %v", response.Diagnostics, test.wantError)
			}
			if test.wantError && len(response.Diagnostics) != 1 {
				t.Fatalf("expected one validation error, got %v", response.Diagnostics)
			}
		})
	}
}

func TestSpbmRequestBody(t *testing.T) {
	model := spbmGlobalsettingsResourceModel{
		Enabled: types.BoolValue(false), NicknameServerEnabled: types.BoolUnknown(),
		NicknameServerPrefix: types.StringValue(""), SpbmConfigMode: types.BoolNull(),
	}
	want := map[string]any{"enabled": false, "nicknameServerPrefix": ""}
	if got := spbmRequestBody(model); !reflect.DeepEqual(got, want) {
		t.Fatalf("body = %#v, want %#v", got, want)
	}
	model.NicknameServerPrefix = types.StringUnknown()
	if _, exists := spbmRequestBody(model)["nicknameServerPrefix"]; exists {
		t.Fatal("unknown prefix must be omitted")
	}
}

func spbmTestState(t *testing.T, model spbmGlobalsettingsResourceModel) tfsdk.State {
	t.Helper()
	state := tfsdk.State{Schema: genResource.SpbmGlobalSettingsResourceSchema(context.Background())}
	if diagnostics := state.Set(context.Background(), &model); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	return state
}

func spbmTestClient(t *testing.T, version string, handler http.HandlerFunc) *client.Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "application/json")
		if request.URL.Path == "/v0/state/openapi" {
			fmt.Fprintf(response, `{"application":%q}`, version)
			return
		}
		if request.URL.Path == "/v0/state/system" {
			fmt.Fprint(response, `{"sysName":"7520-48YE-8CE-FabricEngine"}`)
			return
		}
		if request.URL.Path != spbmPath || request.URL.RawQuery != "debug=true&debugLvl=2" {
			t.Errorf("unexpected request: %s %s", request.Method, request.URL)
			response.WriteHeader(http.StatusBadRequest)
			return
		}
		handler(response, request)
	}))
	t.Cleanup(server.Close)
	return client.NewWithConfig(client.Config{Host: server.URL, Token: "test-token", Debug: true, DebugLevel: 2})
}

func TestSpbmLifecycle(t *testing.T) {
	for _, version := range []string{"0.1.12.1", "0.1.14.7"} {
		t.Run(version, func(t *testing.T) {
			ctx := context.Background()
			current := map[string]any{
				"enabled": false, "nicknameServerEnabled": false, "nicknameServerPrefix": "A.00.00", "spbmConfigMode": true,
			}
			var methods []string
			var patches []map[string]any
			apiClient := spbmTestClient(t, version, func(response http.ResponseWriter, request *http.Request) {
				methods = append(methods, request.Method)
				switch request.Method {
				case http.MethodGet:
					if err := json.NewEncoder(response).Encode(current); err != nil {
						t.Error(err)
					}
				case http.MethodPatch:
					var body map[string]any
					if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					patches = append(patches, body)
					for name, value := range body {
						current[name] = value
					}
					response.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("unexpected method %s", request.Method)
					response.WriteHeader(http.StatusMethodNotAllowed)
				}
			})
			instance := &spbmGlobalsettingsResource{client: apiClient}
			planned := spbmGlobalsettingsResourceModel{
				Enabled: types.BoolValue(true), NicknameServerEnabled: types.BoolUnknown(),
				NicknameServerPrefix: types.StringUnknown(), SpbmConfigMode: types.BoolUnknown(),
			}
			planState := spbmTestState(t, planned)
			created := resource.CreateResponse{State: tfsdk.State{Schema: planState.Schema}}
			instance.Create(ctx, resource.CreateRequest{Config: tfsdk.Config(planState), Plan: tfsdk.Plan(planState)}, &created)
			if created.Diagnostics.HasError() {
				t.Fatal(created.Diagnostics)
			}
			if !reflect.DeepEqual(methods, []string{"GET", "PATCH", "GET"}) || !reflect.DeepEqual(patches, []map[string]any{{"enabled": true}}) {
				t.Fatalf("create methods = %v, patches = %#v", methods, patches)
			}
			var model spbmGlobalsettingsResourceModel
			if diagnostics := created.State.Get(ctx, &model); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			if !model.Enabled.ValueBool() || model.NicknameServerPrefix.ValueString() != "A.00.00" || !model.SpbmConfigMode.ValueBool() {
				t.Fatalf("create did not refresh state: %#v", model)
			}
			model.NicknameServerEnabled = types.BoolValue(true)
			model.NicknameServerPrefix = types.StringValue("B.00.00")
			model.SpbmConfigMode = types.BoolValue(false)
			planState = spbmTestState(t, model)
			updated := resource.UpdateResponse{State: created.State}
			instance.Update(ctx, resource.UpdateRequest{Config: tfsdk.Config(planState), State: created.State, Plan: tfsdk.Plan(planState)}, &updated)
			if updated.Diagnostics.HasError() {
				t.Fatal(updated.Diagnostics)
			}
			wantPatches := []map[string]any{{"enabled": true}, {"spbmConfigMode": false}, {"nicknameServerEnabled": true, "nicknameServerPrefix": "B.00.00"}}
			if !reflect.DeepEqual(patches, wantPatches) || !reflect.DeepEqual(methods, []string{"GET", "PATCH", "GET", "GET", "PATCH", "PATCH", "GET"}) {
				t.Fatalf("update must send mode first and omit unchanged enabled: methods = %v, patches = %#v", methods, patches)
			}
			current["enabled"] = false
			readResponse := resource.ReadResponse{State: updated.State}
			instance.Read(ctx, resource.ReadRequest{State: updated.State}, &readResponse)
			if readResponse.Diagnostics.HasError() {
				t.Fatal(readResponse.Diagnostics)
			}
			if diagnostics := readResponse.State.Get(ctx, &model); diagnostics.HasError() || model.Enabled.ValueBool() {
				t.Fatalf("read did not detect drift: %#v, %v", model, diagnostics)
			}
			beforeDelete := len(methods)
			deleted := resource.DeleteResponse{State: readResponse.State}
			instance.Delete(ctx, resource.DeleteRequest{State: readResponse.State}, &deleted)
			if deleted.Diagnostics.HasError() || !deleted.State.Raw.IsNull() || len(methods) != beforeDelete {
				t.Fatalf("delete must remove only state: %v", deleted.Diagnostics)
			}
		})
	}
}

func TestSpbmGlobalSettingsModePatchOrder(t *testing.T) {
	settingsPatch := map[string]any{"enabled": true, "nicknameServerEnabled": true, "nicknameServerPrefix": "B.00.00"}
	for _, operation := range []string{"create", "update"} {
		for _, test := range []struct {
			name          string
			mode          types.Bool
			withSettings  bool
			failPatch     int
			failRefresh   bool
			wantPatches   []map[string]any
			wantErrorText string
		}{
			{name: "true mode first even when unchanged", mode: types.BoolValue(true), withSettings: true, wantPatches: []map[string]any{{"spbmConfigMode": true}, settingsPatch}},
			{name: "false mode first", mode: types.BoolValue(false), withSettings: true, wantPatches: []map[string]any{{"spbmConfigMode": false}, settingsPatch}},
			{name: "mode only", mode: types.BoolValue(false), wantPatches: []map[string]any{{"spbmConfigMode": false}}},
			{name: "unchanged mode only", mode: types.BoolValue(true), wantPatches: []map[string]any{{"spbmConfigMode": true}}},
			{name: "omitted mode retains planned value without sending it", mode: types.BoolNull(), withSettings: true, wantPatches: []map[string]any{settingsPatch}},
			{name: "unknown mode is not sent", mode: types.BoolUnknown(), withSettings: true, wantPatches: []map[string]any{settingsPatch}},
			{name: "mode failure stops settings", mode: types.BoolValue(false), withSettings: true, failPatch: 1, wantPatches: []map[string]any{{"spbmConfigMode": false}}, wantErrorText: "update SPBM configuration mode"},
			{name: "settings failure", mode: types.BoolValue(false), withSettings: true, failPatch: 2, wantPatches: []map[string]any{{"spbmConfigMode": false}, settingsPatch}, wantErrorText: "update SPBM settings"},
			{name: "refresh failure", mode: types.BoolValue(false), withSettings: true, failRefresh: true, wantPatches: []map[string]any{{"spbmConfigMode": false}, settingsPatch}, wantErrorText: "refresh SPBM settings"},
		} {
			t.Run(operation+"/"+test.name, func(t *testing.T) {
				ctx := context.Background()
				current := map[string]any{"enabled": false, "nicknameServerEnabled": false, "nicknameServerPrefix": "A.00.00", "spbmConfigMode": true}
				var methods []string
				var patches []map[string]any
				reads := 0
				apiClient := spbmTestClient(t, "0.1.14.7", func(response http.ResponseWriter, request *http.Request) {
					methods = append(methods, request.Method)
					switch request.Method {
					case http.MethodGet:
						reads++
						if test.failRefresh && reads > 1 {
							response.WriteHeader(http.StatusForbidden)
							return
						}
						if err := json.NewEncoder(response).Encode(current); err != nil {
							t.Error(err)
						}
					case http.MethodPatch:
						var body map[string]any
						if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
							t.Error(err)
						}
						patches = append(patches, body)
						if len(patches) == test.failPatch {
							response.WriteHeader(http.StatusForbidden)
							return
						}
						for name, value := range body {
							current[name] = value
						}
						response.WriteHeader(http.StatusNoContent)
					default:
						t.Errorf("unexpected method %s", request.Method)
						response.WriteHeader(http.StatusMethodNotAllowed)
					}
				})
				configured := spbmGlobalsettingsResourceModel{SpbmConfigMode: test.mode}
				if test.withSettings {
					configured.Enabled = types.BoolValue(true)
					configured.NicknameServerEnabled = types.BoolValue(true)
					configured.NicknameServerPrefix = types.StringValue("B.00.00")
				}
				config := tfsdk.Config(spbmTestState(t, configured))
				planned := configured
				if test.mode.IsNull() || test.mode.IsUnknown() {
					planned.SpbmConfigMode = types.BoolValue(true)
				}
				plan := tfsdk.Plan(spbmTestState(t, planned))
				initial := spbmTestState(t, spbmGlobalsettingsResourceModel{
					Enabled: types.BoolValue(false), NicknameServerEnabled: types.BoolValue(false),
					NicknameServerPrefix: types.StringValue("A.00.00"), SpbmConfigMode: types.BoolValue(true),
				})
				instance := &spbmGlobalsettingsResource{client: apiClient}
				var saved tfsdk.State
				var errorText string
				if operation == "create" {
					response := resource.CreateResponse{State: tfsdk.State{Schema: initial.Schema}}
					instance.Create(ctx, resource.CreateRequest{Config: config, Plan: plan}, &response)
					saved = response.State
					if response.Diagnostics.HasError() {
						errorText = fmt.Sprint(response.Diagnostics)
					}
				} else {
					response := resource.UpdateResponse{State: initial}
					instance.Update(ctx, resource.UpdateRequest{Config: config, Plan: plan, State: initial}, &response)
					saved = response.State
					if response.Diagnostics.HasError() {
						errorText = fmt.Sprint(response.Diagnostics)
					}
				}
				if (errorText != "") != (test.wantErrorText != "") || !strings.Contains(errorText, test.wantErrorText) {
					t.Fatalf("error = %q, want %q", errorText, test.wantErrorText)
				}
				if !reflect.DeepEqual(patches, test.wantPatches) {
					t.Fatalf("patches = %#v, want %#v", patches, test.wantPatches)
				}
				wantMethods := []string{"GET"}
				for range test.wantPatches {
					wantMethods = append(wantMethods, "PATCH")
				}
				if test.failPatch == 0 {
					wantMethods = append(wantMethods, "GET")
				}
				if !reflect.DeepEqual(methods, wantMethods) {
					t.Fatalf("methods = %v, want %v", methods, wantMethods)
				}
				if test.wantErrorText == "" {
					var model spbmGlobalsettingsResourceModel
					if diagnostics := saved.Get(ctx, &model); diagnostics.HasError() {
						t.Fatal(diagnostics)
					}
					mode, ok := current["spbmConfigMode"].(bool)
					if !ok {
						t.Fatalf("device mode is not a bool: %v", current["spbmConfigMode"])
					}
					if !model.SpbmConfigMode.Equal(types.BoolValue(mode)) || model.Enabled.ValueBool() != test.withSettings {
						t.Fatalf("state did not refresh device settings: %#v", model)
					}
				}
			})
		}
	}
}

func TestSpbmWriteAndErrors(t *testing.T) {
	for _, test := range []struct {
		name       string
		model      spbmGlobalsettingsResourceModel
		getStatus  int
		patchError bool
		wantError  string
		wantWrites int
		wantBody   map[string]any
	}{
		{name: "combined settings", model: spbmGlobalsettingsResourceModel{Enabled: types.BoolValue(true), NicknameServerEnabled: types.BoolValue(true), NicknameServerPrefix: types.StringValue("B.00.00")}, wantWrites: 1, wantBody: map[string]any{"enabled": true, "nicknameServerEnabled": true, "nicknameServerPrefix": "B.00.00"}},
		{name: "prefix with server disabled", model: spbmGlobalsettingsResourceModel{NicknameServerEnabled: types.BoolValue(false), NicknameServerPrefix: types.StringValue("B.00.00")}, wantWrites: 1, wantBody: map[string]any{"nicknameServerPrefix": "B.00.00"}},
		{name: "already configured", model: spbmGlobalsettingsResourceModel{Enabled: types.BoolValue(false)}},
		{name: "read failure", getStatus: http.StatusForbidden, wantError: "read current"},
		{name: "patch failure", model: spbmGlobalsettingsResourceModel{Enabled: types.BoolValue(true)}, patchError: true, wantError: "update SPBM", wantWrites: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			writes := 0
			apiClient := spbmTestClient(t, "0.1.14.7", func(response http.ResponseWriter, request *http.Request) {
				if request.Method == http.MethodPatch {
					writes++
					if test.wantBody != nil {
						var body map[string]any
						if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
							t.Error(err)
						}
						if !reflect.DeepEqual(body, test.wantBody) {
							t.Errorf("PATCH body = %#v, want %#v", body, test.wantBody)
						}
					}
					if test.patchError {
						response.WriteHeader(http.StatusBadRequest)
						return
					}
				}
				if test.getStatus != 0 {
					response.WriteHeader(test.getStatus)
					return
				}
				fmt.Fprint(response, `{"enabled":false,"nicknameServerEnabled":false,"nicknameServerPrefix":"A.00.00","spbmConfigMode":true}`)
			})
			instance := &spbmGlobalsettingsResource{client: apiClient}
			model := test.model
			err := instance.write(context.Background(), &model, test.model.SpbmConfigMode)
			if test.wantError == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), test.wantError) {
				t.Fatalf("error = %v, want %q", err, test.wantError)
			}
			if writes != test.wantWrites {
				t.Fatalf("writes = %d, want %d", writes, test.wantWrites)
			}
			if err != nil && !reflect.DeepEqual(model, test.model) {
				t.Fatal("failed write mutated the planned model")
			}
		})
	}
}

func TestSpbmMissingAndSparseResponses(t *testing.T) {
	ctx := context.Background()
	for _, status := range []int{http.StatusOK, http.StatusNotFound, http.StatusForbidden} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			apiClient := spbmTestClient(t, "0.1.12.1", func(response http.ResponseWriter, _ *http.Request) {
				response.WriteHeader(status)
				if status == http.StatusOK {
					fmt.Fprint(response, `{"enabled":false}`)
				}
			})
			state := spbmTestState(t, spbmGlobalsettingsResourceModel{})
			read := resource.ReadResponse{State: state}
			(&spbmGlobalsettingsResource{client: apiClient}).Read(ctx, resource.ReadRequest{State: state}, &read)
			if read.Diagnostics.HasError() != (status == http.StatusForbidden) {
				t.Fatal(read.Diagnostics)
			}
			if status == http.StatusNotFound && !read.State.Raw.IsNull() {
				t.Fatal("404 must remove resource state")
			}
			if status == http.StatusOK {
				var model spbmGlobalsettingsResourceModel
				if diagnostics := read.State.Get(ctx, &model); diagnostics.HasError() {
					t.Fatal(diagnostics)
				}
				if model.Enabled.IsNull() || model.Enabled.ValueBool() || !model.NicknameServerEnabled.IsNull() || !model.NicknameServerPrefix.IsNull() || !model.SpbmConfigMode.IsNull() {
					t.Fatalf("sparse response must preserve false and nulls: %#v", model)
				}
			}
		})
	}
}

func TestSpbmConfigurationAndImport(t *testing.T) {
	ctx := context.Background()
	instance := &spbmGlobalsettingsResource{}
	var configured resource.ConfigureResponse
	instance.Configure(ctx, resource.ConfigureRequest{ProviderData: "invalid"}, &configured)
	if !configured.Diagnostics.HasError() {
		t.Fatal("wrong client type must be diagnosed")
	}
	var nilConfigured resource.ConfigureResponse
	instance.Configure(ctx, resource.ConfigureRequest{}, &nilConfigured)
	if nilConfigured.Diagnostics.HasError() {
		t.Fatal(nilConfigured.Diagnostics)
	}
	state := spbmTestState(t, spbmGlobalsettingsResourceModel{})
	created := resource.CreateResponse{State: state}
	instance.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan(state)}, &created)
	if !created.Diagnostics.HasError() {
		t.Fatal("unconfigured resource must be diagnosed")
	}
	var schemaResponse resource.SchemaResponse
	instance.Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
	for _, text := range []string{"literal ID `global`", "terraform import fe_spbm_global_settings.example global", `id = "global"`} {
		if !strings.Contains(schemaResponse.Schema.MarkdownDescription, text) {
			t.Fatalf("schema documentation must explain import usage: missing %q", text)
		}
	}
	for _, id := range []string{"global", "", "arbitrary", "GLOBAL", " global ", "1:2"} {
		t.Run("import/"+id, func(t *testing.T) {
			imported := resource.ImportStateResponse{State: tfsdk.State{Schema: schemaResponse.Schema}}
			instance.ImportState(ctx, resource.ImportStateRequest{ID: id}, &imported)
			if id == "global" {
				if imported.Diagnostics.HasError() || imported.State.Raw.IsNull() {
					t.Fatalf("singleton import failed: %v", imported.Diagnostics)
				}
				return
			}
			if !imported.Diagnostics.HasError() || !imported.State.Raw.IsNull() {
				t.Fatalf("invalid import ID %q must be rejected without initializing state: %v", id, imported.Diagnostics)
			}
			if len(imported.Diagnostics) != 1 || !strings.Contains(imported.Diagnostics[0].Detail(), `must be exactly "global"`) {
				t.Fatalf("invalid import ID diagnostic must explain the expected ID: %v", imported.Diagnostics)
			}
		})
	}
	prefix := spbmGlobalsettingsResourceModel{NicknameServerPrefix: types.StringValue("0.0.0.0")}
	prefixState := spbmTestState(t, prefix)
	var validated resource.ValidateConfigResponse
	instance.ValidateConfig(ctx, resource.ValidateConfigRequest{Config: tfsdk.Config(prefixState)}, &validated)
	if !validated.Diagnostics.HasError() {
		t.Fatal("reset alias must fail validation before writing")
	}
}
