// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package ethernet

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"reflect"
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
)

func TestEthernetGlobalResourcesUseStateForUnknown(t *testing.T) {
	ctx := context.Background()
	existingState := tfsdk.State{Raw: tftypes.NewValue(tftypes.Object{}, map[string]tftypes.Value{})}
	for _, instance := range []resource.Resource{NewEthernetPortGlobalResource(), NewEthernetLinkFlapDetectionResource()} {
		var schemaResponse resource.SchemaResponse
		instance.Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
		for name, attribute := range schemaResponse.Schema.Attributes {
			t.Run(fmt.Sprintf("%T/%s", instance, name), func(t *testing.T) {
				var planned, expected attr.Value
				var diagnostics diag.Diagnostics
				modifiers := 0
				switch attribute := attribute.(type) {
				case resourceschema.BoolAttribute:
					modifiers = len(attribute.PlanModifiers)
					request := planmodifier.BoolRequest{ConfigValue: types.BoolNull(), PlanValue: types.BoolUnknown(), StateValue: types.BoolValue(true), State: existingState}
					response := planmodifier.BoolResponse{PlanValue: request.PlanValue}
					for _, modifier := range attribute.PlanModifiers {
						modifier.PlanModifyBool(ctx, request, &response)
						request.PlanValue = response.PlanValue
					}
					planned, expected, diagnostics = response.PlanValue, request.StateValue, response.Diagnostics
				case resourceschema.Int64Attribute:
					modifiers = len(attribute.PlanModifiers)
					request := planmodifier.Int64Request{ConfigValue: types.Int64Null(), PlanValue: types.Int64Unknown(), StateValue: types.Int64Value(60), State: existingState}
					response := planmodifier.Int64Response{PlanValue: request.PlanValue}
					for _, modifier := range attribute.PlanModifiers {
						modifier.PlanModifyInt64(ctx, request, &response)
						request.PlanValue = response.PlanValue
					}
					planned, expected, diagnostics = response.PlanValue, request.StateValue, response.Diagnostics
				case resourceschema.StringAttribute:
					modifiers = len(attribute.PlanModifiers)
					request := planmodifier.StringRequest{ConfigValue: types.StringNull(), PlanValue: types.StringUnknown(), StateValue: types.StringValue("LOW"), State: existingState}
					response := planmodifier.StringResponse{PlanValue: request.PlanValue}
					for _, modifier := range attribute.PlanModifiers {
						modifier.PlanModifyString(ctx, request, &response)
						request.PlanValue = response.PlanValue
					}
					planned, expected, diagnostics = response.PlanValue, request.StateValue, response.Diagnostics
				default:
					t.Fatalf("untested attribute type %T", attribute)
				}
				if !attribute.IsOptional() || !attribute.IsComputed() {
					if modifiers != 0 {
						t.Fatal("operational status must not preserve potentially outdated state")
					}
					return
				}
				if modifiers == 0 || diagnostics.HasError() || !planned.Equal(expected) {
					t.Fatalf("unconfigured attribute planned %s, want prior value %s; diagnostics = %v", planned, expected, diagnostics)
				}
			})
		}
	}
}

func TestEthernetInterfaceUseStateForUnknown(t *testing.T) {
	ctx := context.Background()
	var schemaResponse resource.SchemaResponse
	(&ethernetInterfaceResource{}).Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
	for name, attribute := range schemaResponse.Schema.Attributes {
		if !attribute.IsOptional() || !attribute.IsComputed() {
			continue
		}
		modifiers := 0
		switch attribute := attribute.(type) {
		case resourceschema.BoolAttribute:
			modifiers = len(attribute.PlanModifiers)
		case resourceschema.Int64Attribute:
			modifiers = len(attribute.PlanModifiers)
		case resourceschema.ListAttribute:
			modifiers = len(attribute.PlanModifiers)
		case resourceschema.NumberAttribute:
			modifiers = len(attribute.PlanModifiers)
		case resourceschema.StringAttribute:
			modifiers = len(attribute.PlanModifiers)
		}
		if modifiers == 0 {
			t.Errorf("optional/computed attribute %s must have a state-preserving plan modifier", name)
		}
	}
	existingState := tfsdk.State{Raw: tftypes.NewValue(tftypes.Object{}, map[string]tftypes.Value{})}
	speed, ok := schemaResponse.Schema.Attributes["speed"].(resourceschema.StringAttribute)
	if !ok {
		t.Fatalf("speed must be a string attribute, got %T", schemaResponse.Schema.Attributes["speed"])
	}
	if speed.IsOptional() || speed.IsRequired() || !speed.IsComputed() || len(speed.PlanModifiers) == 0 {
		t.Fatal("speed must be computed-only with a state-preserving plan modifier")
	}
	if !strings.Contains(speed.MarkdownDescription, "fe_ethernet_interface_speed_set") {
		t.Fatal("speed must direct users to the VIM group speed action")
	}
	for _, test := range []struct {
		name         string
		config, plan types.String
		state        tfsdk.State
		expected     types.String
	}{
		{"unconfigured update", types.StringNull(), types.StringUnknown(), existingState, types.StringValue("1G")},
		{"explicit change", types.StringValue("10G"), types.StringValue("10G"), existingState, types.StringValue("10G")},
		{"unknown expression", types.StringUnknown(), types.StringUnknown(), existingState, types.StringUnknown()},
		{"new resource", types.StringNull(), types.StringUnknown(), tfsdk.State{}, types.StringUnknown()},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := planmodifier.StringRequest{ConfigValue: test.config, PlanValue: test.plan, StateValue: types.StringValue("1G"), State: test.state}
			response := planmodifier.StringResponse{PlanValue: test.plan}
			for _, modifier := range speed.PlanModifiers {
				modifier.PlanModifyString(ctx, request, &response)
				request.PlanValue = response.PlanValue
			}
			if response.Diagnostics.HasError() || !response.PlanValue.Equal(test.expected) {
				t.Fatalf("planned speed = %s, want %s; diagnostics = %v", response.PlanValue, test.expected, response.Diagnostics)
			}
		})
	}
	advertisements, ok := schemaResponse.Schema.Attributes["auto_advertisements_list"].(resourceschema.ListAttribute)
	if !ok {
		t.Fatalf("auto_advertisements_list must be a list attribute, got %T", schemaResponse.Schema.Attributes["auto_advertisements_list"])
	}
	priorList := types.ListValueMust(types.StringType, []attr.Value{types.StringValue("1000-FULL"), types.StringValue("100-FULL")})
	request := planmodifier.ListRequest{ConfigValue: types.ListNull(types.StringType), PlanValue: types.ListUnknown(types.StringType), StateValue: priorList, State: existingState}
	response := planmodifier.ListResponse{PlanValue: request.PlanValue}
	for _, modifier := range advertisements.PlanModifiers {
		modifier.PlanModifyList(ctx, request, &response)
		request.PlanValue = response.PlanValue
	}
	if response.Diagnostics.HasError() || !response.PlanValue.Equal(priorList) {
		t.Fatalf("unconfigured advertisements must keep their prior value: %s, diagnostics = %v", response.PlanValue, response.Diagnostics)
	}
}

func TestEthernetInterfaceDestroyLeavesDeviceConfigured(t *testing.T) {
	ctx := context.Background()
	instance := &ethernetInterfaceResource{}
	var schemaResponse resource.SchemaResponse
	instance.Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
	state := tfsdk.State{Schema: schemaResponse.Schema, Raw: ethernetInterfaceTestRaw(t, schemaResponse.Schema.Type(), map[string]any{"port": "1:3", "enabled": false})}
	response := resource.DeleteResponse{State: state}
	instance.Delete(ctx, resource.DeleteRequest{State: state}, &response)
	if response.Diagnostics.HasError() || !response.State.Raw.IsNull() {
		t.Fatalf("destroy must remove state without a configured client: %v", response.Diagnostics)
	}
}

