// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package lag

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"terraform-provider-fe/internal/provider/client"
	gen_rs_lag "terraform-provider-fe/internal/provider/lag/generated/resource_lag"
)

// TestLagResourceSchema verifies the runtime schema remains valid and preserves
// the custom lifecycle behavior layered on top of the generated schema.
func TestLagResourceSchema(t *testing.T) {
	ctx := context.Background()
	var response resource.SchemaResponse
	(&lagResource{}).Schema(ctx, resource.SchemaRequest{}, &response)
	resourceSchema := response.Schema
	if diagnostics := resourceSchema.ValidateImplementation(ctx); diagnostics.HasError() {
		t.Fatalf("schema implementation validation failed: %v", diagnostics.Errors())
	}

	id, ok := resourceSchema.Attributes["id"].(resourceschema.StringAttribute)
	if !ok || len(id.PlanModifiers) != 1 {
		t.Fatalf("id must have one replacement plan modifier: %#v", id)
	}
	stateModel := nullLagResourceModel()
	stateModel.Id = types.StringValue("10")
	planModel := nullLagResourceModel()
	*planModel = *stateModel
	planModel.Id = types.StringValue("20")
	modifierRequest := planmodifier.StringRequest{
		State:      lagTestState(ctx, t, resourceSchema, stateModel),
		StateValue: stateModel.Id,
		Plan:       lagTestPlan(ctx, t, resourceSchema, planModel),
		PlanValue:  planModel.Id,
	}
	modifierResponse := planmodifier.StringResponse{PlanValue: planModel.Id}
	id.PlanModifiers[0].PlanModifyString(ctx, modifierRequest, &modifierResponse)
	if !modifierResponse.RequiresReplace {
		t.Fatal("changing id from 10 to 20 must require replacement")
	}

	mode, ok := resourceSchema.Attributes["mode"].(resourceschema.StringAttribute)
	if !ok || len(mode.PlanModifiers) != 2 {
		t.Fatal("mode must have replacement and state-preserving plan modifiers")
	}
	memberPorts, ok := resourceSchema.Attributes["member_ports"].(resourceschema.ListAttribute)
	if !ok || len(memberPorts.PlanModifiers) != 2 {
		t.Fatal("member_ports must have replacement and state-preserving plan modifiers")
	}
	flexUni, ok := resourceSchema.Attributes["flex_uni"].(resourceschema.BoolAttribute)
	if !ok || !flexUni.Optional || !flexUni.Computed || flexUni.Default != nil {
		t.Fatalf("flex_uni must be optional and computed without a default: %#v", flexUni)
	}
}

func TestLagUseStateForUnknown(t *testing.T) {
	ctx := context.Background()
	resourceSchema := lagTestResourceSchema(ctx, t)
	model := nullLagResourceModel()
	model.Id = types.StringValue("10")
	state := lagTestState(ctx, t, resourceSchema, model)
	plan := lagTestPlan(ctx, t, resourceSchema, model)
	for name, attribute := range resourceSchema.Attributes {
		if !attribute.IsComputed() {
			continue
		}
		t.Run(name, func(t *testing.T) {
			var prior, changed, null, unknown attr.Value
			var modify func(attr.Value, attr.Value, tfsdk.State) attr.Value
			switch typed := attribute.(type) {
			case resourceschema.StringAttribute:
				prior, changed = types.StringValue("existing"), types.StringValue("changed")
				null, unknown = types.StringNull(), types.StringUnknown()
				modify = func(configValue, planValue attr.Value, priorState tfsdk.State) attr.Value {
					configured, configOK := configValue.(types.String)
					planned, planOK := planValue.(types.String)
					stored, stateOK := prior.(types.String)
					if !configOK || !planOK || !stateOK {
						t.Fatal("config, plan, and state must be string values")
					}
					request := planmodifier.StringRequest{ConfigValue: configured, PlanValue: planned, StateValue: stored, State: priorState, Plan: plan}
					response := planmodifier.StringResponse{PlanValue: request.PlanValue}
					for _, modifier := range typed.PlanModifiers {
						modifier.PlanModifyString(ctx, request, &response)
						request.PlanValue = response.PlanValue
					}
					if response.Diagnostics.HasError() {
						t.Fatal(response.Diagnostics)
					}
					return response.PlanValue
				}
			case resourceschema.BoolAttribute:
				prior, changed = types.BoolValue(true), types.BoolValue(false)
				null, unknown = types.BoolNull(), types.BoolUnknown()
				modify = func(configValue, planValue attr.Value, priorState tfsdk.State) attr.Value {
					configured, configOK := configValue.(types.Bool)
					planned, planOK := planValue.(types.Bool)
					stored, stateOK := prior.(types.Bool)
					if !configOK || !planOK || !stateOK {
						t.Fatal("config, plan, and state must be bool values")
					}
					request := planmodifier.BoolRequest{ConfigValue: configured, PlanValue: planned, StateValue: stored, State: priorState, Plan: plan}
					response := planmodifier.BoolResponse{PlanValue: request.PlanValue}
					for _, modifier := range typed.PlanModifiers {
						modifier.PlanModifyBool(ctx, request, &response)
						request.PlanValue = response.PlanValue
					}
					if response.Diagnostics.HasError() {
						t.Fatal(response.Diagnostics)
					}
					return response.PlanValue
				}
			case resourceschema.ListAttribute:
				prior = types.ListValueMust(types.StringType, []attr.Value{types.StringValue("1:1")})
				changed = types.ListValueMust(types.StringType, []attr.Value{types.StringValue("1:2")})
				null, unknown = types.ListNull(types.StringType), types.ListUnknown(types.StringType)
				modify = func(configValue, planValue attr.Value, priorState tfsdk.State) attr.Value {
					configured, configOK := configValue.(types.List)
					planned, planOK := planValue.(types.List)
					stored, stateOK := prior.(types.List)
					if !configOK || !planOK || !stateOK {
						t.Fatal("config, plan, and state must be list values")
					}
					request := planmodifier.ListRequest{ConfigValue: configured, PlanValue: planned, StateValue: stored, State: priorState, Plan: plan}
					response := planmodifier.ListResponse{PlanValue: request.PlanValue}
					for _, modifier := range typed.PlanModifiers {
						modifier.PlanModifyList(ctx, request, &response)
						request.PlanValue = response.PlanValue
					}
					if response.Diagnostics.HasError() {
						t.Fatal(response.Diagnostics)
					}
					return response.PlanValue
				}
			default:
				t.Fatalf("unexpected computed attribute type: %T", attribute)
			}
			omittedPlan := unknown
			if attribute.IsOptional() {
				omittedPlan = prior
			}
			for _, test := range []struct {
				name         string
				config, plan attr.Value
				state        tfsdk.State
				want         attr.Value
			}{
				{"omitted on update", null, unknown, state, omittedPlan},
				{"explicit change", changed, changed, state, changed},
				{"unknown expression", unknown, unknown, state, unknown},
				{"new resource", null, unknown, tfsdk.State{}, unknown},
			} {
				t.Run(test.name, func(t *testing.T) {
					if got := modify(test.config, test.plan, test.state); !got.Equal(test.want) {
						t.Fatalf("planned value = %s, want %s", got, test.want)
					}
				})
			}
		})
	}
}

