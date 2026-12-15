// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package autosense

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	gen_rs_autosense_port "terraform-provider-fe/internal/provider/autosense/generated/resource_autosense_port"
	"terraform-provider-fe/internal/provider/client"
)

func TestAutosensePortResourceImportState(t *testing.T) {
	ctx := context.Background()
	resourceSchema := gen_rs_autosense_port.AutosensePortResourceSchema(ctx)
	for _, test := range []struct {
		id    string
		valid bool
	}{
		{"1:5", true}, {"1:5:2", true}, {"1:s1", true},
		{"ge123", true}, {"wifi123", true}, {"wifi12.34", true},
		{"mgt0", true}, {"1:mgt0", true}, {"mgmt", true}, {"8:mgmt", true},
		{"1:stack1", true}, {"8:stack2", true}, {"eth1234567", true},
		{"pse123", true}, {"agg0", true}, {"red0", true}, {"iotgw", true}, {"cpp", true},
		{"", false}, {"global", false}, {"1/5", false}, {"1:5 ", false},
		{" 1:5", false}, {"1:5\n", false}, {"ge1234", false},
		{"9:mgt0", false}, {"1:stack3", false}, {"eth12345678", false},
	} {
		t.Run(test.id, func(t *testing.T) {
			response := resource.ImportStateResponse{State: tfsdk.State{
				Schema: resourceSchema,
				Raw:    tftypes.NewValue(resourceSchema.Type().TerraformType(ctx), nil),
			}}
			(&autosensePortResource{}).ImportState(ctx, resource.ImportStateRequest{ID: test.id}, &response)
			if !test.valid {
				if !response.Diagnostics.HasError() {
					t.Fatal("expected an invalid port import ID error")
				}
				if !response.State.Raw.IsNull() {
					t.Fatal("invalid import ID must not initialize state")
				}
				return
			}
			if response.Diagnostics.HasError() {
				t.Fatal(response.Diagnostics)
			}
			var port types.String
			if diagnostics := response.State.GetAttribute(ctx, path.Root("port"), &port); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			if port.ValueString() != test.id {
				t.Fatalf("imported port = %q, want %q", port.ValueString(), test.id)
			}
		})
	}
}