func TestEthernetInterfaceAdvertisements(t *testing.T) {
	for _, test := range []struct {
		name       string
		configured []string
		initial    []string
		device     []string
		wantPatch  bool
	}{
		{"reordered after write", []string{"100-FULL", "10-FULL"}, []string{"1000-FULL"}, []string{"10-FULL", "100-FULL"}, true},
		{"already equivalent", []string{"100-FULL", "10-FULL"}, []string{"10-FULL", "100-FULL"}, []string{"10-FULL", "100-FULL"}, false},
		{"empty after write", []string{}, []string{"1000-FULL"}, []string{"NONE"}, true},
		{"empty already NONE", []string{}, []string{"NONE"}, []string{"NONE"}, false},
		{"NONE already empty", []string{"NONE"}, []string{}, []string{}, false},
	} {
		for _, operation := range []string{"create", "update"} {
			t.Run(test.name+"/"+operation, func(t *testing.T) {
				ctx := context.Background()
				current := test.initial
				patches := 0
				server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
					if request.URL.Path != ethernetInterfacePath+"/1:2" {
						t.Errorf("unexpected path: %s", request.URL.Path)
					}
					switch request.Method {
					case http.MethodGet:
						_ = json.NewEncoder(writer).Encode(map[string]any{"autoAdvertisementsList": current, "autoNegotiationEnabled": true})
					case http.MethodPatch:
						patches++
						var body map[string]any
						if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
							t.Error(err)
						}
						if got, want := ethernetInterfaceTestJSON(t, body), ethernetInterfaceTestJSON(t, map[string]any{"autoAdvertisementsList": test.configured}); got != want {
							t.Errorf("PATCH body = %s, want %s", got, want)
						}
						current = test.device
						writer.WriteHeader(http.StatusNoContent)
					default:
						t.Errorf("unexpected method: %s", request.Method)
					}
				}))
				defer server.Close()
				instance := &ethernetInterfaceResource{client: client.New(server.URL, "", "", false)}
				var schemaResponse resource.SchemaResponse
				instance.Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
				plan := tfsdk.Plan{Schema: schemaResponse.Schema, Raw: ethernetInterfaceTestRaw(t, schemaResponse.Schema.Type(), map[string]any{
					"port": "1:2", "auto_negotiation_enabled": true, "auto_advertisements_list": test.configured,
				})}
				state := tfsdk.State{Schema: schemaResponse.Schema, Raw: plan.Raw}
				var diagnostics diag.Diagnostics
				if operation == "create" {
					response := resource.CreateResponse{State: state}
					instance.Create(ctx, resource.CreateRequest{Plan: plan}, &response)
					state, diagnostics = response.State, response.Diagnostics
				} else {
					response := resource.UpdateResponse{State: state}
					instance.Update(ctx, resource.UpdateRequest{Plan: plan, State: state}, &response)
					state, diagnostics = response.State, response.Diagnostics
				}
				if diagnostics.HasError() || patches != map[bool]int{false: 0, true: 1}[test.wantPatch] {
					t.Fatalf("diagnostics = %v, patches = %d, want patch %t", diagnostics, patches, test.wantPatch)
				}
				var expected types.List
				if diagnostics := plan.GetAttribute(ctx, path.Root("auto_advertisements_list"), &expected); diagnostics.HasError() {
					t.Fatal(diagnostics)
				}
				for refresh := 0; refresh < 2; refresh++ {
					var actual types.List
					if diagnostics := state.GetAttribute(ctx, path.Root("auto_advertisements_list"), &actual); diagnostics.HasError() {
						t.Fatal(diagnostics)
					}
					if !actual.Equal(expected) {
						t.Fatalf("state advertisements = %s, want planned value %s", actual, expected)
					}
					response := resource.ReadResponse{State: state}
					instance.Read(ctx, resource.ReadRequest{State: state}, &response)
					if response.Diagnostics.HasError() {
						t.Fatal(response.Diagnostics)
					}
					state = response.State
				}
				current = []string{"10000-FULL"}
				response := resource.ReadResponse{State: state}
				instance.Read(ctx, resource.ReadRequest{State: state}, &response)
				if response.Diagnostics.HasError() {
					t.Fatal(response.Diagnostics)
				}
				var drift types.List
				if diagnostics := response.State.GetAttribute(ctx, path.Root("auto_advertisements_list"), &drift); diagnostics.HasError() {
					t.Fatal(diagnostics)
				}
				if !drift.Equal(types.ListValueMust(types.StringType, []attr.Value{types.StringValue("10000-FULL")})) {
					t.Fatalf("real capability drift must not be hidden: %s", drift)
				}
			})
		}
	}
}

func TestEthernetInterfaceAdoption(t *testing.T) {
	for _, test := range []struct {
		name     string
		status   int
		readOnly bool
	}{
		{"matching", http.StatusOK, false},
		{"read-only", http.StatusOK, true},
		{"missing", http.StatusNotFound, false},
		{"failed read", http.StatusInternalServerError, false},
	} {
		for _, operation := range []string{"create", "update"} {
			t.Run(test.name+"/"+operation, func(t *testing.T) {
				ctx := context.Background()
				requests := 0
				server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
					requests++
					if request.Method != http.MethodGet || request.URL.Path != ethernetInterfacePath+"/1:3" {
						t.Errorf("adoption must only read the existing port: %s %s", request.Method, request.URL.Path)
					}
					writer.WriteHeader(test.status)
					fmt.Fprint(writer, `{"enabled":false,"description":"existing port"}`)
				}))
				defer server.Close()
				instance := &ethernetInterfaceResource{client: client.New(server.URL, "", "", false)}
				var schemaResponse resource.SchemaResponse
				instance.Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
				values := map[string]any{"port": "1:3"}
				if !test.readOnly {
					values["enabled"] = false
				}
				plan := tfsdk.Plan{Schema: schemaResponse.Schema, Raw: ethernetInterfaceTestRaw(t, schemaResponse.Schema.Type(), values)}
				state := tfsdk.State{Schema: schemaResponse.Schema, Raw: plan.Raw}
				var diagnostics diag.Diagnostics
				if operation == "create" {
					response := resource.CreateResponse{State: tfsdk.State{Schema: schemaResponse.Schema}}
					instance.Create(ctx, resource.CreateRequest{Plan: plan}, &response)
					diagnostics, state = response.Diagnostics, response.State
				} else {
					response := resource.UpdateResponse{State: state}
					instance.Update(ctx, resource.UpdateRequest{Plan: plan, State: state}, &response)
					diagnostics, state = response.Diagnostics, response.State
				}
				if diagnostics.HasError() != (test.status != http.StatusOK) || requests != 1 {
					t.Fatalf("diagnostics = %v, requests = %d", diagnostics, requests)
				}
				if diagnostics.HasError() {
					return
				}
				var model ethernetInterfaceResourceModel
				if stateDiagnostics := state.Get(ctx, &model); stateDiagnostics.HasError() {
					t.Fatal(stateDiagnostics)
				}
				if model.Port.ValueString() != "1:3" || model.Description.ValueString() != "existing port" || !model.Enabled.Equal(types.BoolValue(false)) {
					t.Fatalf("existing port not adopted: %v", model)
				}
				response := resource.DeleteResponse{State: state}
				instance.Delete(ctx, resource.DeleteRequest{State: state}, &response)
				if response.Diagnostics.HasError() || !response.State.Raw.IsNull() || requests != 1 {
					t.Fatal("destroy must remove state without contacting the device")
				}
			})
		}
	}
}