func TestLagConfiguredReplacementModifiers(t *testing.T) {
	ctx := context.Background()
	resourceSchema := lagTestResourceSchema(ctx, t)
	mode, ok := resourceSchema.Attributes["mode"].(resourceschema.StringAttribute)
	if !ok {
		t.Fatal("mode is not a string attribute")
	}
	members, ok := resourceSchema.Attributes["member_ports"].(resourceschema.ListAttribute)
	if !ok {
		t.Fatal("member_ports is not a list attribute")
	}
	for _, configured := range []bool{false, true} {
		t.Run(fmt.Sprintf("configured=%t", configured), func(t *testing.T) {
			state := nullLagResourceModel()
			state.Id = types.StringValue("10")
			state.Mode = types.StringValue("STATIC")
			state.MemberPorts = types.ListValueMust(types.StringType, []attr.Value{types.StringValue("1:1"), types.StringValue("1:2")})
			plan := *state
			plan.Mode = types.StringValue("LACP")
			plan.MemberPorts = types.ListValueMust(types.StringType, []attr.Value{types.StringValue("1:2")})
			config := nullLagResourceModel()
			config.Id = plan.Id
			if configured {
				config.Mode = plan.Mode
				config.MemberPorts = plan.MemberPorts
			}
			modeResponse := planmodifier.StringResponse{PlanValue: plan.Mode}
			mode.PlanModifiers[0].PlanModifyString(ctx, planmodifier.StringRequest{
				State: lagTestState(ctx, t, resourceSchema, state), StateValue: state.Mode,
				Plan: lagTestPlan(ctx, t, resourceSchema, &plan), PlanValue: plan.Mode,
				Config: lagTestConfig(ctx, t, resourceSchema, config), ConfigValue: config.Mode,
			}, &modeResponse)
			if modeResponse.RequiresReplace != configured || modeResponse.Diagnostics.HasError() {
				t.Fatalf("mode replacement = %t, want %t: %v", modeResponse.RequiresReplace, configured, modeResponse.Diagnostics)
			}
			for name, test := range map[string]struct {
				ports   []attr.Value
				changed bool
			}{
				"unchanged": {ports: []attr.Value{types.StringValue("1:1"), types.StringValue("1:2")}},
				"reordered": {ports: []attr.Value{types.StringValue("1:2"), types.StringValue("1:1")}},
				"changed":   {ports: []attr.Value{types.StringValue("1:1"), types.StringValue("1:3")}, changed: true},
				"added":     {ports: []attr.Value{types.StringValue("1:1"), types.StringValue("1:2"), types.StringValue("1:3")}, changed: true},
				"removed":   {ports: []attr.Value{types.StringValue("1:1")}, changed: true},
				"empty":     {ports: []attr.Value{}, changed: true},
				"duplicate": {ports: []attr.Value{types.StringValue("1:1"), types.StringValue("1:1")}, changed: true},
			} {
				t.Run(name, func(t *testing.T) {
					plan.MemberPorts = types.ListValueMust(types.StringType, test.ports)
					if configured {
						config.MemberPorts = plan.MemberPorts
					}
					membersResponse := planmodifier.ListResponse{PlanValue: plan.MemberPorts}
					members.PlanModifiers[0].PlanModifyList(ctx, planmodifier.ListRequest{
						State: lagTestState(ctx, t, resourceSchema, state), StateValue: state.MemberPorts,
						Plan: lagTestPlan(ctx, t, resourceSchema, &plan), PlanValue: plan.MemberPorts,
						Config: lagTestConfig(ctx, t, resourceSchema, config), ConfigValue: config.MemberPorts,
					}, &membersResponse)
					wantReplace := configured && test.changed
					if membersResponse.RequiresReplace != wantReplace || membersResponse.Diagnostics.HasError() {
						t.Fatalf("membership replacement = %t, want %t: %v", membersResponse.RequiresReplace, wantReplace, membersResponse.Diagnostics)
					}
					if !membersResponse.PlanValue.Equal(plan.MemberPorts) {
						t.Fatalf("modifier changed planned port order: got %v, want %v", membersResponse.PlanValue, plan.MemberPorts)
					}
				})
			}
		})
	}
}

func TestLagCreateAdoptionConfiguration(t *testing.T) {
	tests := map[string]struct {
		configure func(*lagResourceModel)
		mismatch  string
	}{
		"omitted values": {configure: func(*lagResourceModel) {}},
		"unknown value":  {configure: func(model *lagResourceModel) { model.Name = types.StringUnknown() }},
		"matching name":  {configure: func(model *lagResourceModel) { model.Name = types.StringValue("uplink") }},
		"matching reordered members": {configure: func(model *lagResourceModel) {
			model.MemberPorts = types.ListValueMust(types.StringType, []attr.Value{types.StringValue("1:2"), types.StringValue("1:1")})
		}},
		"name mismatch": {configure: func(model *lagResourceModel) { model.Name = types.StringValue("other") }, mismatch: "name"},
		"mode mismatch": {configure: func(model *lagResourceModel) { model.Mode = types.StringValue("STATIC") }, mismatch: "mode"},
		"key mismatch":  {configure: func(model *lagResourceModel) { model.LacpKey = types.StringValue("200") }, mismatch: "lacp_key"},
		"members mismatch": {configure: func(model *lagResourceModel) {
			model.MemberPorts = types.ListValueMust(types.StringType, []attr.Value{types.StringValue("1:3")})
		}, mismatch: "member_ports"},
		"empty members mismatch": {configure: func(model *lagResourceModel) {
			model.MemberPorts = types.ListValueMust(types.StringType, []attr.Value{})
		}, mismatch: "member_ports"},
		"explicit false mismatch": {configure: func(model *lagResourceModel) { model.FlexUni = types.BoolValue(false) }, mismatch: "flex_uni"},
		"missing device value":    {configure: func(model *lagResourceModel) { model.LoadBalanceAlgo = types.StringValue("CUSTOM") }, mismatch: "load_balance_algo"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			requestCount := 0
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				requestCount++
				assertLagRequest(t, request, http.MethodGet, lagBasePath+"/10", nil)
				response.Header().Set("Content-Type", "application/json")
				_, _ = response.Write([]byte(`{"lagId":"10","name":"uplink","memberPorts":["1:1","1:2"],"lacpKey":"100","mode":"LACP","dynamic":false,"origin":"CONFIG","flexUni":true}`))
			}))
			defer server.Close()
			ctx := context.Background()
			resourceSchema := lagTestResourceSchema(ctx, t)
			config := nullLagResourceModel()
			config.Id = types.StringValue("10")
			test.configure(config)
			response := resource.CreateResponse{State: tfsdk.State{Schema: resourceSchema}}
			(&lagResource{client: client.New(server.URL, "", "", false)}).Create(ctx, resource.CreateRequest{
				Plan: lagTestPlan(ctx, t, resourceSchema, config), Config: lagTestConfig(ctx, t, resourceSchema, config),
			}, &response)
			if requestCount != 1 {
				t.Fatalf("got %d requests, want one GET and no writes", requestCount)
			}
			if test.mismatch != "" {
				if !response.Diagnostics.HasError() || !response.State.Raw.IsNull() {
					t.Fatalf("mismatch must fail without adopting state: %v", response.Diagnostics)
				}
				errors := response.Diagnostics.Errors()
				if errors[0].Summary() != "Existing LAG configuration mismatch" || !strings.Contains(errors[0].Detail(), "Import the LAG") {
					t.Fatalf("missing mismatch/import guidance: %v", errors)
				}
				withPath, ok := errors[0].(interface{ Path() path.Path })
				if !ok || !withPath.Path().Equal(path.Root(test.mismatch)) {
					t.Fatalf("wrong mismatch path: %v", errors[0])
				}
				return
			}
			if response.Diagnostics.HasError() || response.State.Raw.IsNull() {
				t.Fatalf("matching LAG must be adopted: %v", response.Diagnostics)
			}
			var state lagResourceModel
			if diagnostics := response.State.Get(ctx, &state); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			if !config.MemberPorts.IsNull() && !config.MemberPorts.Equal(state.MemberPorts) {
				t.Fatal("adoption must preserve configured port order")
			}
		})
	}
}