// TestAutosensePortResourceSchema verifies the per-port schema is valid and
// that its port, the port in the request path, is required and forces a replace.
func TestAutosensePortResourceSchema(t *testing.T) {
	ctx := context.Background()
	var response resource.SchemaResponse
	(&autosensePortResource{}).Schema(ctx, resource.SchemaRequest{}, &response)
	if diagnostics := response.Schema.ValidateImplementation(ctx); diagnostics.HasError() {
		t.Fatalf("schema implementation validation failed: %v", diagnostics.Errors())
	}
	port, ok := response.Schema.Attributes["port"].(schema.StringAttribute)
	if !ok {
		t.Fatalf("port is %T, want a string attribute", response.Schema.Attributes["port"])
	}
	if !port.Required || port.Optional || port.Computed || len(port.PlanModifiers) != 1 || len(port.Validators) != 1 {
		t.Fatalf("port: required %t optional %t computed %t, %d plan modifiers, %d validators", port.Required, port.Optional, port.Computed, len(port.PlanModifiers), len(port.Validators))
	}
	stateValue, err := types.BoolValue(true).ToTerraformValue(ctx)
	if err != nil {
		t.Fatal(err)
	}
	state := tfsdk.State{Raw: stateValue}
	for name, attribute := range response.Schema.Attributes {
		if name == "port" {
			continue
		}
		if !attribute.IsOptional() || !attribute.IsComputed() {
			t.Fatalf("%s must be optional and computed", name)
		}
		t.Run(name, func(t *testing.T) {
			switch typed := attribute.(type) {
			case schema.BoolAttribute:
				if len(typed.PlanModifiers) != 1 {
					t.Fatalf("got %d plan modifiers, want 1", len(typed.PlanModifiers))
				}
				for _, test := range []struct {
					name               string
					config, plan, want types.Bool
					state              tfsdk.State
				}{
					{"omitted setting", types.BoolNull(), types.BoolUnknown(), types.BoolValue(true), state},
					{"explicit change", types.BoolValue(false), types.BoolValue(false), types.BoolValue(false), state},
					{"unknown expression", types.BoolUnknown(), types.BoolUnknown(), types.BoolUnknown(), state},
					{"new resource", types.BoolNull(), types.BoolUnknown(), types.BoolUnknown(), tfsdk.State{}},
				} {
					t.Run(test.name, func(t *testing.T) {
						request := planmodifier.BoolRequest{ConfigValue: test.config, PlanValue: test.plan, StateValue: types.BoolValue(true), State: test.state}
						result := planmodifier.BoolResponse{PlanValue: test.plan}
						typed.PlanModifiers[0].PlanModifyBool(ctx, request, &result)
						if result.Diagnostics.HasError() || !result.PlanValue.Equal(test.want) {
							t.Fatalf("plan = %s, want %s; diagnostics = %v", result.PlanValue, test.want, result.Diagnostics)
						}
					})
				}
			case schema.Int64Attribute:
				if len(typed.PlanModifiers) != 1 {
					t.Fatalf("got %d plan modifiers, want 1", len(typed.PlanModifiers))
				}
				for _, test := range []struct {
					name               string
					config, plan, want types.Int64
					state              tfsdk.State
				}{
					{"omitted setting", types.Int64Null(), types.Int64Unknown(), types.Int64Value(35), state},
					{"explicit change", types.Int64Value(40), types.Int64Value(40), types.Int64Value(40), state},
					{"unknown expression", types.Int64Unknown(), types.Int64Unknown(), types.Int64Unknown(), state},
					{"new resource", types.Int64Null(), types.Int64Unknown(), types.Int64Unknown(), tfsdk.State{}},
				} {
					t.Run(test.name, func(t *testing.T) {
						request := planmodifier.Int64Request{ConfigValue: test.config, PlanValue: test.plan, StateValue: types.Int64Value(35), State: test.state}
						result := planmodifier.Int64Response{PlanValue: test.plan}
						typed.PlanModifiers[0].PlanModifyInt64(ctx, request, &result)
						if result.Diagnostics.HasError() || !result.PlanValue.Equal(test.want) {
							t.Fatalf("plan = %s, want %s; diagnostics = %v", result.PlanValue, test.want, result.Diagnostics)
						}
					})
				}
			default:
				t.Fatalf("unexpected attribute type %T", attribute)
			}
		})
	}
}

// TestAutosensePortResourceRequestBody verifies explicit false and zero values
// survive conversion while unknown values are omitted.
func TestAutosensePortResourceRequestBody(t *testing.T) {
	model := autosensePortResourceModel{
		Port:         types.StringValue("1:1"),
		Enable:       types.BoolValue(false),
		Nsi:          types.Int64Value(0),
		WaitInterval: types.Int64Unknown(),
	}

	body := (&autosensePortResource{}).requestBody(&model)
	if body.Enable == nil || *body.Enable {
		t.Fatalf("explicit false was not preserved: %#v", body)
	}
	if body.NSI == nil || *body.NSI != 0 {
		t.Fatalf("explicit zero was not preserved: %#v", body)
	}
	if body.WaitInterval != nil {
		t.Fatalf("unknown value was not omitted: %#v", body)
	}
}