func TestEthernetInterfaceNativeVLANWrite(t *testing.T) {
	for _, test := range []struct {
		name       string
		failure    string
		nativeVLAN bool
		wantError  bool
	}{
		{"applied", "", true, false},
		{"tagged member", "tagged", true, false},
		{"unchanged VLAN", "unchanged", true, false},
		{"preserved zero VLAN", "preserved zero", true, false},
		{"not a member", "membership", true, true},
		{"VLAN missing", "vlan missing", true, true},
		{"VLAN lookup failed", "vlan read", true, true},
		{"VLAN response malformed", "vlan malformed", true, true},
		{"PATCH rejected", "patch", true, true},
		{"read-back failed", "read", true, true},
		{"initial read failed", "initial", true, true},
		{"unrelated failure without native VLAN", "patch", false, true},
	} {
		for _, operation := range []string{"create", "update"} {
			t.Run(test.name+"/"+operation, func(t *testing.T) {
				ctx := context.Background()
				patched := false
				server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
					if request.URL.Path == "/v0/configuration/vlan/101" {
						if !test.nativeVLAN || test.failure == "unchanged" || test.failure == "preserved zero" || request.Method != http.MethodGet || patched {
							t.Errorf("unexpected VLAN lookup: %s %s, patched=%v", request.Method, request.URL.Path, patched)
						}
						switch test.failure {
						case "membership":
							fmt.Fprint(writer, `{"taggedInterfaces":[{"interfaceName":"1:30","interfaceType":"PORT"}],"untaggedInterfaces":[]}`)
						case "vlan missing":
							writer.WriteHeader(http.StatusNotFound)
						case "vlan read":
							writer.WriteHeader(http.StatusBadRequest)
							fmt.Fprint(writer, `{"errorMessage":"cannot read VLAN"}`)
						case "vlan malformed":
							fmt.Fprint(writer, `{"taggedInterfaces":`)
						case "tagged":
							fmt.Fprint(writer, `{"taggedInterfaces":[{"interfaceName":"1:3","interfaceType":"PORT"}]}`)
						default:
							fmt.Fprint(writer, `{"untaggedInterfaces":[{"interfaceName":"1:3","interfaceType":"PORT"}]}`)
						}
						return
					}
					if request.URL.Path != ethernetInterfacePath+"/1:3" {
						t.Errorf("unexpected path: %s", request.URL.Path)
					}
					if request.Method == http.MethodPatch {
						patched = true
						if test.failure == "unchanged" || test.failure == "preserved zero" {
							var body map[string]any
							if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
								t.Error(err)
							}
							if _, present := body["nativeVlan"]; present {
								t.Error("unchanged native VLAN must not be sent in PATCH")
							}
						}
						if test.failure == "patch" {
							writer.WriteHeader(http.StatusBadRequest)
							fmt.Fprint(writer, `{"errorMessage":"device refused configuration"}`)
							return
						}
						writer.WriteHeader(http.StatusNoContent)
						return
					}
					if request.Method != http.MethodGet {
						t.Errorf("unexpected method: %s", request.Method)
					}
					if test.failure == "initial" || (patched && test.failure == "read") {
						writer.WriteHeader(http.StatusInternalServerError)
						fmt.Fprint(writer, `{"errorMessage":"cannot read interface"}`)
						return
					}
					if patched && test.failure == "preserved zero" {
						fmt.Fprint(writer, `{"nativeVlan":0,"portMode":true,"description":"updated port"}`)
						return
					}
					if !patched && test.failure == "unchanged" {
						fmt.Fprint(writer, `{"nativeVlan":101,"portMode":true,"description":"old port"}`)
						return
					}
					if patched {
						fmt.Fprint(writer, `{"nativeVlan":101,"portMode":true,"description":"updated port"}`)
						return
					}
					fmt.Fprint(writer, `{"nativeVlan":0,"portMode":true,"description":"old port"}`)
				}))
				defer server.Close()
				instance := &ethernetInterfaceResource{client: client.New(server.URL, "", "", false)}
				var schemaResponse resource.SchemaResponse
				instance.Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
				values := map[string]any{"port": "1:3", "port_mode": true, "description": "updated port"}
				if test.nativeVLAN {
					values["native_vlan"] = 101
				}
				if test.failure == "preserved zero" {
					values["native_vlan"] = 0
				}
				plan := tfsdk.Plan{Schema: schemaResponse.Schema, Raw: ethernetInterfaceTestRaw(t, schemaResponse.Schema.Type(), values)}
				var diagnostics diag.Diagnostics
				if operation == "create" {
					response := resource.CreateResponse{State: tfsdk.State{Schema: schemaResponse.Schema}}
					instance.Create(ctx, resource.CreateRequest{Plan: plan}, &response)
					diagnostics = response.Diagnostics
				} else {
					state := tfsdk.State{Schema: schemaResponse.Schema, Raw: plan.Raw}
					response := resource.UpdateResponse{State: state}
					instance.Update(ctx, resource.UpdateRequest{Plan: plan, State: state}, &response)
					diagnostics = response.Diagnostics
				}
				if diagnostics.HasError() != test.wantError {
					t.Fatalf("diagnostics = %v, want error %v", diagnostics, test.wantError)
				}
				hasHint, hasDeviceError := false, false
				for _, diagnostic := range diagnostics {
					if diagnostic.Summary() == "Check native VLAN prerequisites" {
						attributeDiagnostic, ok := diagnostic.(diag.DiagnosticWithPath)
						if !ok || !attributeDiagnostic.Path().Equal(path.Root("native_vlan")) ||
							!strings.Contains(diagnostic.Detail(), "VLAN must exist") || !strings.Contains(diagnostic.Detail(), "port must be a member") {
							t.Fatalf("missing attribute-specific prerequisites: %v", diagnostic)
						}
						hasHint = true
					}
					hasDeviceError = hasDeviceError || strings.Contains(diagnostic.Detail(), "device refused configuration")
				}
				preflightFailure := test.failure == "membership" || strings.HasPrefix(test.failure, "vlan ")
				if hasHint != preflightFailure {
					t.Fatalf("unexpected VLAN hint: %v", diagnostics)
				}
				if preflightFailure && patched {
					t.Fatal("VLAN prerequisite failure must prevent the Ethernet PATCH")
				}
				if test.failure == "patch" && !hasDeviceError {
					t.Fatalf("device error must be preserved: %v", diagnostics)
				}
			})
		}
	}
}

func TestEthernetInterfaceVIMSpeedPayload(t *testing.T) {
	for _, test := range []struct {
		name, currentSpeed, speed, description string
		wantBody                               map[string]any
	}{
		{"speed drift is read-only", "1G", "10G", "old", nil},
		{"description only", "10G", "10G", "new", map[string]any{"description": "new"}},
		{"speed drift with description change", "1G", "10G", "new", map[string]any{"description": "new"}},
		{"unchanged", "10G", "10G", "old", nil},
		{"AUTO speed is read-only", "10G", "AUTO", "old", nil},
	} {
		for _, operation := range []string{"create", "update"} {
			t.Run(test.name+"/"+operation, func(t *testing.T) {
				ctx := context.Background()
				patches := 0
				current := map[string]any{"speed": test.currentSpeed, "description": "old"}
				server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
					if request.Method == http.MethodGet {
						fmt.Fprint(writer, ethernetInterfaceTestJSON(t, current))
						return
					}
					if request.Method != http.MethodPatch || request.URL.Path != "/v0/configuration/ports/1:3" {
						t.Errorf("unexpected request: %s %s", request.Method, request.URL)
					}
					patches++
					var body map[string]any
					if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					if !reflect.DeepEqual(body, test.wantBody) {
						t.Errorf("body = %v, want %v", body, test.wantBody)
					}
					for name, value := range body {
						current[name] = value
					}
					writer.WriteHeader(http.StatusNoContent)
				}))
				defer server.Close()
				instance := &ethernetInterfaceResource{client: client.New(server.URL, "", "", false)}
				var schemaResponse resource.SchemaResponse
				instance.Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
				if _, present := schemaResponse.Schema.Attributes["vim_group_speed_only"]; present {
					t.Fatal("VIM speed scope must not be exposed by the resource")
				}
				plan := tfsdk.Plan{Schema: schemaResponse.Schema, Raw: ethernetInterfaceTestRaw(t, schemaResponse.Schema.Type(), map[string]any{"port": "1:3", "speed": test.speed, "description": test.description})}
				var state tfsdk.State
				if operation == "create" {
					response := resource.CreateResponse{State: tfsdk.State{Schema: schemaResponse.Schema}}
					instance.Create(ctx, resource.CreateRequest{Plan: plan}, &response)
					if response.Diagnostics.HasError() {
						t.Fatal(response.Diagnostics)
					}
					state = response.State
				} else {
					prior := tfsdk.State{Schema: schemaResponse.Schema, Raw: ethernetInterfaceTestRaw(t, schemaResponse.Schema.Type(), map[string]any{"port": "1:3", "speed": test.currentSpeed, "description": "old"})}
					response := resource.UpdateResponse{State: prior}
					instance.Update(ctx, resource.UpdateRequest{Plan: plan, State: prior}, &response)
					if response.Diagnostics.HasError() {
						t.Fatal(response.Diagnostics)
					}
					state = response.State
				}
				var model ethernetInterfaceResourceModel
				if diagnostics := state.Get(ctx, &model); diagnostics.HasError() {
					t.Fatal(diagnostics)
				}
				if !model.Speed.Equal(types.StringValue(test.currentSpeed)) {
					t.Fatalf("speed must reflect the device without being written, got %s", model.Speed)
				}
				wantPatches := 0
				if test.wantBody != nil {
					wantPatches = 1
				}
				if patches != wantPatches {
					t.Fatalf("patches = %d, want %d", patches, wantPatches)
				}
			})
		}
	}
}