func TestValidateLagResourceModel(t *testing.T) {
	tests := map[string]struct {
		mode            types.String
		lacpKey         types.String
		loadBalanceAlgo types.String
		flexUni         types.Bool
		memberPorts     []attr.Value
		wantErrors      int
	}{
		"values omitted": {
			mode:            types.StringNull(),
			lacpKey:         types.StringNull(),
			loadBalanceAlgo: types.StringNull(),
			flexUni:         types.BoolNull(),
		},
		"static canonical values": {
			mode:            types.StringValue("STATIC"),
			lacpKey:         types.StringValue("0"),
			loadBalanceAlgo: types.StringValue("CUSTOM"),
			flexUni:         types.BoolValue(false),
		},
		"lacp numeric key": {
			mode:            types.StringValue("LACP"),
			lacpKey:         types.StringValue("100"),
			loadBalanceAlgo: types.StringValue("CUSTOM"),
			flexUni:         types.BoolValue(true),
		},
		"unsupported load balance algorithm": {
			mode:            types.StringValue("LACP"),
			lacpKey:         types.StringValue("100"),
			loadBalanceAlgo: types.StringValue("L2"),
			flexUni:         types.BoolNull(),
			wantErrors:      1,
		},
		"nonnumeric lacp key": {
			mode:            types.StringValue("LACP"),
			lacpKey:         types.StringValue("larp"),
			loadBalanceAlgo: types.StringValue("CUSTOM"),
			flexUni:         types.BoolNull(),
			wantErrors:      1,
		},
		"static nonzero lacp key": {
			mode:            types.StringValue("STATIC"),
			lacpKey:         types.StringValue("100"),
			loadBalanceAlgo: types.StringValue("CUSTOM"),
			flexUni:         types.BoolNull(),
			wantErrors:      1,
		},
		"lacp zero key": {
			mode:            types.StringValue("LACP"),
			lacpKey:         types.StringValue("0"),
			loadBalanceAlgo: types.StringValue("CUSTOM"),
			flexUni:         types.BoolValue(false),
			wantErrors:      1,
		},
		"vlacp zero key": {
			mode:            types.StringValue("VLACP"),
			lacpKey:         types.StringValue("0"),
			loadBalanceAlgo: types.StringValue("CUSTOM"),
			flexUni:         types.BoolValue(false),
			memberPorts:     []attr.Value{types.StringValue("1:1")},
			wantErrors:      1,
		},
		"vlacp with member": {
			mode:            types.StringValue("VLACP"),
			lacpKey:         types.StringValue("200"),
			loadBalanceAlgo: types.StringValue("CUSTOM"),
			flexUni:         types.BoolValue(false),
			memberPorts:     []attr.Value{types.StringValue("1:1")},
		},
		"vlacp members omitted": {
			mode:            types.StringValue("VLACP"),
			lacpKey:         types.StringValue("200"),
			loadBalanceAlgo: types.StringValue("CUSTOM"),
			flexUni:         types.BoolValue(false),
		},
		"vlacp members empty": {
			mode:            types.StringValue("VLACP"),
			lacpKey:         types.StringValue("200"),
			loadBalanceAlgo: types.StringValue("CUSTOM"),
			flexUni:         types.BoolValue(false),
			memberPorts:     []attr.Value{},
		},
		"static flex uni enabled": {
			mode:            types.StringValue("STATIC"),
			lacpKey:         types.StringValue("0"),
			loadBalanceAlgo: types.StringValue("CUSTOM"),
			flexUni:         types.BoolValue(true),
			wantErrors:      1,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			model := nullLagResourceModel()
			model.Mode = test.mode
			model.LacpKey = test.lacpKey
			model.LoadBalanceAlgo = test.loadBalanceAlgo
			model.FlexUni = test.flexUni
			if test.memberPorts != nil {
				model.MemberPorts = types.ListValueMust(types.StringType, test.memberPorts)
			}

			diagnostics := validateLagResourceModel(model)
			if got := len(diagnostics.Errors()); got != test.wantErrors {
				t.Fatalf("got %d validation errors, want %d: %v", got, test.wantErrors, diagnostics.Errors())
			}
		})
	}

	t.Run("vlacp members unknown", func(t *testing.T) {
		model := nullLagResourceModel()
		model.Mode = types.StringValue("VLACP")
		model.LacpKey = types.StringValue("200")
		model.LoadBalanceAlgo = types.StringValue("CUSTOM")
		model.FlexUni = types.BoolValue(false)
		model.MemberPorts = types.ListUnknown(types.StringType)

		if diagnostics := validateLagResourceModel(model); diagnostics.HasError() {
			t.Fatalf("unknown member ports must defer validation: %v", diagnostics.Errors())
		}
	})
}

func TestLagResourceValidateConfigID(t *testing.T) {
	for name, test := range map[string]struct {
		id        types.String
		wantError bool
	}{
		"empty":          {id: types.StringValue(""), wantError: true},
		"zero":           {id: types.StringValue("0"), wantError: true},
		"above maximum":  {id: types.StringValue("513"), wantError: true},
		"nonnumeric":     {id: types.StringValue("not-a-number"), wantError: true},
		"negative":       {id: types.StringValue("-1"), wantError: true},
		"sign prefix":    {id: types.StringValue("+1"), wantError: true},
		"whitespace":     {id: types.StringValue(" 1"), wantError: true},
		"fractional":     {id: types.StringValue("1.5"), wantError: true},
		"overflow":       {id: types.StringValue("18446744073709551616"), wantError: true},
		"minimum":        {id: types.StringValue("1")},
		"maximum":        {id: types.StringValue("512")},
		"valid":          {id: types.StringValue("10")},
		"leading zeroes": {id: types.StringValue("001")},
		"null":           {id: types.StringNull()},
		"unknown":        {id: types.StringUnknown()},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			resourceSchema := lagTestResourceSchema(ctx, t)
			model := nullLagResourceModel()
			model.Id = test.id
			var response resource.ValidateConfigResponse
			(&lagResource{}).ValidateConfig(ctx, resource.ValidateConfigRequest{
				Config: lagTestConfig(ctx, t, resourceSchema, model),
			}, &response)
			if response.Diagnostics.HasError() != test.wantError {
				t.Fatalf("validation errors = %v, want error %t", response.Diagnostics.Errors(), test.wantError)
			}
			if test.wantError {
				errors := response.Diagnostics.Errors()
				withPath, ok := errors[0].(interface{ Path() path.Path })
				if errors[0].Summary() != "Invalid LAG id" || !ok || !withPath.Path().Equal(path.Root("id")) {
					t.Fatalf("expected invalid ID attribute diagnostic, got %v", errors[0])
				}
			}
		})
	}
}

func TestLagResourceImportState(t *testing.T) {
	ctx := context.Background()
	resourceSchema := lagTestResourceSchema(ctx, t)
	for _, test := range []struct {
		id        string
		wantError bool
	}{
		{id: "1"},
		{id: "512"},
		{id: "10"},
		{id: "001"},
		{id: "", wantError: true},
		{id: "0", wantError: true},
		{id: "513", wantError: true},
		{id: "-1", wantError: true},
		{id: "+1", wantError: true},
		{id: " 1", wantError: true},
		{id: "1 ", wantError: true},
		{id: "1.5", wantError: true},
		{id: "not-a-number", wantError: true},
		{id: "18446744073709551616", wantError: true},
	} {
		t.Run(test.id, func(t *testing.T) {
			response := resource.ImportStateResponse{State: lagTestState(ctx, t, resourceSchema, nil)}
			(&lagResource{}).ImportState(ctx, resource.ImportStateRequest{ID: test.id}, &response)
			if response.Diagnostics.HasError() != test.wantError {
				t.Fatalf("diagnostics = %v, want error %t", response.Diagnostics, test.wantError)
			}
			if test.wantError {
				if !response.State.Raw.IsNull() {
					t.Fatal("invalid import ID must not initialize resource state")
				}
				if len(response.Diagnostics) != 1 || response.Diagnostics[0].Summary() != "Invalid LAG import ID" || !strings.Contains(response.Diagnostics[0].Detail(), "1..512") {
					t.Fatalf("expected import ID range diagnostic, got %v", response.Diagnostics)
				}
				return
			}
			var importedID types.String
			if diagnostics := response.State.GetAttribute(ctx, path.Root("id"), &importedID); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			if !importedID.Equal(types.StringValue(test.id)) {
				t.Fatalf("imported ID = %s, want %q", importedID, test.id)
			}
		})
	}
}

func TestLagResourceValidateConfigMembers(t *testing.T) {
	tests := map[string]struct {
		memberPorts types.List
		wantError   bool
		nullIndex   int
	}{
		"members omitted": {
			memberPorts: types.ListNull(types.StringType),
		},
		"members explicitly empty": {
			memberPorts: types.ListValueMust(types.StringType, []attr.Value{}),
		},
		"valid members": {
			memberPorts: types.ListValueMust(types.StringType, []attr.Value{types.StringValue("1:1"), types.StringValue("1:2")}),
		},
		"members unknown": {
			memberPorts: types.ListUnknown(types.StringType),
		},
		"unknown member": {
			memberPorts: types.ListValueMust(types.StringType, []attr.Value{types.StringValue("1:1"), types.StringUnknown()}),
		},
		"null member": {
			memberPorts: types.ListValueMust(types.StringType, []attr.Value{types.StringValue("1:1"), types.StringNull()}),
			wantError:   true,
			nullIndex:   1,
		},
		"null first member": {
			memberPorts: types.ListValueMust(types.StringType, []attr.Value{types.StringNull(), types.StringValue("1:1")}),
			wantError:   true,
		},
		"null after unknown member": {
			memberPorts: types.ListValueMust(types.StringType, []attr.Value{types.StringUnknown(), types.StringNull()}),
			wantError:   true,
			nullIndex:   1,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			resourceSchema := lagTestResourceSchema(ctx, t)
			model := nullLagResourceModel()
			model.Id = types.StringValue("10")
			model.Mode = types.StringValue("VLACP")
			model.LacpKey = types.StringValue("200")
			model.LoadBalanceAlgo = types.StringValue("CUSTOM")
			model.FlexUni = types.BoolValue(false)
			model.MemberPorts = test.memberPorts

			var response resource.ValidateConfigResponse
			(&lagResource{}).ValidateConfig(
				ctx,
				resource.ValidateConfigRequest{Config: lagTestConfig(ctx, t, resourceSchema, model)},
				&response,
			)
			if response.Diagnostics.HasError() != test.wantError {
				t.Fatalf("validation errors = %v, want error %t", response.Diagnostics.Errors(), test.wantError)
			}
			if test.wantError {
				errors := response.Diagnostics.Errors()
				if len(errors) != 1 || errors[0].Summary() != "Null LAG member port" {
					t.Fatalf("expected one null member-port diagnostic, got %v", errors)
				}
				withPath, ok := errors[0].(interface{ Path() path.Path })
				if !ok || !withPath.Path().Equal(path.Root("member_ports").AtListIndex(test.nullIndex)) {
					t.Fatalf("expected diagnostic for member_ports[%d], got %v", test.nullIndex, errors[0])
				}
			}
		})
	}
}