// TestAutosensePortResourceRead verifies path escaping, a request without a
// query, and conversion of per-port response fields into generated model values.
func TestAutosensePortResourceRead(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet || request.URL.EscapedPath() != autosensePortBasePath+"/1%2F1" || request.URL.RawQuery != "" {
			http.Error(response, "unexpected request", http.StatusBadRequest)
			return
		}
		response.Header().Set("Content-Type", "application/json")
		_, _ = response.Write([]byte(`{"enable":false,"nsi":0,"waitInterval":35}`))
	}))
	defer server.Close()

	model := autosensePortResourceModel{
		Port: types.StringValue("1/1"),
	}
	resource := autosensePortResource{client: client.New(server.URL, "", "", false)}
	if err := resource.read(context.Background(), &model); err != nil {
		t.Fatalf("read failed: %v", err)
	}

	if model.Enable.IsNull() || model.Enable.ValueBool() {
		t.Fatalf("unexpected enable value: %#v", model.Enable)
	}
	if model.Nsi.IsNull() || model.Nsi.ValueInt64() != 0 {
		t.Fatalf("unexpected NSI value: %#v", model.Nsi)
	}
	if model.WaitInterval.ValueInt64() != 35 {
		t.Fatalf("unexpected wait interval: %#v", model.WaitInterval)
	}
}

// TestAutosensePortResourceCreateAdoptsMatchingSettings verifies Create only
// reads and adopts a port whose configured settings already match the plan.
func TestAutosensePortResourceCreateAdoptsMatchingSettings(t *testing.T) {
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requestCount++
		if request.Method != http.MethodGet || request.URL.Path != autosensePortBasePath+"/1:1" {
			http.Error(response, "unexpected request", http.StatusBadRequest)
			return
		}
		response.Header().Set("Content-Type", "application/json")
		_, _ = response.Write([]byte(`{"enable":true,"nsi":100,"waitInterval":35}`))
	}))
	defer server.Close()

	ctx := context.Background()
	resourceSchema := gen_rs_autosense_port.AutosensePortResourceSchema(ctx)
	plan := tfsdk.Plan{Schema: resourceSchema}
	model := autosensePortResourceModel{
		Enable:       types.BoolValue(true),
		Port:         types.StringValue("1:1"),
		Nsi:          types.Int64Value(100),
		WaitInterval: types.Int64Value(35),
	}
	if diagnostics := plan.Set(ctx, &model); diagnostics.HasError() {
		t.Fatalf("initialize plan: %v", diagnostics.Errors())
	}

	response := resource.CreateResponse{State: tfsdk.State{Schema: resourceSchema}}
	(&autosensePortResource{client: client.New(server.URL, "", "", false)}).Create(
		ctx,
		resource.CreateRequest{Plan: plan},
		&response,
	)
	if response.Diagnostics.HasError() {
		t.Fatalf("create failed: %v", response.Diagnostics.Errors())
	}
	if requestCount != 1 {
		t.Fatalf("got %d requests, want one GET", requestCount)
	}

	var state autosensePortResourceModel
	if diagnostics := response.State.Get(ctx, &state); diagnostics.HasError() {
		t.Fatalf("decode state: %v", diagnostics.Errors())
	}
	if state.Port.ValueString() != "1:1" || !state.Enable.ValueBool() || state.Nsi.ValueInt64() != 100 || state.WaitInterval.ValueInt64() != 35 {
		t.Fatalf("unexpected adopted state: %#v", state)
	}
}