func TestEthernetInterfaceResourceLifecycle(t *testing.T) {
	test := struct {
		name                string
		factory             func() resource.Resource
		readPath, writePath string
		plan, body          map[string]any
	}{
		name: "interface", factory: NewEthernetInterfaceResource,
		readPath: "/v0/configuration/ports/1:3", writePath: "/v0/configuration/ports/1:3",
		plan: map[string]any{"port": "1:3", "enabled": false, "description": "", "debounce_timer": 0, "auto_advertisements_list": []string{"1000-FULL"}},
		body: map[string]any{"enabled": false, "description": "", "debounceTimer": 0, "autoAdvertisementsList": []string{"1000-FULL"}},
	}

	for _, version := range []string{"9.3.1", "9.4.1"} {
		t.Run(test.name+"/"+version, func(t *testing.T) {
			ctx := context.Background()
			instance := test.factory()
			var schemaResponse resource.SchemaResponse
			instance.Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
			generatedSchema := schemaResponse.Schema
			if diagnostics := generatedSchema.ValidateImplementation(ctx); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			current := make(map[string]any)
			if test.name == "global" {
				current["flowControlModeOperStatus"] = true
			}
			if version == "9.4.1" {
				current["portLockedForConfigChange"] = false
				current["globalPortLockedForConfigChange"] = false
				current["advancedFeatureBandwidthReservationStatus"] = "LOW"
			}
			missing, failWrite := false, false
			patches := 0
			var requests []string
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				requests = append(requests, request.Method+" "+request.URL.Path)
				if request.URL.RawQuery != "" {
					t.Errorf("unexpected query: %s", request.URL.RawQuery)
				}
				writer.Header().Set("Content-Type", "application/json")
				if request.Method == http.MethodGet {
					if request.URL.Path != test.readPath {
						t.Errorf("GET path = %s", request.URL.Path)
					}
					if missing {
						writer.WriteHeader(http.StatusNotFound)
						return
					}
					fmt.Fprint(writer, ethernetInterfaceTestJSON(t, current))
					return
				}
				if request.Method != http.MethodPatch || request.URL.Path != test.writePath {
					t.Errorf("unexpected write %s %s", request.Method, request.URL.Path)
				}
				var body map[string]any
				if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				patches++
				want := test.body
				if ethernetInterfaceTestJSON(t, body) != ethernetInterfaceTestJSON(t, want) {
					t.Errorf("body = %s, want %s", ethernetInterfaceTestJSON(t, body), ethernetInterfaceTestJSON(t, want))
				}
				if failWrite {
					writer.WriteHeader(http.StatusBadRequest)
					fmt.Fprint(writer, `{"errorMessage":"write failed"}`)
					return
				}
				for name, value := range body {
					current[name] = value
				}
				delete(current, "vimGroupSpeedOnly")
				writer.WriteHeader(http.StatusNoContent)
			}))
			defer server.Close()
			var configureResponse resource.ConfigureResponse
			configurable, ok := instance.(resource.ResourceWithConfigure)
			if !ok {
				t.Fatalf("%T does not implement resource.ResourceWithConfigure", instance)
			}
			configurable.Configure(ctx, resource.ConfigureRequest{ProviderData: client.New(server.URL, "", "", false)}, &configureResponse)
			if configureResponse.Diagnostics.HasError() {
				t.Fatal(configureResponse.Diagnostics)
			}
			plan := tfsdk.Plan{Schema: generatedSchema, Raw: ethernetInterfaceTestRaw(t, generatedSchema.Type(), test.plan)}
			createResponse := resource.CreateResponse{State: tfsdk.State{Schema: generatedSchema}}
			instance.Create(ctx, resource.CreateRequest{Plan: plan}, &createResponse)
			if createResponse.Diagnostics.HasError() {
				t.Fatal(createResponse.Diagnostics)
			}
			if len(requests) != 3 || requests[0] != "GET "+test.readPath || requests[1] != "PATCH "+test.writePath || requests[2] != "GET "+test.readPath {
				t.Fatalf("requests = %v", requests)
			}
			for name, want := range test.plan {
				got := createResponse.State.Raw
				var object map[string]tftypes.Value
				if err := got.As(&object); err != nil {
					t.Fatal(err)
				}
				wantValue := ethernetInterfaceTestRaw(t, generatedSchema.Type(), test.plan)
				var wanted map[string]tftypes.Value
				if err := wantValue.As(&wanted); err != nil {
					t.Fatal(err)
				}
				if !object[name].Equal(wanted[name]) {
					t.Errorf("state %s did not preserve %v", name, want)
				}
			}
			updateResponse := resource.UpdateResponse{State: createResponse.State}
			instance.Update(ctx, resource.UpdateRequest{Plan: plan, State: createResponse.State}, &updateResponse)
			if updateResponse.Diagnostics.HasError() {
				t.Fatal(updateResponse.Diagnostics)
			}
			if patches != 1 {
				t.Fatalf("unchanged update must not PATCH: got %d patches", patches)
			}
			readResponse := resource.ReadResponse{State: updateResponse.State}
			instance.Read(ctx, resource.ReadRequest{State: updateResponse.State}, &readResponse)
			if readResponse.Diagnostics.HasError() {
				t.Fatal(readResponse.Diagnostics)
			}
			for _, state := range []tfsdk.State{updateResponse.State, readResponse.State} {
				var model ethernetInterfaceResourceModel
				if diagnostics := state.Get(ctx, &model); diagnostics.HasError() {
					t.Fatal(diagnostics)
				}
			}
			requestCount := len(requests)
			configured := ethernetInterfaceTestJSON(t, current)
			deleteResponse := resource.DeleteResponse{State: readResponse.State}
			instance.Delete(ctx, resource.DeleteRequest{State: readResponse.State}, &deleteResponse)
			if deleteResponse.Diagnostics.HasError() || !deleteResponse.State.Raw.IsNull() || len(requests) != requestCount || ethernetInterfaceTestJSON(t, current) != configured {
				t.Fatal("destroy must remove state and leave the device unchanged")
			}
			failWrite = true
			for name := range test.body {
				delete(current, name)
			}
			var failedUpdate resource.UpdateResponse
			instance.Update(ctx, resource.UpdateRequest{Plan: plan, State: readResponse.State}, &failedUpdate)
			if !failedUpdate.Diagnostics.HasError() {
				t.Fatal("failed modification must report an error")
			}
			missing = true
			instance.Read(ctx, resource.ReadRequest{State: readResponse.State}, &readResponse)
			if readResponse.Diagnostics.HasError() || !readResponse.State.Raw.IsNull() {
				t.Fatalf("404 must remove state: %v", readResponse.Diagnostics)
			}
		})
	}
}