// TestLagResourceSchemaDocumentsKeyRules ensures the lacp_key documentation
// states the rules enforced at plan time instead of the generated text.
func TestLagResourceSchemaDocumentsKeyRules(t *testing.T) {
	var response resource.SchemaResponse
	(&lagResource{}).Schema(context.Background(), resource.SchemaRequest{}, &response)
	lacpKey, ok := response.Schema.Attributes["lacp_key"].(resourceschema.StringAttribute)
	if !ok {
		t.Fatal("lacp_key is not a string attribute")
	}
	for _, rule := range []string{"Required when `mode` is `LACP` or `VLACP`", "must then not be `\"0\"`", "For `STATIC`, omit it or set `\"0\"`", "`flex_uni`"} {
		if !strings.Contains(lacpKey.MarkdownDescription, rule) {
			t.Errorf("lacp_key MarkdownDescription does not state %q: %q", rule, lacpKey.MarkdownDescription)
		}
	}
	if !strings.Contains(lacpKey.Description, "Required when mode is LACP or VLACP") {
		t.Errorf("lacp_key Description does not state the LACP/VLACP rule: %q", lacpKey.Description)
	}
	for name, description := range map[string]string{
		"plain text": lacpKey.Description,
		"Markdown":   lacpKey.MarkdownDescription,
	} {
		if !strings.Contains(description, "On creation or replacement") || !strings.Contains(description, "do not rely on the old LAG's state") {
			t.Errorf("lacp_key %s does not state replacement responsibility: %q", name, description)
		}
	}
	memberPorts, ok := response.Schema.Attributes["member_ports"].(resourceschema.ListAttribute)
	if !ok {
		t.Fatal("member_ports is not a list attribute")
	}
	for name, description := range map[string]string{
		"plain text": memberPorts.Description,
		"Markdown":   memberPorts.MarkdownDescription,
	} {
		if !strings.Contains(description, "explicitly configure every member port") || !strings.Contains(description, "VLACP requires at least one explicitly configured member port") {
			t.Errorf("member_ports %s does not state replacement responsibility: %q", name, description)
		}
	}
	if !strings.Contains(response.Schema.MarkdownDescription, "You are responsible for explicitly configuring") ||
		!strings.Contains(response.Schema.MarkdownDescription, "when changing from `LACP` to `VLACP`") {
		t.Errorf("resource description does not document the replacement scenario: %q", response.Schema.MarkdownDescription)
	}
	for _, warning := range []string{
		"Adding a port to a LAG can remove its access VLAN membership",
		"Destroying the LAG does not restore",
		"explicitly reconfiguring the desired VLAN membership",
		"enables the switch's global VLACP setting",
		"On some switches, global VLACP remains enabled",
		"does not disable global VLACP on deletion",
		"verify that no other LAG requires it before disabling it",
	} {
		if !strings.Contains(response.Schema.MarkdownDescription, warning) {
			t.Errorf("resource description does not document device side effect %q", warning)
		}
	}
}

func TestLagResourceValidateConfigDefersMissingKey(t *testing.T) {
	tests := map[string]struct {
		mode      string
		lacpKey   types.String
		wantError bool
	}{
		"LACP without key":   {mode: "LACP", lacpKey: types.StringNull()},
		"VLACP without key":  {mode: "VLACP", lacpKey: types.StringNull()},
		"LACP with key":      {mode: "LACP", lacpKey: types.StringValue("100")},
		"LACP key unknown":   {mode: "LACP", lacpKey: types.StringUnknown()},
		"STATIC without key": {mode: "STATIC", lacpKey: types.StringNull()},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			resourceSchema := lagTestResourceSchema(ctx, t)
			model := nullLagResourceModel()
			model.Id = types.StringValue("10")
			model.Mode = types.StringValue(test.mode)
			model.LacpKey = test.lacpKey
			model.MemberPorts = types.ListValueMust(types.StringType, []attr.Value{types.StringValue("1:1")})

			var response resource.ValidateConfigResponse
			(&lagResource{}).ValidateConfig(
				ctx,
				resource.ValidateConfigRequest{Config: lagTestConfig(ctx, t, resourceSchema, model)},
				&response,
			)
			if response.Diagnostics.HasError() != test.wantError {
				t.Fatalf("validation errors = %v, want error %t", response.Diagnostics.Errors(), test.wantError)
			}
		})
	}
}

func TestLagResourceModifyPlanModeChangeFlexUni(t *testing.T) {
	for _, priorMode := range []string{"LACP", "VLACP", "STATIC"} {
		for name, configuredFlex := range map[string]types.Bool{
			"omitted":  types.BoolNull(),
			"enabled":  types.BoolValue(true),
			"disabled": types.BoolValue(false),
			"unknown":  types.BoolUnknown(),
		} {
			t.Run(priorMode+"/"+name, func(t *testing.T) {
				ctx := context.Background()
				resourceSchema := lagTestResourceSchema(ctx, t)
				state := nullLagResourceModel()
				state.Id = types.StringValue("10")
				state.Mode = types.StringValue(priorMode)
				state.FlexUni = types.BoolValue(true)
				config := nullLagResourceModel()
				config.Id = state.Id
				config.Mode = types.StringValue("STATIC")
				config.FlexUni = configuredFlex
				plan := *config
				if configuredFlex.IsNull() {
					plan.FlexUni = state.FlexUni
				}
				request := resource.ModifyPlanRequest{
					Config: lagTestConfig(ctx, t, resourceSchema, config),
					Plan:   lagTestPlan(ctx, t, resourceSchema, &plan),
					State:  lagTestState(ctx, t, resourceSchema, state),
				}
				response := resource.ModifyPlanResponse{Plan: request.Plan}
				(&lagResource{}).ModifyPlan(ctx, request, &response)
				wantError := name == "enabled" || (priorMode == "STATIC" && name == "omitted")
				if response.Diagnostics.HasError() != wantError {
					t.Fatalf("diagnostics = %v, want error %t", response.Diagnostics, wantError)
				}
				if wantError {
					withPath, ok := response.Diagnostics.Errors()[0].(interface{ Path() path.Path })
					if !ok || !withPath.Path().Equal(path.Root("flex_uni")) {
						t.Fatalf("expected flex_uni diagnostic, got %v", response.Diagnostics)
					}
				}
			})
		}
	}
}