// TestAutosensePortResourceUpdateAdoptsMatchingSettings verifies Update only
// reads and adopts a port whose configured settings already match the plan.
func TestAutosensePortResourceUpdateAdoptsMatchingSettings(t *testing.T) {
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requestCount++
		if request.Method != http.MethodGet || request.URL.Path != autosensePortBasePath+"/1:1" {
			http.Error(response, "unexpected request", http.StatusBadRequest)
			return
		}
		response.Header().Set("Content-Type", "application/json")
		_, _ = response.Write([]byte(`{"enable":true,"nsi":100,"waitInterval":35}`))
	}))
	defer server.Close()

	ctx := context.Background()
	resourceSchema := gen_rs_autosense_port.AutosensePortResourceSchema(ctx)
	plan := tfsdk.Plan{Schema: resourceSchema}
	model := autosensePortResourceModel{
		Enable:       types.BoolValue(true),
		Port:         types.StringValue("1:1"),
		Nsi:          types.Int64Value(100),
		WaitInterval: types.Int64Value(35),
	}
	if diagnostics := plan.Set(ctx, &model); diagnostics.HasError() {
		t.Fatalf("initialize plan: %v", diagnostics.Errors())
	}

	response := resource.UpdateResponse{State: tfsdk.State{Schema: resourceSchema}}
	(&autosensePortResource{client: client.New(server.URL, "", "", false)}).Update(
		ctx,
		resource.UpdateRequest{Plan: plan},
		&response,
	)
	if response.Diagnostics.HasError() {
		t.Fatalf("update failed: %v", response.Diagnostics.Errors())
	}
	if requestCount != 1 {
		t.Fatalf("got %d requests, want one GET", requestCount)
	}

	var state autosensePortResourceModel
	if diagnostics := response.State.Get(ctx, &state); diagnostics.HasError() {
		t.Fatalf("decode state: %v", diagnostics.Errors())
	}
	if state.Port.ValueString() != "1:1" || !state.Enable.ValueBool() || state.Nsi.ValueInt64() != 100 || state.WaitInterval.ValueInt64() != 35 {
		t.Fatalf("unexpected adopted state: %#v", state)
	}
}

// TestAutosensePortResourceUpdateGetsBeforePatch verifies a changed plan is
// checked against the live port before PATCH and refreshed afterward.
func TestAutosensePortResourceUpdateGetsBeforePatch(t *testing.T) {
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requestCount++
		if request.URL.Path != autosensePortBasePath+"/1:1" {
			http.Error(response, "unexpected path", http.StatusBadRequest)
			return
		}
		switch requestCount {
		case 1:
			if request.Method != http.MethodGet {
				http.Error(response, "expected initial GET", http.StatusBadRequest)
				return
			}
			response.Header().Set("Content-Type", "application/json")
			_, _ = response.Write([]byte(`{"enable":false,"nsi":100,"waitInterval":35}`))
		case 2:
			if request.Method != http.MethodPatch {
				http.Error(response, "expected PATCH", http.StatusBadRequest)
				return
			}
			response.WriteHeader(http.StatusNoContent)
		case 3:
			if request.Method != http.MethodGet {
				http.Error(response, "expected refresh GET", http.StatusBadRequest)
				return
			}
			response.Header().Set("Content-Type", "application/json")
			_, _ = response.Write([]byte(`{"enable":true,"nsi":100,"waitInterval":35}`))
		default:
			http.Error(response, "unexpected extra request", http.StatusBadRequest)
		}
	}))
	defer server.Close()

	ctx := context.Background()
	resourceSchema := gen_rs_autosense_port.AutosensePortResourceSchema(ctx)
	plan := tfsdk.Plan{Schema: resourceSchema}
	model := autosensePortResourceModel{
		Enable:       types.BoolValue(true),
		Port:         types.StringValue("1:1"),
		Nsi:          types.Int64Value(100),
		WaitInterval: types.Int64Value(35),
	}
	if diagnostics := plan.Set(ctx, &model); diagnostics.HasError() {
		t.Fatalf("initialize plan: %v", diagnostics.Errors())
	}

	response := resource.UpdateResponse{State: tfsdk.State{Schema: resourceSchema}}
	(&autosensePortResource{client: client.New(server.URL, "", "", false)}).Update(
		ctx,
		resource.UpdateRequest{Plan: plan},
		&response,
	)
	if response.Diagnostics.HasError() {
		t.Fatalf("update failed: %v", response.Diagnostics.Errors())
	}
	if requestCount != 3 {
		t.Fatalf("got %d requests, want GET, PATCH, GET", requestCount)
	}

	var state autosensePortResourceModel
	if diagnostics := response.State.Get(ctx, &state); diagnostics.HasError() {
		t.Fatalf("decode state: %v", diagnostics.Errors())
	}
	if !state.Enable.ValueBool() {
		t.Fatalf("unexpected refreshed state: %#v", state)
	}
}