func TestEthernetInterfaceResourceOpenapiVersion(t *testing.T) {
	test := struct {
		name, endpoint, attribute, apiAttribute string
		factory                                 func() resource.Resource
	}{"interface", ethernetInterfacePath + "/1:3", "port_locked_for_config_change", "portLockedForConfigChange", NewEthernetInterfaceResource}

	for _, version := range []string{"0.1.9.9", "0.1.13.0", "0.1.13.1", "0.1.14.0", "0.1.14.1", "0.1.14.7", "0.1.100.0"} {
		for _, operation := range []string{"create", "update", "read", "omitted"} {
			for _, locked := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/%s/%t", test.name, version, operation, locked), func(t *testing.T) {
					ctx := context.Background()
					var patchBody map[string]any
					var logins, discoveries int
					server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
						if request.URL.Path == "/v0/operation/auth-token/:generate" {
							logins++
							fmt.Fprint(writer, `{"token":"ethernet-token"}`)
							return
						}
						if request.Header.Get("X-Auth-Token") != "ethernet-token" {
							t.Error("request missing login token")
						}
						if request.URL.Path == "/v0/state/openapi" {
							discoveries++
							fmt.Fprintf(writer, `{"application":%q}`, version)
							return
						}
						if request.URL.Path == "/v0/state/system" {
							fmt.Fprint(writer, `{"sysName":"7520-48YE-8CE-FabricEngine"}`)
							return
						}
						if request.URL.Path != test.endpoint {
							t.Errorf("unexpected endpoint: %s", request.URL.Path)
						}
						if request.Method == http.MethodPatch {
							if err := json.NewDecoder(request.Body).Decode(&patchBody); err != nil {
								t.Error(err)
							}
							writer.WriteHeader(http.StatusNoContent)
							return
						}
						currentLock := locked
						if patchBody == nil && (operation == "create" || operation == "update") {
							currentLock = !locked
						}
						fmt.Fprint(writer, ethernetInterfaceTestJSON(t, map[string]any{
							test.apiAttribute: currentLock, "enabled": false, "flowControlMode": false,
							"advancedFeatureBandwidthReservationStatus": "HIGH",
						}))
					}))
					defer server.Close()
					instance := test.factory()
					var schemaResponse resource.SchemaResponse
					instance.Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
					resourceSchema := schemaResponse.Schema
					var configureResponse resource.ConfigureResponse
					configurable, ok := instance.(resource.ResourceWithConfigure)
					if !ok {
						t.Fatalf("%T does not implement resource.ResourceWithConfigure", instance)
					}
					configurable.Configure(ctx, resource.ConfigureRequest{ProviderData: client.New(server.URL, "user", "password", false)}, &configureResponse)
					if configureResponse.Diagnostics.HasError() {
						t.Fatal(configureResponse.Diagnostics)
					}
					values := map[string]any{test.attribute: locked}
					if test.name == "interface" {
						values["port"], values["enabled"] = "1:3", false
					} else {
						values["flow_control_mode"] = false
					}
					if operation == "omitted" {
						delete(values, test.attribute)
					}
					plan := tfsdk.Plan{Schema: resourceSchema, Raw: ethernetInterfaceTestRaw(t, resourceSchema.Type(), values)}
					state := tfsdk.State{Schema: resourceSchema, Raw: plan.Raw}
					var diagnostics diag.Diagnostics
					switch operation {
					case "create", "omitted":
						response := resource.CreateResponse{State: tfsdk.State{Schema: resourceSchema}}
						instance.Create(ctx, resource.CreateRequest{Plan: plan}, &response)
						diagnostics, state = response.Diagnostics, response.State
					case "update":
						response := resource.UpdateResponse{State: state}
						instance.Update(ctx, resource.UpdateRequest{Plan: plan, State: state}, &response)
						diagnostics, state = response.Diagnostics, response.State
					case "read":
						response := resource.ReadResponse{State: state}
						instance.Read(ctx, resource.ReadRequest{State: state}, &response)
						diagnostics, state = response.Diagnostics, response.State
					}
					lockSupported := version == "0.1.14.1" || version == "0.1.14.7" || version == "0.1.100.0"
					wantError := !lockSupported && (operation == "create" || operation == "update")
					if diagnostics.HasError() != wantError {
						t.Fatalf("diagnostics = %v, want error %t", diagnostics, wantError)
					}
					if logins != 1 || discoveries != 1 {
						t.Fatalf("logins = %d, discoveries = %d, want one each", logins, discoveries)
					}
					if wantError {
						if patchBody != nil || len(diagnostics.Errors()) != 1 || !strings.Contains(diagnostics.Errors()[0].Detail(), "0.1.14.1") || !strings.Contains(diagnostics.Errors()[0].Detail(), version) {
							t.Fatalf("expected version diagnostic without PATCH: %v, body %v", diagnostics, patchBody)
						}
						return
					}
					var lockState types.Bool
					if stateDiagnostics := state.GetAttribute(ctx, path.Root(test.attribute), &lockState); stateDiagnostics.HasError() {
						t.Fatal(stateDiagnostics)
					}
					if lockState.IsUnknown() || lockState.IsNull() == lockSupported || (lockSupported && lockState.ValueBool() != locked) {
						t.Fatalf("unexpected lock state: %v", lockState)
					}
					if operation != "read" {
						value, present := patchBody[test.apiAttribute]
						if operation == "omitted" && present || operation != "omitted" && (!present || value != locked) {
							t.Fatalf("unexpected lock PATCH: %v", patchBody)
						}
					}
					if test.name == "global" {
						var status types.String
						if stateDiagnostics := state.GetAttribute(ctx, path.Root("advanced_feature_bandwidth_reservation_status"), &status); stateDiagnostics.HasError() {
							t.Fatal(stateDiagnostics)
						}
						statusSupported := version != "0.1.9.9" && version != "0.1.13.0"
						if status.IsUnknown() || status.IsNull() == statusSupported || (statusSupported && status.ValueString() != "HIGH") {
							t.Fatalf("unexpected reservation status: %v", status)
						}
						if _, present := patchBody["advancedFeatureBandwidthReservationStatus"]; present {
							t.Fatal("read-only reservation status included in PATCH")
						}
					}
				})
			}
		}
	}
}

func TestEthernetInterfaceRequestConversion(t *testing.T) {
	ctx := context.Background()
	instance := &ethernetInterfaceResource{}
	var schemaResponse resource.SchemaResponse
	instance.Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
	if _, present := schemaResponse.Schema.Attributes["partition"]; present {
		t.Fatal("partition must not be exposed by the resource")
	}
	model := ethernetInterfaceResourceModel{
		Enabled: types.BoolValue(false), DebounceTimer: types.NumberValue(big.NewFloat(0)), Description: types.StringValue(""),
		AutoAdvertisementsList: types.ListValueMust(types.StringType, []attr.Value{}),
		Speed:                  types.StringUnknown(), Duplex: types.StringNull(),
	}
	body, diagnostics := (&ethernetInterfaceResource{}).requestBody(ctx, &model)
	if diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	want := map[string]any{"enabled": false, "debounceTimer": int64(0), "description": "", "autoAdvertisementsList": []any{}}
	if !reflect.DeepEqual(body, want) {
		t.Fatalf("body = %#v, want %#v", body, want)
	}

	model.AutoAdvertisementsList = types.ListValueMust(types.StringType, []attr.Value{types.StringUnknown()})
	if _, diagnostics := (&ethernetInterfaceResource{}).requestBody(ctx, &model); !diagnostics.HasError() {
		t.Fatal("unknown list elements must not be silently dropped")
	}
}