func TestLagResourceModifyPlan(t *testing.T) {
	members := types.ListValueMust(types.StringType, []attr.Value{types.StringValue("1:1")})
	for name, test := range map[string]struct {
		mode       types.String
		key        types.String
		ports      types.List
		state      bool
		stateKey   types.String
		stateMode  types.String
		statePorts types.List
		stateID    string
		destroy    bool
		wantPath   string
	}{
		"LACP missing key":             {mode: types.StringValue("LACP"), wantPath: "lacp_key"},
		"VLACP missing key":            {mode: types.StringValue("VLACP"), ports: members, wantPath: "lacp_key"},
		"VLACP missing ports":          {mode: types.StringValue("VLACP"), key: types.StringValue("100"), wantPath: "member_ports"},
		"configured values":            {mode: types.StringValue("VLACP"), key: types.StringValue("100"), ports: members},
		"state values":                 {mode: types.StringValue("VLACP"), state: true, stateKey: types.StringValue("100"), statePorts: members},
		"LACP state key":               {mode: types.StringValue("LACP"), state: true, stateKey: types.StringValue("100")},
		"omitted mode from state":      {state: true, stateMode: types.StringValue("VLACP"), stateKey: types.StringValue("100"), wantPath: "member_ports"},
		"state missing key":            {mode: types.StringValue("LACP"), state: true, wantPath: "lacp_key"},
		"state missing ports":          {mode: types.StringValue("VLACP"), state: true, stateKey: types.StringValue("100"), wantPath: "member_ports"},
		"state empty ports":            {mode: types.StringValue("VLACP"), state: true, stateKey: types.StringValue("100"), statePorts: types.ListValueMust(types.StringType, []attr.Value{}), wantPath: "member_ports"},
		"state zero key":               {mode: types.StringValue("LACP"), state: true, stateKey: types.StringValue("0"), wantPath: "lacp_key"},
		"config overrides state":       {mode: types.StringValue("VLACP"), key: types.StringValue("200"), ports: members, state: true, stateKey: types.StringValue("100")},
		"empty config overrides state": {mode: types.StringValue("VLACP"), key: types.StringValue("200"), ports: types.ListValueMust(types.StringType, []attr.Value{}), state: true, statePorts: members, wantPath: "member_ports"},
		"unknown config":               {mode: types.StringValue("VLACP"), key: types.StringUnknown(), ports: types.ListUnknown(types.StringType), state: true, stateKey: types.StringValue("100"), statePorts: members},
		"unknown mode":                 {mode: types.StringUnknown()},
		"changed ID":                   {mode: types.StringValue("LACP"), state: true, stateID: "20", stateKey: types.StringValue("100"), wantPath: "lacp_key"},
		"STATIC":                       {mode: types.StringValue("STATIC")},
		"destroy":                      {mode: types.StringValue("VLACP"), destroy: true},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			resourceSchema := lagTestResourceSchema(ctx, t)
			config := nullLagResourceModel()
			config.Id = types.StringValue("10")
			config.Mode = test.mode
			config.LacpKey = test.key
			if test.ports.ElementType(ctx) != nil {
				config.MemberPorts = test.ports
			}
			planned := *config
			if config.LacpKey.IsNull() {
				planned.LacpKey = types.StringUnknown()
			}
			if config.MemberPorts.IsNull() {
				planned.MemberPorts = types.ListUnknown(types.StringType)
			}
			request := resource.ModifyPlanRequest{
				Config: lagTestConfig(ctx, t, resourceSchema, config),
				Plan:   lagTestPlan(ctx, t, resourceSchema, &planned),
				State:  lagTestState(ctx, t, resourceSchema, nil),
			}
			if test.state {
				state := nullLagResourceModel()
				state.Id = config.Id
				if test.stateID != "" {
					state.Id = types.StringValue(test.stateID)
				}
				state.Mode = test.stateMode
				state.LacpKey = test.stateKey
				if test.statePorts.ElementType(ctx) != nil {
					state.MemberPorts = test.statePorts
				}
				request.State = lagTestState(ctx, t, resourceSchema, state)
				if config.LacpKey.IsNull() && test.stateID == "" && !state.LacpKey.IsNull() {
					planned.LacpKey = state.LacpKey
				}
				if config.MemberPorts.IsNull() && test.stateID == "" && !state.MemberPorts.IsNull() {
					planned.MemberPorts = state.MemberPorts
				}
			}
			if test.destroy {
				request.Plan = lagTestPlan(ctx, t, resourceSchema, nil)
			}
			response := resource.ModifyPlanResponse{Plan: request.Plan}
			(&lagResource{}).ModifyPlan(ctx, request, &response)
			if response.Diagnostics.HasError() != (test.wantPath != "") {
				t.Fatalf("diagnostics = %v, want path %q", response.Diagnostics, test.wantPath)
			}
			if test.wantPath != "" {
				withPath, ok := response.Diagnostics.Errors()[0].(interface{ Path() path.Path })
				if !ok || !withPath.Path().Equal(path.Root(test.wantPath)) {
					t.Fatalf("wrong diagnostic path: %v", response.Diagnostics)
				}
			} else if !test.destroy {
				var actual lagResourceModel
				if diagnostics := response.Plan.Get(ctx, &actual); diagnostics.HasError() {
					t.Fatal(diagnostics)
				}
				if !actual.LacpKey.Equal(planned.LacpKey) || !actual.MemberPorts.Equal(planned.MemberPorts) {
					t.Fatalf("planned key/ports = %v/%v, want %v/%v", actual.LacpKey, actual.MemberPorts, planned.LacpKey, planned.MemberPorts)
				}
			}
		})
	}
}

// TestValidateLagTransitionRejectsFlexChangeWithZeroKey ensures an in-place
// flex-uni change is rejected while the current or planned key is zero.
func TestValidateLagTransitionRejectsFlexChangeWithZeroKey(t *testing.T) {
	state := nullLagResourceModel()
	state.LacpKey = types.StringValue("0")
	state.FlexUni = types.BoolValue(true)
	plan := nullLagResourceModel()
	*plan = *state
	plan.FlexUni = types.BoolValue(false)

	if diagnostics := validateLagTransition(state, plan); !diagnostics.HasError() {
		t.Fatal("changing flex_uni with lacp_key zero must fail")
	}

	plan.FlexUni = types.BoolValue(true)
	if diagnostics := validateLagTransition(state, plan); diagnostics.HasError() {
		t.Fatalf("unchanged flex_uni unexpectedly failed: %v", diagnostics.Errors())
	}
}

// TestLagResourceRequests verifies create conversion preserves explicit empty
// values and update conversion emits only changed PATCH-supported fields.
func TestLagResourceRequests(t *testing.T) {
	ctx := context.Background()
	memberPorts := types.ListValueMust(types.StringType, []attr.Value{})
	model := lagResourceModel{
		Id:              types.StringValue("10"),
		Name:            types.StringValue(""),
		MemberPorts:     memberPorts,
		LacpKey:         types.StringNull(),
		LoadBalanceAlgo: types.StringValue("CUSTOM"),
		Mode:            types.StringValue("LACP"),
		FlexUni:         types.BoolValue(false),
	}

	create, diagnostics := (&lagResource{}).createRequest(ctx, &model)
	if diagnostics.HasError() {
		t.Fatalf("create request conversion failed: %v", diagnostics.Errors())
	}
	if create.Name == nil || *create.Name != "" {
		t.Fatalf("explicit empty name was not preserved: %#v", create)
	}
	if create.MemberPorts == nil || len(*create.MemberPorts) != 0 {
		t.Fatalf("explicit empty member list was not preserved: %#v", create)
	}
	if create.LACPKey != nil {
		t.Fatalf("null lacp_key was not omitted: %#v", create)
	}

	state := model
	plan := model
	plan.Name = types.StringValue("renamed")
	update := (&lagResource{}).updateRequest(&state, &plan)
	rawUpdate, err := json.Marshal(update)
	if err != nil {
		t.Fatalf("marshal update request: %s", err)
	}
	var updateBody map[string]any
	if err := json.Unmarshal(rawUpdate, &updateBody); err != nil {
		t.Fatalf("decode update request: %s", err)
	}
	if _, ok := updateBody["flexUni"]; ok {
		t.Fatalf("unchanged flexUni was included: %#v", updateBody)
	}
	if value, ok := updateBody["name"]; !ok || value != "renamed" {
		t.Fatalf("changed name was not included: %#v", updateBody)
	}
	for _, immutable := range []string{"lagId", "memberPorts", "mode"} {
		if _, ok := updateBody[immutable]; ok {
			t.Fatalf("immutable field %q included in update: %#v", immutable, updateBody)
		}
	}

	state.FlexUni = types.BoolValue(true)
	plan = state
	plan.Name = types.StringValue("renamed-again")
	update = (&lagResource{}).updateRequest(&state, &plan)
	rawUpdate, err = json.Marshal(update)
	if err != nil {
		t.Fatalf("marshal flex-uni-preserving update request: %s", err)
	}
	if err := json.Unmarshal(rawUpdate, &updateBody); err != nil {
		t.Fatalf("decode flex-uni-preserving update request: %s", err)
	}
	if value, ok := updateBody["flexUni"]; !ok || value != true {
		t.Fatalf("enabled flexUni was not preserved in PATCH: %#v", updateBody)
	}
}