func TestEthernetInterfaceImportPortValidation(t *testing.T) {
	ctx := context.Background()
	instance := &ethernetInterfaceResource{}
	var schemaResponse resource.SchemaResponse
	instance.Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
	for _, test := range []struct {
		id      string
		wantErr bool
	}{
		{id: "1:2"},
		{id: "1:2:1"},
		{id: "ge1"},
		{id: "mgmt"},
		{id: "1/2", wantErr: true},
		{id: "", wantErr: true},
		{id: " ", wantErr: true},
		{id: " 1:2", wantErr: true},
		{id: "1:2 ", wantErr: true},
		{id: "1", wantErr: true},
		{id: "1234:2", wantErr: true},
		{id: "1:2/extra", wantErr: true},
	} {
		t.Run(test.id, func(t *testing.T) {
			response := resource.ImportStateResponse{State: tfsdk.State{Schema: schemaResponse.Schema, Raw: ethernetInterfaceTestRaw(t, schemaResponse.Schema.Type(), map[string]any{})}}
			original := response.State.Raw
			instance.ImportState(ctx, resource.ImportStateRequest{ID: test.id}, &response)
			if response.Diagnostics.HasError() != test.wantErr {
				t.Fatalf("diagnostics = %v, want error %v", response.Diagnostics, test.wantErr)
			}
			if test.wantErr {
				if !response.State.Raw.Equal(original) {
					t.Fatal("invalid import ID changed state")
				}
				if !strings.Contains(response.Diagnostics[0].Detail(), "use 1:2, not 1/2") {
					t.Fatalf("missing port format guidance: %v", response.Diagnostics)
				}
				return
			}
			var port types.String
			if diagnostics := response.State.GetAttribute(ctx, path.Root("port"), &port); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			if port.ValueString() != test.id {
				t.Fatalf("port = %q, want %q", port.ValueString(), test.id)
			}
		})
	}
}

func TestEthernetImportAndEscaping(t *testing.T) {
	ctx := context.Background()
	instance := &ethernetInterfaceResource{}
	var schemaResponse resource.SchemaResponse
	instance.Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
	response := resource.ImportStateResponse{State: tfsdk.State{Schema: schemaResponse.Schema, Raw: ethernetInterfaceTestRaw(t, schemaResponse.Schema.Type(), map[string]any{})}}
	instance.ImportState(ctx, resource.ImportStateRequest{ID: "1:3"}, &response)
	if response.Diagnostics.HasError() {
		t.Fatal(response.Diagnostics)
	}
	var port types.String
	if diagnostics := response.State.GetAttribute(ctx, path.Root("port"), &port); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	if port.ValueString() != "1:3" {
		t.Fatal(port)
	}
	model := ethernetInterfaceResourceModel{Port: types.StringValue("1:3/extra?query=bad")}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.EscapedPath() != "/v0/configuration/ports/1:3%2Fextra%3Fquery=bad" || request.URL.RawQuery != "" {
			t.Errorf("identifier was not escaped: %s", request.URL)
		}
		fmt.Fprint(writer, `{}`)
	}))
	defer server.Close()
	instance.client = client.New(server.URL, "", "", false)
	var diagnostics resource.ConfigureResponse
	endpoint := ethernetPortPath(model.Port, &diagnostics.Diagnostics)
	if err := instance.read(ctx, endpoint, &model); err != nil {
		t.Fatal(err)
	}
}

// TestEthernetInterfacePortIsRequired checks that port, the port in the request
// path, is required and that changing it replaces the resource.
func TestEthernetInterfacePortIsRequired(t *testing.T) {
	var response resource.SchemaResponse
	(&ethernetInterfaceResource{}).Schema(context.Background(), resource.SchemaRequest{}, &response)
	port, ok := response.Schema.Attributes["port"].(resourceschema.StringAttribute)
	if !ok {
		t.Fatalf("port is %T, want a string attribute", response.Schema.Attributes["port"])
	}
	if !port.Required || port.Optional || port.Computed {
		t.Fatalf("port: Required=%v Optional=%v Computed=%v, want only Required", port.Required, port.Optional, port.Computed)
	}
	if len(port.Validators) == 0 {
		t.Fatal("the generated port name validator was lost")
	}
	var request planmodifier.StringRequest
	request.StateValue, request.PlanValue = types.StringValue("1:3"), types.StringValue("1:4")
	request.State.Raw = tftypes.NewValue(tftypes.Object{}, map[string]tftypes.Value{})
	request.Plan.Raw = tftypes.NewValue(tftypes.Object{}, map[string]tftypes.Value{})
	replaced := false
	for _, modifier := range port.PlanModifiers {
		var modifierResponse planmodifier.StringResponse
		modifier.PlanModifyString(context.Background(), request, &modifierResponse)
		replaced = replaced || modifierResponse.RequiresReplace
	}
	if !replaced {
		t.Fatal("changing port must replace the resource")
	}
}

func TestEthernetInterfaceDescriptionLength(t *testing.T) {
	ctx := context.Background()
	var schemaResponse resource.SchemaResponse
	(&ethernetInterfaceResource{}).Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
	description, ok := schemaResponse.Schema.Attributes["description"].(resourceschema.StringAttribute)
	if !ok || len(description.Validators) == 0 {
		t.Fatal("description must have string validators")
	}
	for _, test := range []struct {
		name      string
		value     types.String
		wantError bool
	}{
		{"empty", types.StringValue(""), false},
		{"maximum", types.StringValue(strings.Repeat("a", 64)), false},
		{"too long", types.StringValue(strings.Repeat("a", 65)), true},
		{"generated maximum", types.StringValue(strings.Repeat("a", 255)), true},
		{"null", types.StringNull(), false},
		{"unknown", types.StringUnknown(), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			var diagnostics diag.Diagnostics
			for _, stringValidator := range description.Validators {
				var response validator.StringResponse
				stringValidator.ValidateString(ctx, validator.StringRequest{
					Path: path.Root("description"), ConfigValue: test.value,
				}, &response)
				diagnostics.Append(response.Diagnostics...)
			}
			if diagnostics.HasError() != test.wantError {
				t.Fatalf("diagnostics = %v, want error %t", diagnostics, test.wantError)
			}
		})
	}
}

func TestEthernetInterfaceDebounceTimerConfig(t *testing.T) {
	for _, test := range []struct {
		name       string
		value      any
		wantDetail string
	}{
		{"fractional", 1.5, "whole number"},
		{"negative fractional", -1.5, "whole number"},
		{"small fraction", 1.0000000000000002, "whole number"},
		{"negative", -1, "between 0 and 300000"},
		{"above maximum", 300001, "between 0 and 300000"},
		{"integer overflow", big.NewFloat(1e30), "between 0 and 300000"},
		{"whole number", 1, ""},
		{"whole decimal", 1.0, ""},
		{"zero", 0, ""},
		{"maximum", 300000, ""},
		{"null", nil, ""},
		{"unknown", tftypes.UnknownValue, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			instance := &ethernetInterfaceResource{}
			var schemaResponse resource.SchemaResponse
			instance.Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
			raw := ethernetInterfaceTestRaw(t, schemaResponse.Schema.Type(), map[string]any{"port": "1:2"})
			var attributes map[string]tftypes.Value
			if err := raw.As(&attributes); err != nil {
				t.Fatal(err)
			}
			attributes["debounce_timer"] = tftypes.NewValue(tftypes.Number, test.value)
			config := tfsdk.Config{Schema: schemaResponse.Schema, Raw: tftypes.NewValue(raw.Type(), attributes)}
			var timer types.Number
			if diagnostics := config.GetAttribute(ctx, path.Root("debounce_timer"), &timer); diagnostics.HasError() {
				t.Fatalf("schema must decode numeric input without conversion errors: %v", diagnostics)
			}
			var response resource.ValidateConfigResponse
			instance.ValidateConfig(ctx, resource.ValidateConfigRequest{Config: config}, &response)
			wantError := test.wantDetail != ""
			if response.Diagnostics.HasError() != wantError {
				t.Fatalf("diagnostics = %v, want error %t", response.Diagnostics, wantError)
			}
			if wantError {
				if len(response.Diagnostics) != 1 {
					t.Fatalf("expected one validation error: %v", response.Diagnostics)
				}
				diagnostic, ok := response.Diagnostics[0].(diag.DiagnosticWithPath)
				if !ok || !diagnostic.Path().Equal(path.Root("debounce_timer")) || diagnostic.Summary() != "Invalid debounce timer" || !strings.Contains(diagnostic.Detail(), test.wantDetail) {
					t.Fatalf("expected a debounce_timer validation error containing %q: %v", test.wantDetail, response.Diagnostics)
				}
			}
		})
	}
}

func TestEthernetInterfaceAdvertisementsConfig(t *testing.T) {
	allowed := []string{"NONE", "10-HALF", "10-FULL", "100-HALF", "100-FULL", "1000-HALF", "1000-FULL", "2500-FULL", "5000-FULL", "10000-HALF", "10000-FULL", "25000-HALF", "25000-FULL", "40000-FULL", "50000-FULL", "100000-FULL", "400000-FULL"}
	type testCase struct {
		name         string
		value        types.List
		invalidIndex int
	}
	tests := []testCase{
		{"empty", types.ListValueMust(types.StringType, []attr.Value{}), -1},
		{"null", types.ListNull(types.StringType), -1},
		{"unknown", types.ListUnknown(types.StringType), -1},
		{"unknown element", types.ListValueMust(types.StringType, []attr.Value{types.StringUnknown()}), -1},
		{"null element", types.ListValueMust(types.StringType, []attr.Value{types.StringNull()}), 0},
		{"mixed invalid", types.ListValueMust(types.StringType, []attr.Value{types.StringValue("1000-FULL"), types.StringValue("bogus")}), 1},
		{"unknown and invalid", types.ListValueMust(types.StringType, []attr.Value{types.StringUnknown(), types.StringValue("bogus")}), 1},
	}
	var allAllowed []attr.Value
	for _, value := range allowed {
		allAllowed = append(allAllowed, types.StringValue(value))
		tests = append(tests, testCase{value, types.ListValueMust(types.StringType, []attr.Value{types.StringValue(value)}), -1})
	}
	tests = append(tests, testCase{"all allowed", types.ListValueMust(types.StringType, allAllowed), -1})
	for _, value := range []string{"bogus", "2500-HALF", "5000-HALF", "40000-HALF", "800000-FULL", "25000-full", ""} {
		tests = append(tests, testCase{"invalid " + value, types.ListValueMust(types.StringType, []attr.Value{types.StringValue(value)}), 0})
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			instance := &ethernetInterfaceResource{}
			var schemaResponse resource.SchemaResponse
			instance.Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
			description := schemaResponse.Schema.Attributes["auto_advertisements_list"].GetMarkdownDescription()
			for _, value := range allowed {
				if !strings.Contains(description, value) {
					t.Fatalf("schema documentation must list permitted value %q", value)
				}
			}
			raw := ethernetInterfaceTestRaw(t, schemaResponse.Schema.Type(), map[string]any{"port": "1:2"})
			var attributes map[string]tftypes.Value
			if err := raw.As(&attributes); err != nil {
				t.Fatal(err)
			}
			value, err := test.value.ToTerraformValue(ctx)
			if err != nil {
				t.Fatal(err)
			}
			attributes["auto_advertisements_list"] = value
			config := tfsdk.Config{Schema: schemaResponse.Schema, Raw: tftypes.NewValue(raw.Type(), attributes)}
			var response resource.ValidateConfigResponse
			instance.ValidateConfig(ctx, resource.ValidateConfigRequest{Config: config}, &response)
			if response.Diagnostics.HasError() != (test.invalidIndex >= 0) {
				t.Fatalf("diagnostics = %v, invalid index = %d", response.Diagnostics, test.invalidIndex)
			}
			if test.invalidIndex >= 0 {
				if len(response.Diagnostics) != 1 {
					t.Fatalf("expected one validation error: %v", response.Diagnostics)
				}
				diagnostic, ok := response.Diagnostics[0].(diag.DiagnosticWithPath)
				if !ok || !diagnostic.Path().Equal(path.Root("auto_advertisements_list").AtListIndex(test.invalidIndex)) || diagnostic.Summary() != "Invalid auto-negotiation advertisement" {
					t.Fatalf("expected an advertisement validation error at the invalid element: %v", response.Diagnostics)
				}
			}
		})
	}
}

func TestEthernetInterfaceFlowControlConfig(t *testing.T) {
	for _, test := range []struct {
		name      string
		value     types.String
		wantError bool
	}{
		{"RX_ENABLE", types.StringValue("RX_ENABLE"), true},
		{"PFC_ENABLE", types.StringValue("PFC_ENABLE"), true},
		{"ENABLE", types.StringValue("ENABLE"), false},
		{"DISABLE", types.StringValue("DISABLE"), false},
		{"null", types.StringNull(), false},
		{"unknown", types.StringUnknown(), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			instance := &ethernetInterfaceResource{}
			var schemaResponse resource.SchemaResponse
			instance.Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
			raw := ethernetInterfaceTestRaw(t, schemaResponse.Schema.Type(), map[string]any{"port": "1:2"})
			var attributes map[string]tftypes.Value
			if err := raw.As(&attributes); err != nil {
				t.Fatal(err)
			}
			value, err := test.value.ToTerraformValue(ctx)
			if err != nil {
				t.Fatal(err)
			}
			attributes["flow_control"] = value
			config := tfsdk.Config{Schema: schemaResponse.Schema, Raw: tftypes.NewValue(raw.Type(), attributes)}
			var response resource.ValidateConfigResponse
			instance.ValidateConfig(ctx, resource.ValidateConfigRequest{Config: config}, &response)
			if response.Diagnostics.HasError() != test.wantError {
				t.Fatalf("diagnostics = %v, want error %t", response.Diagnostics, test.wantError)
			}
			if test.wantError {
				if len(response.Diagnostics) != 1 {
					t.Fatalf("expected one validation error: %v", response.Diagnostics)
				}
				diagnostic, ok := response.Diagnostics[0].(diag.DiagnosticWithPath)
				if !ok || !diagnostic.Path().Equal(path.Root("flow_control")) || !strings.Contains(diagnostic.Detail(), "Fabric Engine") || !strings.Contains(diagnostic.Detail(), test.value.ValueString()) {
					t.Fatalf("expected a flow_control error identifying the unsupported Fabric Engine value: %v", response.Diagnostics)
				}
			}
		})
	}
}