// TestLagResourceCreateAndRead verifies the missing-LAG sequence of preflight
// GET, POST, flex-uni PATCH, and final GET, including refreshed state values.
func TestLagResourceCreateAndRead(t *testing.T) {
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		requestCount++
		if req.URL.RawQuery != "" {
			t.Errorf("unexpected query: %s", req.URL.RawQuery)
		}
		switch requestCount {
		case 1:
			if req.Method != http.MethodGet || req.URL.Path != lagBasePath+"/10" {
				t.Errorf("unexpected preflight request: %s %s", req.Method, req.URL.Path)
			}
			http.NotFound(resp, req)
		case 2:
			if req.Method != http.MethodPost || req.URL.Path != lagBasePath {
				t.Errorf("unexpected create request: %s %s", req.Method, req.URL.Path)
			}
			var body map[string]any
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Errorf("decode create body: %s", err)
			}
			if body["lagId"] != "10" || body["mode"] != "LACP" {
				t.Errorf("unexpected create body: %#v", body)
			}
			resp.WriteHeader(http.StatusNoContent)
		case 3:
			if req.Method != http.MethodPatch || req.URL.Path != lagBasePath+"/10" {
				t.Errorf("unexpected flex-uni request: %s %s", req.Method, req.URL.Path)
			}
			var body map[string]any
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Errorf("decode flex-uni body: %s", err)
			}
			if value, ok := body["flexUni"]; !ok || value != true || len(body) != 1 {
				t.Errorf("unexpected flex-uni body: %#v", body)
			}
			resp.WriteHeader(http.StatusNoContent)
		case 4:
			if req.Method != http.MethodGet || req.URL.Path != lagBasePath+"/10" {
				t.Errorf("unexpected read request: %s %s", req.Method, req.URL.Path)
			}
			resp.Header().Set("Content-Type", "application/json")
			_, _ = resp.Write([]byte(`{"lagId":"10","name":"uplink","memberPorts":["1:3","1:4"],"mode":"LACP","dynamic":false,"origin":"CONFIG","flexUni":true}`))
		default:
			t.Errorf("unexpected additional request: %s %s", req.Method, req.URL.Path)
		}
	}))
	defer server.Close()

	ctx := context.Background()
	var schemaResponse resource.SchemaResponse
	(&lagResource{}).Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
	resourceSchema := schemaResponse.Schema
	plan := tfsdk.Plan{Schema: resourceSchema}
	model := nullLagResourceModel()
	model.Id = types.StringValue("10")
	model.Name = types.StringValue("uplink")
	model.MemberPorts = types.ListValueMust(types.StringType, []attr.Value{types.StringValue("1:4"), types.StringValue("1:3")})
	model.Mode = types.StringValue("LACP")
	model.FlexUni = types.BoolValue(true)
	if diagnostics := plan.Set(ctx, model); diagnostics.HasError() {
		t.Fatalf("initialize plan: %v", diagnostics.Errors())
	}

	response := resource.CreateResponse{State: tfsdk.State{Schema: resourceSchema}}
	(&lagResource{client: client.New(server.URL, "", "", false)}).Create(ctx, resource.CreateRequest{Plan: plan}, &response)
	if response.Diagnostics.HasError() {
		t.Fatalf("create failed: %v", response.Diagnostics.Errors())
	}
	if requestCount != 4 {
		t.Fatalf("got %d requests, want 4", requestCount)
	}

	var state lagResourceModel
	if diagnostics := response.State.Get(ctx, &state); diagnostics.HasError() {
		t.Fatalf("decode state: %v", diagnostics.Errors())
	}
	if state.Id.ValueString() != "10" || state.Name.ValueString() != "uplink" || state.Dynamic.ValueBool() || !state.FlexUni.ValueBool() {
		t.Fatalf("unexpected state: %#v", state)
	}
	var ports []string
	if diagnostics := state.MemberPorts.ElementsAs(ctx, &ports, false); diagnostics.HasError() || len(ports) != 2 || ports[0] != "1:4" || ports[1] != "1:3" {
		t.Fatalf("unexpected member ports: %#v (%v)", ports, diagnostics.Errors())
	}
}

// TestLagResourceCreateTracksLagAfterFlexUniFailure verifies a successful POST
// followed by a failed flex-uni PATCH is refreshed into Terraform state.
func TestLagResourceCreateTracksLagAfterFlexUniFailure(t *testing.T) {
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requestCount++
		switch requestCount {
		case 1:
			assertLagRequest(t, request, http.MethodGet, lagBasePath+"/10", nil)
			http.NotFound(response, request)
		case 2:
			assertLagRequest(t, request, http.MethodPost, lagBasePath, nil)
			response.WriteHeader(http.StatusNoContent)
		case 3:
			assertLagRequest(t, request, http.MethodPatch, lagBasePath+"/10", map[string]any{"flexUni": true})
			http.Error(response, `{"errorMessage":"flex-uni failed"}`, http.StatusInternalServerError)
		default:
			t.Errorf("unexpected additional request: %s %s", request.Method, request.URL.Path)
		}
	}))
	defer server.Close()

	ctx := context.Background()
	resourceSchema := lagTestResourceSchema(ctx, t)
	model := nullLagResourceModel()
	model.Id = types.StringValue("10")
	model.Name = types.StringValue("uplink")
	model.MemberPorts = types.ListValueMust(types.StringType, []attr.Value{types.StringValue("1:1")})
	model.LacpKey = types.StringValue("100")
	model.LoadBalanceAlgo = types.StringValue("CUSTOM")
	model.Mode = types.StringValue("LACP")
	model.FlexUni = types.BoolValue(true)

	response := resource.CreateResponse{State: tfsdk.State{Schema: resourceSchema}}
	(&lagResource{client: client.New(server.URL, "", "", false)}).Create(
		ctx,
		resource.CreateRequest{Plan: lagTestPlan(ctx, t, resourceSchema, model)},
		&response,
	)
	if !response.Diagnostics.HasError() {
		t.Fatal("create should report the failed flex-uni PATCH")
	}
	if requestCount != 3 {
		t.Fatalf("got %d requests, want GET, POST, PATCH without recovery requests", requestCount)
	}

	var state lagResourceModel
	if diagnostics := response.State.Get(ctx, &state); diagnostics.HasError() {
		t.Fatalf("decode partial create state: %v", diagnostics.Errors())
	}
	if state.Id.ValueString() != "10" || state.Name.ValueString() != "uplink" || state.FlexUni.ValueBool() {
		t.Fatalf("unexpected partial create state: %#v", state)
	}
}

func TestLagResourceCreateKeepsStateAfterReadFailure(t *testing.T) {
	for _, flexUni := range []bool{false, true} {
		t.Run(fmt.Sprintf("flex_uni=%t", flexUni), func(t *testing.T) {
			requestCount := 0
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				requestCount++
				switch requestCount {
				case 1:
					assertLagRequest(t, request, http.MethodGet, lagBasePath+"/10", nil)
					http.NotFound(response, request)
				case 2:
					assertLagRequest(t, request, http.MethodPost, lagBasePath, nil)
					response.WriteHeader(http.StatusNoContent)
				case 3:
					if flexUni {
						assertLagRequest(t, request, http.MethodPatch, lagBasePath+"/10", map[string]any{"flexUni": true})
						response.WriteHeader(http.StatusNoContent)
						return
					}
					assertLagRequest(t, request, http.MethodGet, lagBasePath+"/10", nil)
					http.Error(response, `{"errorMessage":"read failed"}`, http.StatusInternalServerError)
				case 4:
					if !flexUni {
						t.Error("unexpected additional request without flex-uni")
					}
					assertLagRequest(t, request, http.MethodGet, lagBasePath+"/10", nil)
					http.Error(response, `{"errorMessage":"read failed"}`, http.StatusInternalServerError)
				default:
					t.Errorf("unexpected additional request: %s %s", request.Method, request.URL.Path)
				}
			}))
			defer server.Close()
			ctx := context.Background()
			resourceSchema := lagTestResourceSchema(ctx, t)
			model := nullLagResourceModel()
			model.Id = types.StringValue("10")
			model.Mode = types.StringValue("LACP")
			model.LacpKey = types.StringValue("100")
			model.FlexUni = types.BoolValue(flexUni)
			response := resource.CreateResponse{State: tfsdk.State{Schema: resourceSchema}}
			(&lagResource{client: client.New(server.URL, "", "", false)}).Create(ctx,
				resource.CreateRequest{Plan: lagTestPlan(ctx, t, resourceSchema, model)}, &response)
			wantRequests := 3
			if flexUni {
				wantRequests++
			}
			if !response.Diagnostics.HasError() || requestCount != wantRequests {
				t.Fatalf("expected one failed final read and no cleanup; requests=%d, errors=%v", requestCount, response.Diagnostics.Errors())
			}
			var state lagResourceModel
			if diagnostics := response.State.Get(ctx, &state); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			if state.Id.ValueString() != "10" || state.FlexUni.ValueBool() != flexUni {
				t.Fatalf("created identity and successfully configured flex-uni must remain in state: %#v", state)
			}
		})
	}
}

func TestLagResourceCreateSavesUnknownValuesAfterPost(t *testing.T) {
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requestCount++
		switch requestCount {
		case 1:
			assertLagRequest(t, request, http.MethodGet, lagBasePath+"/10", nil)
			http.NotFound(response, request)
		case 2:
			assertLagRequest(t, request, http.MethodPost, lagBasePath, nil)
			response.WriteHeader(http.StatusNoContent)
		case 3:
			assertLagRequest(t, request, http.MethodGet, lagBasePath+"/10", nil)
			http.Error(response, `{"errorMessage":"read failed"}`, http.StatusInternalServerError)
		default:
			t.Errorf("unexpected additional request: %s %s", request.Method, request.URL.Path)
		}
	}))
	defer server.Close()

	ctx := context.Background()
	resourceSchema := lagTestResourceSchema(ctx, t)
	model := nullLagResourceModel()
	model.Id = types.StringValue("10")
	model.Name = types.StringUnknown()
	model.MemberPorts = types.ListUnknown(types.StringType)
	model.LacpKey = types.StringUnknown()
	model.LoadBalanceAlgo = types.StringUnknown()
	model.Mode = types.StringUnknown()
	model.Dynamic = types.BoolUnknown()
	model.Origin = types.StringUnknown()
	model.FlexUni = types.BoolUnknown()

	response := resource.CreateResponse{State: tfsdk.State{Schema: resourceSchema}}
	(&lagResource{client: client.New(server.URL, "", "", false)}).Create(
		ctx,
		resource.CreateRequest{Plan: lagTestPlan(ctx, t, resourceSchema, model)},
		&response,
	)
	if !response.Diagnostics.HasError() {
		t.Fatal("create should report the failed final GET")
	}
	if requestCount != 3 {
		t.Fatalf("got %d requests, want GET, POST, failed GET without cleanup", requestCount)
	}

	var state lagResourceModel
	if diagnostics := response.State.Get(ctx, &state); diagnostics.HasError() {
		t.Fatalf("decode fallback create state: %v", diagnostics.Errors())
	}
	if state.Id.ValueString() != "10" || state.Dynamic.ValueBool() || state.Origin.ValueString() != "CONFIG" || state.FlexUni.ValueBool() {
		t.Fatalf("unexpected fallback create state: %#v", state)
	}
}