func TestEthernetInterfaceNativeVLANConfig(t *testing.T) {
	for _, test := range []struct {
		name       string
		nativeVLAN types.Int64
		portMode   types.Bool
		wantError  bool
	}{
		{"omitted VLAN and mode", types.Int64Null(), types.BoolNull(), false},
		{"omitted VLAN with mode false", types.Int64Null(), types.BoolValue(false), false},
		{"omitted VLAN with mode true", types.Int64Null(), types.BoolValue(true), false},
		{"VLAN with mode omitted", types.Int64Value(100), types.BoolNull(), true},
		{"VLAN with mode false", types.Int64Value(100), types.BoolValue(false), true},
		{"VLAN with mode true", types.Int64Value(100), types.BoolValue(true), false},
		{"zero VLAN with mode false", types.Int64Value(0), types.BoolValue(false), true},
		{"zero VLAN with mode true", types.Int64Value(0), types.BoolValue(true), false},
		{"unknown VLAN with mode omitted", types.Int64Unknown(), types.BoolNull(), true},
		{"unknown VLAN with mode false", types.Int64Unknown(), types.BoolValue(false), true},
		{"unknown VLAN with mode true", types.Int64Unknown(), types.BoolValue(true), false},
		{"VLAN with unknown mode", types.Int64Value(100), types.BoolUnknown(), false},
		{"unknown VLAN and mode", types.Int64Unknown(), types.BoolUnknown(), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			instance := &ethernetInterfaceResource{}
			var schemaResponse resource.SchemaResponse
			instance.Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
			resourceSchema := schemaResponse.Schema
			raw := ethernetInterfaceTestRaw(t, resourceSchema.Type(), map[string]any{"port": "1:3"})
			var attributes map[string]tftypes.Value
			if err := raw.As(&attributes); err != nil {
				t.Fatal(err)
			}
			for name, value := range map[string]attr.Value{"native_vlan": test.nativeVLAN, "port_mode": test.portMode} {
				terraformValue, err := value.ToTerraformValue(ctx)
				if err != nil {
					t.Fatal(err)
				}
				attributes[name] = terraformValue
			}
			config := tfsdk.Config{Schema: resourceSchema, Raw: tftypes.NewValue(raw.Type(), attributes)}
			var response resource.ValidateConfigResponse
			instance.ValidateConfig(ctx, resource.ValidateConfigRequest{Config: config}, &response)
			if response.Diagnostics.HasError() != test.wantError {
				t.Fatalf("diagnostics = %v, want error %t", response.Diagnostics, test.wantError)
			}
			if test.wantError {
				if len(response.Diagnostics.Errors()) != 1 {
					t.Fatalf("expected one error: %v", response.Diagnostics)
				}
				diagnostic, ok := response.Diagnostics.Errors()[0].(diag.DiagnosticWithPath)
				if !ok || !diagnostic.Path().Equal(path.Root("native_vlan")) || !strings.Contains(diagnostic.Detail(), "port_mode") {
					t.Fatalf("expected native_vlan error explaining port_mode: %v", response.Diagnostics)
				}
			}
		})
	}
}

func TestEthernetInterfaceFECVersion(t *testing.T) {
	for _, test := range []struct {
		version         string
		combined, split bool
	}{
		{"0.1.9.9", false, false},
		{"0.1.11.9", false, false},
		{"0.1.11.10", true, false},
		{"0.1.13.2", true, false},
		{"0.1.13.3", false, true},
		{"0.1.14.7", false, true},
		{"0.1.100.0", false, true},
	} {
		for _, fec := range []string{"CLAUSE_91_108", "CLAUSE_91", "CLAUSE_108", "NONE", "AUTO", "CLAUSE_74"} {
			for _, operation := range []string{"create", "update"} {
				t.Run(test.version+"/"+fec+"/"+operation, func(t *testing.T) {
					ctx := context.Background()
					patches, discoveries := 0, 0
					server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
						if request.URL.Path == "/v0/operation/auth-token/:generate" {
							fmt.Fprint(writer, `{"token":"fec-token"}`)
							return
						}
						if request.Header.Get("X-Auth-Token") != "fec-token" {
							t.Error("request missing login token")
						}
						if request.URL.Path == "/v0/state/openapi" {
							discoveries++
							fmt.Fprintf(writer, `{"application":%q}`, test.version)
							return
						}
						if request.URL.Path == "/v0/state/system" {
							fmt.Fprint(writer, `{"sysName":"7520-48YE-8CE-FabricEngine"}`)
							return
						}
						if request.URL.Path != ethernetInterfacePath+"/1:3" {
							t.Errorf("unexpected endpoint: %s", request.URL.Path)
						}
						if request.Method == http.MethodPatch {
							patches++
							var body map[string]any
							if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
								t.Error(err)
							}
							if body["fec"] != fec {
								t.Errorf("PATCH fec = %v, want %s", body["fec"], fec)
							}
							writer.WriteHeader(http.StatusNoContent)
							return
						}
						currentFEC := fec
						if patches == 0 {
							currentFEC = "NONE"
							if fec == "NONE" {
								currentFEC = "AUTO"
							}
						}
						fmt.Fprintf(writer, `{"fec":%q}`, currentFEC)
					}))
					defer server.Close()
					instance := &ethernetInterfaceResource{client: client.New(server.URL, "user", "password", false)}
					var schemaResponse resource.SchemaResponse
					instance.Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
					resourceSchema := schemaResponse.Schema
					plan := tfsdk.Plan{Schema: resourceSchema, Raw: ethernetInterfaceTestRaw(t, resourceSchema.Type(), map[string]any{"port": "1:3", "fec": fec})}
					state := tfsdk.State{Schema: resourceSchema, Raw: plan.Raw}
					var diagnostics diag.Diagnostics
					if operation == "create" {
						response := resource.CreateResponse{State: tfsdk.State{Schema: resourceSchema}}
						instance.Create(ctx, resource.CreateRequest{Plan: plan}, &response)
						diagnostics, state = response.Diagnostics, response.State
					} else {
						response := resource.UpdateResponse{State: state}
						instance.Update(ctx, resource.UpdateRequest{Plan: plan, State: state}, &response)
						diagnostics, state = response.Diagnostics, response.State
					}
					wantError := fec == "CLAUSE_91_108" && !test.combined || (fec == "CLAUSE_91" || fec == "CLAUSE_108") && !test.split
					if diagnostics.HasError() != wantError || discoveries != 1 {
						t.Fatalf("diagnostics = %v, want error %t; discoveries = %d", diagnostics, wantError, discoveries)
					}
					if wantError {
						if patches != 0 || len(diagnostics.Errors()) != 1 {
							t.Fatalf("expected one error and no PATCH: %v, patches %d", diagnostics, patches)
						}
						attributeDiagnostic, ok := diagnostics.Errors()[0].(diag.DiagnosticWithPath)
						if !ok || !attributeDiagnostic.Path().Equal(path.Root("fec")) || !strings.Contains(attributeDiagnostic.Detail(), test.version) {
							t.Fatalf("expected a version-specific fec attribute error: %v", diagnostics)
						}
						return
					}
					var actual types.String
					if stateDiagnostics := state.GetAttribute(ctx, path.Root("fec"), &actual); stateDiagnostics.HasError() {
						t.Fatal(stateDiagnostics)
					}
					if patches != 1 || !actual.Equal(types.StringValue(fec)) {
						t.Fatalf("patches = %d, fec state = %v, want %s", patches, actual, fec)
					}
				})
			}
		}
	}
}

func TestEthernetInterfaceFECVersionBypass(t *testing.T) {
	for _, value := range []types.String{types.StringNull(), types.StringUnknown(), types.StringValue("NONE"), types.StringValue("AUTO"), types.StringValue("CLAUSE_74")} {
		var diagnostics diag.Diagnostics
		(&ethernetInterfaceResource{}).validateFEC(context.Background(), "", value, &diagnostics)
		if diagnostics.HasError() {
			t.Fatalf("unexpected version gate for %v: %v", value, diagnostics)
		}
	}
}

func TestEthernetInterfaceConfigurationDiagnostics(t *testing.T) {
	factory := NewEthernetInterfaceResource

	ctx := context.Background()

	instance := factory()
	var response resource.ConfigureResponse
	configurable, ok := instance.(resource.ResourceWithConfigure)
	if !ok {
		t.Fatalf("%T does not implement resource.ResourceWithConfigure", instance)
	}
	configurable.Configure(ctx, resource.ConfigureRequest{ProviderData: "wrong"}, &response)
	if !response.Diagnostics.HasError() {
		t.Fatal("invalid resource provider data must be rejected")
	}
}
func ethernetInterfaceTestRaw(t *testing.T, schemaType attr.Type, values map[string]any) tftypes.Value {
	t.Helper()
	value, err := ethernetAttributeValue(context.Background(), schemaType, values)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := value.ToTerraformValue(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func ethernetInterfaceTestJSON(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}