func TestLagMemberPortsEqual(t *testing.T) {
	state := nullLagResourceModel()
	state.Mode = types.StringValue("LACP")
	state.MemberPorts = types.ListValueMust(types.StringType, []attr.Value{types.StringValue("1:3"), types.StringValue("1:4")})

	plan := nullLagResourceModel()
	plan.Mode = types.StringValue("LACP")
	plan.MemberPorts = types.ListValueMust(types.StringType, []attr.Value{types.StringValue("1:4"), types.StringValue("1:3")})
	if !lagMemberPortsEqual(state.MemberPorts, plan.MemberPorts) {
		t.Fatal("member-port ordering alone must not require LAG recreation")
	}

	plan.MemberPorts = types.ListValueMust(types.StringType, []attr.Value{types.StringValue("1:4"), types.StringValue("1:5")})
	if lagMemberPortsEqual(state.MemberPorts, plan.MemberPorts) {
		t.Fatal("a membership change must require LAG recreation")
	}
}

// TestLagResourceCreateAdoptsMatchingExistingLag verifies a matching remote LAG
// is populated into Terraform state without POST, PATCH, or DELETE requests.
func TestLagResourceCreateAdoptsMatchingExistingLag(t *testing.T) {
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		requestCount++
		if req.Method != http.MethodGet || req.URL.Path != lagBasePath+"/10" {
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
		}
		resp.Header().Set("Content-Type", "application/json")
		_, _ = resp.Write([]byte(`{"lagId":"10","name":"uplink","memberPorts":["1:1"],"lacpKey":"100","loadBalanceAlgo":"CUSTOM","mode":"LACP","dynamic":false,"origin":"CONFIG","flexUni":true}`))
	}))
	defer server.Close()

	ctx := context.Background()
	resourceSchema := lagTestResourceSchema(ctx, t)
	model := nullLagResourceModel()
	model.Id = types.StringValue("10")
	model.Name = types.StringValue("uplink")
	model.MemberPorts = types.ListValueMust(types.StringType, []attr.Value{types.StringValue("1:1")})
	model.LacpKey = types.StringValue("100")
	model.LoadBalanceAlgo = types.StringValue("CUSTOM")
	model.Mode = types.StringValue("LACP")
	model.FlexUni = types.BoolValue(true)

	request := resource.CreateRequest{Plan: lagTestPlan(ctx, t, resourceSchema, model), Config: lagTestConfig(ctx, t, resourceSchema, model)}
	response := resource.CreateResponse{State: tfsdk.State{Schema: resourceSchema}}
	(&lagResource{client: client.New(server.URL, "", "", false)}).Create(ctx, request, &response)
	if response.Diagnostics.HasError() {
		t.Fatalf("create failed: %v", response.Diagnostics.Errors())
	}
	if requestCount != 1 {
		t.Fatalf("got %d requests, want one GET", requestCount)
	}

	var state lagResourceModel
	if diagnostics := response.State.Get(ctx, &state); diagnostics.HasError() {
		t.Fatalf("decode state: %v", diagnostics.Errors())
	}
	if state.Id.ValueString() != "10" || state.Name.ValueString() != "uplink" || !state.FlexUni.ValueBool() {
		t.Fatalf("unexpected adopted state: %#v", state)
	}
}

// TestLagResourceDelete verifies a flex-uni-enabled LAG is disabled by PATCH
// before the resource sends DELETE.
func TestLagResourceDelete(t *testing.T) {
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		requestCount++
		if req.URL.Path != lagBasePath+"/10" || req.URL.RawQuery != "" {
			t.Errorf("unexpected delete request path: %s %s?%s", req.Method, req.URL.Path, req.URL.RawQuery)
		}
		switch requestCount {
		case 1:
			if req.Method != http.MethodPatch {
				t.Errorf("got method %s, want PATCH", req.Method)
			}
			var body map[string]any
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Errorf("decode flex-uni body: %s", err)
			}
			if value, ok := body["flexUni"]; !ok || value != false || len(body) != 1 {
				t.Errorf("unexpected flex-uni body: %#v", body)
			}
		case 2:
			if req.Method != http.MethodDelete {
				t.Errorf("got method %s, want DELETE", req.Method)
			}
		default:
			t.Errorf("unexpected additional request: %s %s", req.Method, req.URL.Path)
		}
		resp.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	ctx := context.Background()
	resourceSchema := gen_rs_lag.LagResourceSchema(ctx)
	state := tfsdk.State{Schema: resourceSchema}
	model := nullLagResourceModel()
	model.Id = types.StringValue("10")
	model.FlexUni = types.BoolValue(true)
	if diagnostics := state.Set(ctx, model); diagnostics.HasError() {
		t.Fatalf("initialize state: %v", diagnostics.Errors())
	}

	var response resource.DeleteResponse
	(&lagResource{client: client.New(server.URL, "", "", false)}).Delete(ctx, resource.DeleteRequest{State: state}, &response)
	if response.Diagnostics.HasError() {
		t.Fatalf("delete failed: %v", response.Diagnostics.Errors())
	}
	if requestCount != 2 {
		t.Fatalf("got %d requests, want 2", requestCount)
	}
}

// TestLagResourceDeleteIgnoresMissingLagDuringFlexUniDisable verifies a 404
// from the pre-delete flex-uni PATCH is treated as an already-deleted LAG.
func TestLagResourceDeleteIgnoresMissingLagDuringFlexUniDisable(t *testing.T) {
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requestCount++
		assertLagRequest(t, request, http.MethodPatch, lagBasePath+"/10", map[string]any{"flexUni": false})
		http.NotFound(response, request)
	}))
	defer server.Close()

	ctx := context.Background()
	resourceSchema := gen_rs_lag.LagResourceSchema(ctx)
	state := tfsdk.State{Schema: resourceSchema}
	model := nullLagResourceModel()
	model.Id = types.StringValue("10")
	model.FlexUni = types.BoolValue(true)
	if diagnostics := state.Set(ctx, model); diagnostics.HasError() {
		t.Fatalf("initialize state: %v", diagnostics.Errors())
	}

	var response resource.DeleteResponse
	(&lagResource{client: client.New(server.URL, "", "", false)}).Delete(
		ctx,
		resource.DeleteRequest{State: state},
		&response,
	)
	if response.Diagnostics.HasError() {
		t.Fatalf("delete failed: %v", response.Diagnostics.Errors())
	}
	if requestCount != 1 {
		t.Fatalf("got %d requests, want one PATCH", requestCount)
	}
}

// TestLagResourceUpdateAdoptsMatchingLiveLag verifies Update checks the API
// before acting when saved Terraform state is stale but the plan is satisfied.
func TestLagResourceUpdateAdoptsMatchingLiveLag(t *testing.T) {
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		requestCount++
		assertLagRequest(t, req, http.MethodGet, lagBasePath+"/10", nil)
		resp.Header().Set("Content-Type", "application/json")
		_, _ = resp.Write([]byte(`{"lagId":"10","name":"renamed","memberPorts":[],"lacpKey":"100","loadBalanceAlgo":"CUSTOM","mode":"LACP","dynamic":false,"origin":"CONFIG","flexUni":true}`))
	}))
	defer server.Close()

	ctx := context.Background()
	resourceSchema := lagTestResourceSchema(ctx, t)
	stateModel := nullLagResourceModel()
	stateModel.Id = types.StringValue("10")
	stateModel.Name = types.StringValue("uplink")
	stateModel.MemberPorts = types.ListValueMust(types.StringType, []attr.Value{})
	stateModel.LacpKey = types.StringValue("100")
	stateModel.LoadBalanceAlgo = types.StringValue("CUSTOM")
	stateModel.Mode = types.StringValue("LACP")
	stateModel.FlexUni = types.BoolValue(true)

	planModel := nullLagResourceModel()
	*planModel = *stateModel
	planModel.Name = types.StringValue("renamed")

	request := resource.UpdateRequest{
		State: lagTestState(ctx, t, resourceSchema, stateModel),
		Plan:  lagTestPlan(ctx, t, resourceSchema, planModel),
	}
	response := resource.UpdateResponse{State: tfsdk.State{Schema: resourceSchema}}
	(&lagResource{client: client.New(server.URL, "", "", false)}).Update(ctx, request, &response)
	if response.Diagnostics.HasError() {
		t.Fatalf("update failed: %v", response.Diagnostics.Errors())
	}
	if requestCount != 1 {
		t.Fatalf("got %d requests, want one GET", requestCount)
	}

	var state lagResourceModel
	if diagnostics := response.State.Get(ctx, &state); diagnostics.HasError() {
		t.Fatalf("decode state: %v", diagnostics.Errors())
	}
	if state.Name.ValueString() != "renamed" {
		t.Fatalf("unexpected adopted state: %#v", state)
	}
}

// TestLagResourceUpdatePreservesEnabledFlexUni verifies VOSS receives
// flexUni=true when PATCH changes another field on a flex-uni-enabled LAG.
func TestLagResourceUpdatePreservesEnabledFlexUni(t *testing.T) {
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		requestCount++
		switch requestCount {
		case 1:
			assertLagRequest(t, req, http.MethodGet, lagBasePath+"/10", nil)
			resp.Header().Set("Content-Type", "application/json")
			_, _ = resp.Write([]byte(`{"lagId":"10","name":"uplink","memberPorts":[],"lacpKey":"100","loadBalanceAlgo":"CUSTOM","mode":"LACP","dynamic":false,"origin":"CONFIG","flexUni":true}`))
		case 2:
			assertLagRequest(t, req, http.MethodPatch, lagBasePath+"/10", map[string]any{
				"name": "renamed", "flexUni": true,
			})
			resp.WriteHeader(http.StatusNoContent)
		case 3:
			assertLagRequest(t, req, http.MethodGet, lagBasePath+"/10", nil)
			resp.Header().Set("Content-Type", "application/json")
			_, _ = resp.Write([]byte(`{"lagId":"10","name":"renamed","memberPorts":[],"lacpKey":"100","loadBalanceAlgo":"CUSTOM","mode":"LACP","dynamic":false,"origin":"CONFIG","flexUni":true}`))
		default:
			t.Errorf("unexpected additional request: %s %s", req.Method, req.URL.Path)
		}
	}))
	defer server.Close()

	ctx := context.Background()
	resourceSchema := lagTestResourceSchema(ctx, t)
	stateModel := nullLagResourceModel()
	stateModel.Id = types.StringValue("10")
	stateModel.Name = types.StringValue("uplink")
	stateModel.MemberPorts = types.ListValueMust(types.StringType, []attr.Value{})
	stateModel.LacpKey = types.StringValue("100")
	stateModel.LoadBalanceAlgo = types.StringValue("CUSTOM")
	stateModel.Mode = types.StringValue("LACP")
	stateModel.FlexUni = types.BoolValue(true)

	planModel := nullLagResourceModel()
	*planModel = *stateModel
	planModel.Name = types.StringValue("renamed")

	request := resource.UpdateRequest{
		State: lagTestState(ctx, t, resourceSchema, stateModel),
		Plan:  lagTestPlan(ctx, t, resourceSchema, planModel),
	}
	response := resource.UpdateResponse{State: tfsdk.State{Schema: resourceSchema}}
	(&lagResource{client: client.New(server.URL, "", "", false)}).Update(ctx, request, &response)
	if response.Diagnostics.HasError() {
		t.Fatalf("update failed: %v", response.Diagnostics.Errors())
	}
	if requestCount != 3 {
		t.Fatalf("got %d requests, want 3", requestCount)
	}
}

// assertLagRequest compares an observed request's method, path, and JSON body.
func assertLagRequest(t *testing.T, req *http.Request, method, requestPath string, wantBody map[string]any) {
	t.Helper()
	if req.Method != method || req.URL.Path != requestPath {
		t.Errorf("unexpected request: %s %s, want %s %s", req.Method, req.URL.Path, method, requestPath)
	}
	if wantBody == nil {
		return
	}
	var body map[string]any
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		t.Errorf("decode request body: %s", err)
		return
	}
	if got, want := fmt.Sprint(body), fmt.Sprint(wantBody); got != want {
		t.Errorf("unexpected request body: got %s, want %s", got, want)
	}
}

// lagTestResourceSchema builds the runtime LAG schema or fails the test.
func lagTestResourceSchema(ctx context.Context, t *testing.T) resourceschema.Schema {
	t.Helper()
	var response resource.SchemaResponse
	(&lagResource{}).Schema(ctx, resource.SchemaRequest{}, &response)
	if response.Diagnostics.HasError() {
		t.Fatalf("build resource schema: %v", response.Diagnostics.Errors())
	}
	return response.Schema
}

// lagTestState encodes a model into framework state or fails the test.
func lagTestState(ctx context.Context, t *testing.T, resourceSchema resourceschema.Schema, model *lagResourceModel) tfsdk.State {
	t.Helper()
	state := tfsdk.State{Schema: resourceSchema}
	if diagnostics := state.Set(ctx, model); diagnostics.HasError() {
		t.Fatalf("initialize state: %v", diagnostics.Errors())
	}
	return state
}

// lagTestPlan encodes a model into a framework plan or fails the test.
func lagTestPlan(ctx context.Context, t *testing.T, resourceSchema resourceschema.Schema, model *lagResourceModel) tfsdk.Plan {
	t.Helper()
	plan := tfsdk.Plan{Schema: resourceSchema}
	if diagnostics := plan.Set(ctx, model); diagnostics.HasError() {
		t.Fatalf("initialize plan: %v", diagnostics.Errors())
	}
	return plan
}

// lagTestConfig encodes a model into framework configuration or fails the test.
func lagTestConfig(ctx context.Context, t *testing.T, resourceSchema resourceschema.Schema, model *lagResourceModel) tfsdk.Config {
	t.Helper()
	var configValue basetypes.ObjectValue
	if diagnostics := tfsdk.ValueFrom(ctx, model, resourceSchema.Type(), &configValue); diagnostics.HasError() {
		t.Fatalf("initialize config: %v", diagnostics.Errors())
	}
	rawConfig, err := configValue.ToTerraformValue(ctx)
	if err != nil {
		t.Fatalf("convert config to Terraform value: %s", err)
	}
	return tfsdk.Config{Raw: rawConfig, Schema: resourceSchema}
}

// TestLagResourceReadRemovesMissingResource verifies a 404 during refresh
// removes the LAG from Terraform state instead of returning an error.
func TestLagResourceReadRemovesMissingResource(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()

	ctx := context.Background()
	resourceSchema := gen_rs_lag.LagResourceSchema(ctx)
	state := tfsdk.State{Schema: resourceSchema}
	model := nullLagResourceModel()
	model.Id = types.StringValue("10")
	if diagnostics := state.Set(ctx, model); diagnostics.HasError() {
		t.Fatalf("initialize state: %v", diagnostics.Errors())
	}
	response := resource.ReadResponse{State: tfsdk.State{Schema: resourceSchema}}
	(&lagResource{client: client.New(server.URL, "", "", false)}).Read(ctx, resource.ReadRequest{State: state}, &response)
	if response.Diagnostics.HasError() {
		t.Fatalf("read failed: %v", response.Diagnostics.Errors())
	}
	if !response.State.Raw.IsNull() {
		t.Fatalf("state was not removed after 404: %#v", response.State.Raw)
	}
}

// nullLagResourceModel returns a fully typed null model for test setup.
func nullLagResourceModel() *lagResourceModel {
	return &lagResourceModel{
		Dynamic:         types.BoolNull(),
		FlexUni:         types.BoolNull(),
		Id:              types.StringNull(),
		LacpKey:         types.StringNull(),
		LoadBalanceAlgo: types.StringNull(),
		MemberPorts:     types.ListNull(types.StringType),
		Mode:            types.StringNull(),
		Name:            types.StringNull(),
		Origin:          types.StringNull(),
	}
}

// TestLagResourceReadKeepsRequestedID checks that the id the device returns
// does not replace the resource identity, which builds every later request
// path: a returned ".." would make the next DELETE address the collection.
func TestLagResourceReadKeepsRequestedID(t *testing.T) {
	requests := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requests = append(requests, request.Method+" "+request.URL.Path)
		if request.URL.Path == "/v0/state/openapi" {
			fmt.Fprint(response, `{"application":"0.1.14.7"}`)
			return
		}
		fmt.Fprint(response, `{"lagId":"..","name":"uplink"}`)
	}))
	defer server.Close()

	model := nullLagResourceModel()
	model.Id = types.StringValue("10")
	instance := &lagResource{client: client.New(server.URL, "", "", false)}
	if err := instance.read(context.Background(), model); err != nil {
		t.Fatal(err)
	}
	if model.Id.ValueString() != "10" || model.Name.ValueString() != "uplink" {
		t.Fatalf("id = %v, name = %v", model.Id, model.Name)
	}
	requestPath, err := instance.resourcePath(model)
	if err != nil || requestPath != lagBasePath+"/10" {
		t.Fatalf("resourcePath = %q, %v", requestPath, err)
	}
}
