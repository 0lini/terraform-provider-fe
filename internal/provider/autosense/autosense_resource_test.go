// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package autosense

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
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	datasourceschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	fakedevice "terraform-provider-fe/internal/acceptance_tests/fake_device"
	gen_rs_autosense "terraform-provider-fe/internal/provider/autosense/generated/resource_autosense"
	"terraform-provider-fe/internal/provider/client"
)

func TestAutosenseResourceImportState(t *testing.T) {
	ctx := context.Background()
	resourceSchema := gen_rs_autosense.AutosenseResourceSchema(ctx)
	for _, id := range []string{"global", "", "GLOBAL", "Global", " global", "global ", "global\n", "1", "1:1"} {
		t.Run(fmt.Sprintf("%q", id), func(t *testing.T) {
			response := resource.ImportStateResponse{State: tfsdk.State{Schema: resourceSchema}}
			(&autosenseResource{}).ImportState(ctx, resource.ImportStateRequest{ID: id}, &response)
			if id != "global" {
				if !response.Diagnostics.HasError() {
					t.Fatal("expected an invalid import ID error")
				}
				if !response.State.Raw.IsNull() {
					t.Fatal("invalid import ID must not initialize state")
				}
				return
			}
			if response.Diagnostics.HasError() {
				t.Fatal(response.Diagnostics)
			}
			if response.State.Raw.IsNull() {
				t.Fatal("valid import ID must initialize state")
			}
		})
	}
}

// TestAutosenseResourceSchema verifies the generated singleton schema and
// confirms global Autosense does not expose a keyed id attribute.
func TestAutosenseResourceSchema(t *testing.T) {
	ctx := context.Background()
	var schemaResponse resource.SchemaResponse
	(&autosenseResource{}).Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
	if schemaResponse.Diagnostics.HasError() {
		t.Fatal(schemaResponse.Diagnostics)
	}
	resourceSchema := schemaResponse.Schema
	if diagnostics := resourceSchema.ValidateImplementation(ctx); diagnostics.HasError() {
		t.Fatalf("schema implementation validation failed: %v", diagnostics.Errors())
	}
	if _, ok := resourceSchema.Attributes["id"]; ok {
		t.Fatal("global autosense resource must not expose an id attribute")
	}
	type attributeGroup struct {
		attributes map[string]schema.Attribute
		prefix     string
	}
	attributeGroups := []attributeGroup{{attributes: resourceSchema.Attributes}}
	for len(attributeGroups) > 0 {
		group := attributeGroups[0]
		attributeGroups = attributeGroups[1:]
		for name, attribute := range group.attributes {
			attributeName := group.prefix + name
			var count int
			switch typed := attribute.(type) {
			case schema.BoolAttribute:
				count = len(typed.PlanModifiers)
			case schema.Int64Attribute:
				count = len(typed.PlanModifiers)
			case schema.StringAttribute:
				count = len(typed.PlanModifiers)
			case schema.SingleNestedAttribute:
				count = len(typed.PlanModifiers)
				attributeGroups = append(attributeGroups, attributeGroup{attributes: typed.Attributes, prefix: attributeName + "."})
			default:
				t.Fatalf("unexpected attribute %s: %T", attributeName, attribute)
			}
			want := 0
			_, isObject := attribute.(schema.SingleNestedAttribute)
			if attribute.IsOptional() && attribute.IsComputed() && attributeName != "isis.l1metric" && !isObject {
				want = 1
			}
			if count != want {
				t.Errorf("%s has %d plan modifiers, want %d", attributeName, count, want)
			}
		}
	}
	attribute, ok := resourceSchema.Attributes["wait_interval"].(schema.Int64Attribute)
	if !ok {
		t.Fatal("wait_interval must be an int64 attribute")
	}
	state := tfsdk.State{Raw: tftypes.NewValue(tftypes.Object{}, map[string]tftypes.Value{})}
	for _, test := range []struct {
		name         string
		config, plan types.Int64
		state        tfsdk.State
		want         types.Int64
	}{
		{"omitted on update", types.Int64Null(), types.Int64Unknown(), state, types.Int64Value(35)},
		{"explicit change", types.Int64Value(40), types.Int64Value(40), state, types.Int64Value(40)},
		{"unknown expression", types.Int64Unknown(), types.Int64Unknown(), state, types.Int64Unknown()},
		{"new resource", types.Int64Null(), types.Int64Unknown(), tfsdk.State{}, types.Int64Unknown()},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := planmodifier.Int64Request{ConfigValue: test.config, PlanValue: test.plan, StateValue: types.Int64Value(35), State: test.state}
			response := planmodifier.Int64Response{PlanValue: test.plan}
			attribute.PlanModifiers[0].PlanModifyInt64(ctx, request, &response)
			if response.Diagnostics.HasError() || !response.PlanValue.Equal(test.want) {
				t.Fatalf("planned value = %s, want %s; diagnostics = %v", response.PlanValue, test.want, response.Diagnostics)
			}
		})
	}
}

// TestAutosenseResourceSchemaDescriptions checks that each attribute with a
// minimum OpenAPI version documents it, and that the keys are documented and
// their values Sensitive, in the resource and the data source.
func TestAutosenseResourceSchemaDescriptions(t *testing.T) {
	var response resource.SchemaResponse
	(&autosenseResource{}).Schema(context.Background(), resource.SchemaRequest{}, &response)
	if response.Diagnostics.HasError() {
		t.Fatal(response.Diagnostics)
	}
	const versionNote = " on an older device setting it is an error and it reads as null."
	for name, want := range map[string]string{
		"auto_mlt_enabled":                       "Requires OpenAPI version 0.1.12.1 or later;" + versionNote,
		"fabric_attach.proxy.auth_force_enabled": "Requires OpenAPI version 0.1.12.1 or later;" + versionNote,
		"fabric_attach.proxy.ring_mgmt_cvid":     "Requires OpenAPI version 0.1.12.1 or later;" + versionNote,
		"fabric_attach.proxy.ring_mgmt_isid":     "Requires OpenAPI version 0.1.12.1 or later;" + versionNote,
		"fabric_attach.auth_key":                 "Destroy does not reset the key.",
		"isis.hello_auth.key":                    "Destroy does not reset the key.",
	} {
		attribute, ok := schemaAttribute(response.Schema.Attributes, name)
		if !ok {
			t.Fatalf("attribute %s missing", name)
		}
		for _, description := range []string{attribute.GetDescription(), attribute.GetMarkdownDescription()} {
			if !strings.HasSuffix(description, want) {
				t.Errorf("%s description %q does not end with %q", name, description, want)
			}
		}
	}

	for name, want := range map[string]string{
		"onboarding_isid":                    "The I-SID must already exist on the device",
		"data_isid":                          "The I-SID must already exist on the device",
		"fabric_attach.camera.isid":          "The I-SID must already exist on the device",
		"fabric_attach.ovs.isid":             "The I-SID must already exist on the device",
		"fabric_attach.wap_type1.isid":       "The I-SID must already exist on the device",
		"fabric_attach.proxy.no_auth_isid":   "The I-SID must already exist on the device",
		"voice.isid":                         "Pair `voice.isid` with `voice.cvid`. When `voice.isid` is nonzero, `voice.cvid` must also be nonzero",
		"fabric_attach.proxy.mgmt_isid":      "Pair `fabric_attach.proxy.mgmt_isid` with `fabric_attach.proxy.mgmt_cvid`. When `fabric_attach.proxy.mgmt_isid` is nonzero, `fabric_attach.proxy.mgmt_cvid` must also be nonzero",
		"fabric_attach.proxy.ring_mgmt_isid": "Pair `fabric_attach.proxy.ring_mgmt_isid` with `fabric_attach.proxy.ring_mgmt_cvid`. When `fabric_attach.proxy.ring_mgmt_isid` is nonzero, `fabric_attach.proxy.ring_mgmt_cvid` must also be nonzero",
	} {
		attribute, ok := schemaAttribute(response.Schema.Attributes, name)
		if !ok || !strings.Contains(attribute.GetMarkdownDescription(), want) || !strings.Contains(attribute.GetDescription(), want) {
			t.Errorf("%s description does not say %q", name, want)
		}
	}

	var dataSourceResponse datasource.SchemaResponse
	(&autosenseDataSource{}).Schema(context.Background(), datasource.SchemaRequest{}, &dataSourceResponse)
	for _, name := range []string{"fabric_attach.auth_key.value", "isis.hello_auth.key.value"} {
		attribute, ok := schemaAttribute(response.Schema.Attributes, name)
		if !ok || !attribute.IsSensitive() {
			t.Errorf("resource attribute %s is not Sensitive", name)
		}
		dataSourceAttribute, ok := dataSourceAttribute(dataSourceResponse.Schema.Attributes, name)
		if !ok || !dataSourceAttribute.IsSensitive() {
			t.Errorf("data source attribute %s is not Sensitive", name)
		}
	}
}

// dataSourceAttribute is schemaAttribute for a data source schema.
func dataSourceAttribute(attributes map[string]datasourceschema.Attribute, attributePath string) (datasourceschema.Attribute, bool) {
	names := strings.Split(attributePath, ".")
	for i, name := range names {
		attribute, ok := attributes[name]
		if !ok || i == len(names)-1 {
			return attribute, ok
		}
		nested, ok := attribute.(datasourceschema.SingleNestedAttribute)
		if !ok {
			return nil, false
		}
		attributes = nested.Attributes
	}
	return nil, false
}

// TestAutosenseAttributeNamesRoundTrip checks every attribute of the
// fe_autosense schema maps to an OpenAPI field and back, and that every field
// has an attribute, so a name with irregular casing is not sent under the
// wrong key.
func TestAutosenseAttributeNamesRoundTrip(t *testing.T) {
	var walk func(attributes map[string]schema.Attribute, fields map[string]any, prefix string)
	walk = func(attributes map[string]schema.Attribute, fields map[string]any, prefix string) {
		seen := map[string]bool{}
		for name, attribute := range attributes {
			apiName := terraformNameToAPI(name)
			seen[apiName] = true
			field, ok := fields[apiName]
			if !ok {
				t.Errorf("attribute %s%s maps to %q, which is not an OpenAPI field", prefix, name, apiName)
				continue
			}
			if _, ok := terraformAttributeMap(map[string]any{apiName: nil})[name]; !ok {
				t.Errorf("OpenAPI field %q does not map back to %s%s", apiName, prefix, name)
			}
			if nested, ok := attribute.(schema.SingleNestedAttribute); ok {
				nestedFields, ok := field.(map[string]any)
				if !ok {
					t.Errorf("attribute %s%s is an object; OpenAPI field %q is not", prefix, name, apiName)
					continue
				}
				walk(nested.Attributes, nestedFields, prefix+name+".")
			}
		}
		for apiName := range fields {
			if !seen[apiName] {
				t.Errorf("OpenAPI field %s%s has no attribute", prefix, apiName)
			}
		}
	}
	walk(gen_rs_autosense.AutosenseResourceSchema(context.Background()).Attributes, fakedevice.AutosenseFields(), "")
}

// TestAutosenseSettingsDiffSendsKeysWhole checks a key and the hello-auth
// object are sent whole when any part differs, while other objects are sent
// field by field.
func TestAutosenseSettingsDiffSendsKeysWhole(t *testing.T) {
	configured := map[string]any{
		"fabricAttach": map[string]any{
			"authKey":        map[string]any{"isEncrypted": false, "value": "clear"},
			"msgAuthEnabled": true,
		},
		"isis": map[string]any{
			"helloAuth": map[string]any{"key": map[string]any{"isEncrypted": false, "value": "clear"}, "keyId": int64(2), "type": "HMAC_MD5"},
			"l1Metric":  int64(10),
		},
	}
	existing := map[string]any{
		"fabricAttach": map[string]any{
			"authKey":        map[string]any{"isEncrypted": false, "value": "other"},
			"msgAuthEnabled": true,
		},
		"isis": map[string]any{
			"helloAuth": map[string]any{"key": map[string]any{"isEncrypted": false, "value": "clear"}, "keyId": json.Number("1"), "type": "HMAC_MD5"},
			"l1Metric":  json.Number("10"),
		},
	}
	want := map[string]any{
		"fabricAttach": map[string]any{"authKey": map[string]any{"isEncrypted": false, "value": "clear"}},
		"isis": map[string]any{
			"helloAuth": map[string]any{"key": map[string]any{"isEncrypted": false, "value": "clear"}, "keyId": int64(2), "type": "HMAC_MD5"},
		},
	}
	if got := autosenseSettingsDiff(configured, existing); !reflect.DeepEqual(got, want) {
		t.Fatalf("diff = %#v, want %#v", got, want)
	}
}

// TestAutosenseResourceSetStateKeepsKeys checks the configured keys replace
// the hashes the device returns, and that a response that cannot be converted
// leaves the state unchanged.
func TestAutosenseResourceSetStateKeepsKeys(t *testing.T) {
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(response, `{"application":"0.1.15.9"}`)
	}))
	defer server.Close()
	instance := &autosenseResource{client: client.New(server.URL, "", "", false)}
	resourceSchema := gen_rs_autosense.AutosenseResourceSchema(ctx)
	hashed := func() map[string]any {
		return map[string]any{
			"waitInterval": json.Number("35"),
			"fabricAttach": map[string]any{"authKey": map[string]any{"isEncrypted": true, "value": "hash-1"}},
			"isis": map[string]any{
				"helloAuth": map[string]any{"key": map[string]any{"isEncrypted": true, "value": "hash-2"}, "keyId": json.Number("1"), "type": "SIMPLE"},
			},
		}
	}

	// The prior model: the device's settings with the configured keys.
	state := tfsdk.State{Schema: resourceSchema}
	if diagnostics := instance.setState(ctx, &state, hashed(), nullAutosenseResourceModel()); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	var prior autosenseResourceModel
	if diagnostics := state.Get(ctx, &prior); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	configured := hashed()
	configured["fabricAttach"] = map[string]any{"authKey": map[string]any{"isEncrypted": false, "value": "clear-1"}}
	configured["isis"].(map[string]any)["helloAuth"].(map[string]any)["key"] = map[string]any{"isEncrypted": false, "value": "clear-2"} //nolint:forcetypeassert // fixed fixture
	if diagnostics := instance.setState(ctx, &state, configured, nullAutosenseResourceModel()); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	if diagnostics := state.Get(ctx, &prior); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}

	if diagnostics := instance.setState(ctx, &state, hashed(), &prior); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	for keyPath, want := range map[string]string{"fabric_attach.auth_key.value": "clear-1", "isis.hello_auth.key.value": "clear-2"} {
		names := strings.Split(keyPath, ".")
		attributePath := path.Root(names[0])
		for _, name := range names[1:] {
			attributePath = attributePath.AtName(name)
		}
		var value types.String
		if diagnostics := state.GetAttribute(ctx, attributePath, &value); diagnostics.HasError() || value.ValueString() != want {
			t.Fatalf("%s = %v, want %q (%v)", keyPath, value, want, diagnostics)
		}
	}

	before := state.Raw.Copy()
	broken := hashed()
	broken["waitInterval"] = "not a number"
	if diagnostics := instance.setState(ctx, &state, broken, &prior); !diagnostics.HasError() {
		t.Fatal("conversion error not reported")
	}
	if !state.Raw.Equal(before) {
		t.Fatal("a failed conversion changed the state")
	}
}

// TestAutosenseResourceRequestBody verifies recursive request conversion keeps
// explicit false/zero values, omits null/unknown values, and maps L1 API names.
func TestAutosenseResourceRequestBody(t *testing.T) {
	ctx := context.Background()
	dot1xMultihost := gen_rs_autosense.NewDot1xMultihostValueMust(
		gen_rs_autosense.Dot1xMultihostValue{}.AttributeTypes(ctx),
		map[string]attr.Value{
			"eap_mac_max":     types.Int64Value(0),
			"mac_max":         types.Int64Null(),
			"non_eap_mac_max": types.Int64Unknown(),
		},
	)
	isis := gen_rs_autosense.NewIsisValueMust(
		gen_rs_autosense.IsisValue{}.AttributeTypes(ctx),
		map[string]attr.Value{
			"hello_auth":            types.ObjectNull(gen_rs_autosense.HelloAuthValue{}.AttributeTypes(ctx)),
			"l1metric":              types.Int64Value(100),
			"l1metric_auto_enabled": types.BoolValue(true),
		},
	)
	model := autosenseResourceModel{
		AccessDiffservEnabled: types.BoolValue(false),
		AutoMltEnabled:        types.BoolNull(),
		DataIsid:              types.Int64Value(0),
		DhcpDetectionEnabled:  types.BoolUnknown(),
		Dot1pOverrideEnabled:  types.BoolNull(),
		Dot1xMultihost:        dot1xMultihost,
		FabricAttach:          gen_rs_autosense.NewFabricAttachValueNull(),
		Isis:                  isis,
		OnboardingIsid:        types.Int64Null(),
		Voice:                 gen_rs_autosense.NewVoiceValueNull(),
		WaitInterval:          types.Int64Unknown(),
	}

	body, diagnostics := (&autosenseResource{}).requestBody(ctx, &model)
	if diagnostics.HasError() {
		t.Fatalf("request conversion failed: %v", diagnostics.Errors())
	}
	if value, ok := body["accessDiffservEnabled"]; !ok || value != false {
		t.Fatalf("explicit false was not preserved: %#v", body)
	}
	if value, ok := body["dataIsid"]; !ok || value != int64(0) {
		t.Fatalf("explicit zero was not preserved: %#v", body)
	}
	if _, ok := body["autoMltEnabled"]; ok {
		t.Fatalf("null value was not omitted: %#v", body)
	}
	dot1x, ok := body["dot1xMultihost"].(map[string]any)
	if !ok {
		t.Fatalf("nested object was not serialized: %#v", body)
	}
	if value, ok := dot1x["eapMacMax"]; !ok || value != int64(0) {
		t.Fatalf("nested explicit zero was not preserved: %#v", dot1x)
	}
	if _, ok := dot1x["macMax"]; ok {
		t.Fatalf("nested null value was not omitted: %#v", dot1x)
	}
	isisBody, ok := body["isis"].(map[string]any)
	if !ok {
		t.Fatalf("ISIS object was not serialized: %#v", body)
	}
	if value, ok := isisBody["l1Metric"]; !ok || value != int64(100) {
		t.Fatalf("l1Metric was not serialized with its API name: %#v", isisBody)
	}
	if value, ok := isisBody["l1MetricAutoEnabled"]; !ok || value != true {
		t.Fatalf("l1MetricAutoEnabled was not serialized with its API name: %#v", isisBody)
	}
	if _, ok := isisBody["l1metric"]; ok {
		t.Fatalf("incorrect l1metric API name was serialized: %#v", isisBody)
	}
	if _, ok := isisBody["l1metricAutoEnabled"]; ok {
		t.Fatalf("incorrect l1metricAutoEnabled API name was serialized: %#v", isisBody)
	}
}

// TestAutosenseResourceRead verifies a request without a query, scalar and nested state
// conversion, and hydration of defaults omitted by a sparse API response.
func TestAutosenseResourceRead(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet || req.URL.Path != autosenseBasePath || req.URL.RawQuery != "" {
			http.Error(resp, "unexpected request", http.StatusBadRequest)
			return
		}
		resp.Header().Set("Content-Type", "application/json")
		_, _ = resp.Write([]byte(`{
			"accessDiffservEnabled": true,
			"dataIsid": 0,
			"dot1xMultihost": {"eapMacMax": 2, "macMax": 4, "nonEapMacMax": 3},
			"waitInterval": 35
		}`))
	}))
	defer server.Close()

	ctx := context.Background()
	resourceSchema := gen_rs_autosense.AutosenseResourceSchema(ctx)
	state := tfsdk.State{Schema: resourceSchema}
	diagnostics := state.Set(ctx, nullAutosenseResourceModel())
	if diagnostics.HasError() {
		t.Fatalf("initialize state: %v", diagnostics.Errors())
	}

	resource := autosenseResource{client: client.New(server.URL, "", "", false)}
	prior := nullAutosenseResourceModel()
	diagnostics, err := resource.read(ctx, &state, prior)
	if err != nil {
		t.Fatalf("read failed: %v", err)
	}
	if diagnostics.HasError() {
		t.Fatalf("state conversion failed: %v", diagnostics.Errors())
	}

	var model autosenseResourceModel
	diagnostics = state.Get(ctx, &model)
	if diagnostics.HasError() {
		t.Fatalf("decode state: %v", diagnostics.Errors())
	}
	if !model.AccessDiffservEnabled.ValueBool() || model.WaitInterval.ValueInt64() != 35 {
		t.Fatalf("unexpected scalar state: %#v", model)
	}
	if model.Dot1xMultihost.EapMacMax.ValueInt64() != 2 || model.Dot1xMultihost.MacMax.ValueInt64() != 4 {
		t.Fatalf("unexpected nested state: %#v", model.Dot1xMultihost)
	}
}

// TestAutosenseResourceCreateAdoptsMatchingSettings verifies Create only reads
// and adopts global settings whose configured scalar and nested values match.
func TestAutosenseResourceCreateAdoptsMatchingSettings(t *testing.T) {
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requestCount++
		if request.Method != http.MethodGet || request.URL.Path != autosenseBasePath {
			http.Error(response, "unexpected request", http.StatusBadRequest)
			return
		}
		response.Header().Set("Content-Type", "application/json")
		_, _ = response.Write([]byte(`{
			"accessDiffservEnabled": true,
			"dataIsid": 0,
			"dot1xMultihost": {"eapMacMax": 2, "macMax": 4, "nonEapMacMax": 3},
			"waitInterval": 35
		}`))
	}))
	defer server.Close()

	ctx := context.Background()
	resourceSchema := gen_rs_autosense.AutosenseResourceSchema(ctx)
	plan := tfsdk.Plan{Schema: resourceSchema}
	model := nullAutosenseResourceModel()
	model.AccessDiffservEnabled = types.BoolValue(true)
	model.DataIsid = types.Int64Value(0)
	model.Dot1xMultihost = gen_rs_autosense.NewDot1xMultihostValueMust(
		gen_rs_autosense.Dot1xMultihostValue{}.AttributeTypes(ctx),
		map[string]attr.Value{
			"eap_mac_max":     types.Int64Value(2),
			"mac_max":         types.Int64Value(4),
			"non_eap_mac_max": types.Int64Value(3),
		},
	)
	if diagnostics := plan.Set(ctx, model); diagnostics.HasError() {
		t.Fatalf("initialize plan: %v", diagnostics.Errors())
	}

	response := resource.CreateResponse{State: tfsdk.State{Schema: resourceSchema}}
	(&autosenseResource{client: client.New(server.URL, "", "", false)}).Create(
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

	var state autosenseResourceModel
	if diagnostics := response.State.Get(ctx, &state); diagnostics.HasError() {
		t.Fatalf("decode state: %v", diagnostics.Errors())
	}
	if !state.AccessDiffservEnabled.ValueBool() || state.DataIsid.ValueInt64() != 0 || state.WaitInterval.ValueInt64() != 35 {
		t.Fatalf("unexpected adopted state: %#v", state)
	}
	if state.Dot1xMultihost.EapMacMax.ValueInt64() != 2 || state.Dot1xMultihost.MacMax.ValueInt64() != 4 || state.Dot1xMultihost.NonEapMacMax.ValueInt64() != 3 {
		t.Fatalf("unexpected adopted nested state: %#v", state.Dot1xMultihost)
	}
}

// TestAutosenseResourceUpdateAdoptsMatchingSettings verifies Update checks the
// live singleton settings and avoids reapplying an already-satisfied plan.
func TestAutosenseResourceUpdateAdoptsMatchingSettings(t *testing.T) {
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requestCount++
		if request.Method != http.MethodGet || request.URL.Path != autosenseBasePath {
			http.Error(response, "unexpected request", http.StatusBadRequest)
			return
		}
		response.Header().Set("Content-Type", "application/json")
		_, _ = response.Write([]byte(`{
			"accessDiffservEnabled": true,
			"dataIsid": 0,
			"dot1xMultihost": {"eapMacMax": 2, "macMax": 4, "nonEapMacMax": 3},
			"waitInterval": 35
		}`))
	}))
	defer server.Close()

	ctx := context.Background()
	resourceSchema := gen_rs_autosense.AutosenseResourceSchema(ctx)
	plan := tfsdk.Plan{Schema: resourceSchema}
	model := nullAutosenseResourceModel()
	model.AccessDiffservEnabled = types.BoolValue(true)
	model.DataIsid = types.Int64Value(0)
	model.Dot1xMultihost = gen_rs_autosense.NewDot1xMultihostValueMust(
		gen_rs_autosense.Dot1xMultihostValue{}.AttributeTypes(ctx),
		map[string]attr.Value{
			"eap_mac_max":     types.Int64Value(2),
			"mac_max":         types.Int64Value(4),
			"non_eap_mac_max": types.Int64Value(3),
		},
	)
	if diagnostics := plan.Set(ctx, model); diagnostics.HasError() {
		t.Fatalf("initialize plan: %v", diagnostics.Errors())
	}

	response := resource.UpdateResponse{State: tfsdk.State{Schema: resourceSchema}}
	(&autosenseResource{client: client.New(server.URL, "", "", false)}).Update(
		ctx,
		resource.UpdateRequest{Config: tfsdk.Config(plan), Plan: plan, State: tfsdk.State(plan)},
		&response,
	)
	if response.Diagnostics.HasError() {
		t.Fatalf("update failed: %v", response.Diagnostics.Errors())
	}
	if requestCount != 1 {
		t.Fatalf("got %d requests, want one GET", requestCount)
	}

	var state autosenseResourceModel
	if diagnostics := response.State.Get(ctx, &state); diagnostics.HasError() {
		t.Fatalf("decode state: %v", diagnostics.Errors())
	}
	if !state.AccessDiffservEnabled.ValueBool() || state.DataIsid.ValueInt64() != 0 || state.WaitInterval.ValueInt64() != 35 {
		t.Fatalf("unexpected adopted state: %#v", state)
	}
}

// TestAutosenseResourceUpdateGetsBeforePatch verifies a changed plan is only
// patched after checking the live singleton settings, then refreshed.
func TestAutosenseResourceUpdateGetsBeforePatch(t *testing.T) {
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requestCount++
		if request.URL.Path != autosenseBasePath {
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
			_, _ = response.Write([]byte(`{"accessDiffservEnabled": false}`))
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
			_, _ = response.Write([]byte(`{"accessDiffservEnabled": true}`))
		default:
			http.Error(response, "unexpected extra request", http.StatusBadRequest)
		}
	}))
	defer server.Close()

	ctx := context.Background()
	resourceSchema := gen_rs_autosense.AutosenseResourceSchema(ctx)
	plan := tfsdk.Plan{Schema: resourceSchema}
	model := nullAutosenseResourceModel()
	model.AccessDiffservEnabled = types.BoolValue(true)
	if diagnostics := plan.Set(ctx, model); diagnostics.HasError() {
		t.Fatalf("initialize plan: %v", diagnostics.Errors())
	}

	response := resource.UpdateResponse{State: tfsdk.State{Schema: resourceSchema}}
	(&autosenseResource{client: client.New(server.URL, "", "", false)}).Update(
		ctx,
		resource.UpdateRequest{Config: tfsdk.Config(plan), Plan: plan, State: tfsdk.State(plan)},
		&response,
	)
	if response.Diagnostics.HasError() {
		t.Fatalf("update failed: %v", response.Diagnostics.Errors())
	}
	if requestCount != 3 {
		t.Fatalf("got %d requests, want GET, PATCH, GET", requestCount)
	}

	var state autosenseResourceModel
	if diagnostics := response.State.Get(ctx, &state); diagnostics.HasError() {
		t.Fatalf("decode state: %v", diagnostics.Errors())
	}
	if !state.AccessDiffservEnabled.ValueBool() {
		t.Fatalf("unexpected refreshed state: %#v", state)
	}
}

// TestAutosenseResourcePatchesOnlyChangedSettings verifies Create and Update
// omit matching nested settings when another planned setting requires PATCH.
func TestAutosenseResourcePatchesOnlyChangedSettings(t *testing.T) {
	for _, operation := range []string{"create", "update"} {
		t.Run(operation, func(t *testing.T) {
			requestCount := 0
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				requestCount++
				if request.URL.Path != autosenseBasePath {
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
					_, _ = response.Write([]byte(`{"accessDiffservEnabled":false,"fabricAttach":{"msgAuthEnabled":true}}`))
				case 2:
					if request.Method != http.MethodPatch {
						http.Error(response, "expected PATCH", http.StatusBadRequest)
						return
					}
					var body map[string]any
					if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
						t.Errorf("decode PATCH body: %s", err)
					}
					want := map[string]any{"accessDiffservEnabled": true}
					if !reflect.DeepEqual(body, want) {
						t.Errorf("PATCH body = %#v, want %#v", body, want)
					}
					response.WriteHeader(http.StatusNoContent)
				case 3:
					if request.Method != http.MethodGet {
						http.Error(response, "expected refresh GET", http.StatusBadRequest)
						return
					}
					response.Header().Set("Content-Type", "application/json")
					_, _ = response.Write([]byte(`{"accessDiffservEnabled":true,"fabricAttach":{"msgAuthEnabled":true}}`))
				default:
					http.Error(response, "unexpected extra request", http.StatusBadRequest)
				}
			}))
			defer server.Close()

			ctx := context.Background()
			resourceSchema := gen_rs_autosense.AutosenseResourceSchema(ctx)
			model := nullAutosenseResourceModel()
			model.AccessDiffservEnabled = types.BoolValue(true)
			model.FabricAttach = gen_rs_autosense.NewFabricAttachValueMust(
				gen_rs_autosense.FabricAttachValue{}.AttributeTypes(ctx),
				map[string]attr.Value{
					"auth_key":         types.ObjectNull(gen_rs_autosense.AuthKeyValue{}.AttributeTypes(ctx)),
					"camera":           types.ObjectNull(gen_rs_autosense.CameraValue{}.AttributeTypes(ctx)),
					"msg_auth_enabled": types.BoolValue(true),
					"ovs":              types.ObjectNull(gen_rs_autosense.OvsValue{}.AttributeTypes(ctx)),
					"proxy":            types.ObjectNull(gen_rs_autosense.ProxyValue{}.AttributeTypes(ctx)),
					"wap_type1":        types.ObjectNull(gen_rs_autosense.WapType1Value{}.AttributeTypes(ctx)),
				},
			)
			plan := tfsdk.Plan{Schema: resourceSchema}
			if diagnostics := plan.Set(ctx, model); diagnostics.HasError() {
				t.Fatalf("initialize plan: %v", diagnostics.Errors())
			}

			resourceUnderTest := &autosenseResource{client: client.New(server.URL, "", "", false)}
			switch operation {
			case "create":
				response := resource.CreateResponse{State: tfsdk.State{Schema: resourceSchema}}
				resourceUnderTest.Create(ctx, resource.CreateRequest{Plan: plan}, &response)
				if response.Diagnostics.HasError() {
					t.Fatalf("create failed: %v", response.Diagnostics.Errors())
				}
			case "update":
				response := resource.UpdateResponse{State: tfsdk.State{Schema: resourceSchema}}
				resourceUnderTest.Update(ctx, resource.UpdateRequest{Config: tfsdk.Config(plan), Plan: plan, State: tfsdk.State(plan)}, &response)
				if response.Diagnostics.HasError() {
					t.Fatalf("update failed: %v", response.Diagnostics.Errors())
				}
			}
			if requestCount != 3 {
				t.Fatalf("got %d requests, want GET, PATCH, GET", requestCount)
			}
		})
	}
}

// deviceFactorySettings is the global auto-sense GET response of a VOSS 9.4.2
// switch with a clean configuration (Implementation/Device_check_results.md,
// run 2), except autoMltEnabled, which is set to the OpenAPI default false.
// The device returns every field; change returns a copy with one changed.
func deviceFactorySettings(changes map[string]any) string {
	settings := deviceFactoryMap()
	for name, value := range changes {
		object, names := settings, strings.Split(name, ".")
		for _, key := range names[:len(names)-1] {
			object = object[key].(map[string]any) //nolint:forcetypeassert // fixed fixture
		}
		object[names[len(names)-1]] = value
	}
	body, _ := json.Marshal(settings)
	return string(body)
}

// deviceFactoryMap returns the settings of deviceFactorySettings as a map.
func deviceFactoryMap() map[string]any {
	return map[string]any{
		"accessDiffservEnabled": true,
		"autoMltEnabled":        false,
		"dataIsid":              0,
		"dhcpDetectionEnabled":  true,
		"dot1pOverrideEnabled":  true,
		"dot1xMultihost":        map[string]any{"eapMacMax": 4, "macMax": 4, "nonEapMacMax": 4},
		"fabricAttach": map[string]any{
			"camera":         map[string]any{"dot1xStatus": "AUTO", "isid": 0},
			"msgAuthEnabled": true,
			"ovs":            map[string]any{"status": "AUTO", "isid": 0},
			"proxy": map[string]any{
				"authForceEnabled": false, "mgmtCvid": 0, "mgmtIsid": 0, "noAuthIsid": 0, "ringMgmtCvid": 0, "ringMgmtIsid": 0,
			},
			"wapType1": map[string]any{"status": "AUTO", "isid": 0},
		},
		"isis":           map[string]any{"l1Metric": 10, "l1MetricAutoEnabled": true},
		"onboardingIsid": 15999999,
		"voice":          map[string]any{"cvid": 0, "dot1xLldpAuthEnabled": false, "isid": 0},
		"waitInterval":   35,
	}
}

// everyFactoryValueChanged returns, for every field of the device's factory
// response, its dotted API path and a value that differs from the factory one.
// It is built from the device response, not from the reset table, so a
// setting missing from the table is caught.
func everyFactoryValueChanged() map[string]any {
	changes := map[string]any{}
	var walk func(prefix string, object map[string]any)
	walk = func(prefix string, object map[string]any) {
		for name, value := range object {
			switch value := value.(type) {
			case map[string]any:
				walk(prefix+name+".", value)
			case bool:
				changes[prefix+name] = !value
			case int:
				changes[prefix+name] = value + 1
			case string:
				changes[prefix+name] = value + "-CHANGED"
			}
		}
	}
	walk("", deviceFactoryMap())
	return changes
}

// jsonRoundTrip returns value as a decoded JSON request body would hold it.
func jsonRoundTrip(value map[string]any) map[string]any {
	body, _ := json.Marshal(value)
	var decoded map[string]any
	_ = json.Unmarshal(body, &decoded)
	return decoded
}

func TestAutosenseResourceDeletePatchesOnlyChangedDefaults(t *testing.T) {
	tests := []struct {
		name      string
		settings  string
		wantPatch map[string]any
	}{
		{
			name:     "matching msg auth is omitted from nested patch",
			settings: deviceFactorySettings(map[string]any{"fabricAttach.camera.dot1xStatus": "FORCE_AUTHORIZED"}),
			wantPatch: map[string]any{
				"fabricAttach": map[string]any{
					"camera": map[string]any{"dot1xStatus": "AUTO"},
				},
			},
		},
		{
			name: "changed msg auth is reset",
			settings: deviceFactorySettings(map[string]any{
				"accessDiffservEnabled":       false,
				"fabricAttach.msgAuthEnabled": false,
				"voice.dot1xLldpAuthEnabled":  true,
			}),
			wantPatch: map[string]any{
				"accessDiffservEnabled": true,
				"fabricAttach":          map[string]any{"msgAuthEnabled": true},
				"voice":                 map[string]any{"dot1xLldpAuthEnabled": false},
			},
		},
		{
			name: "settings without an OpenAPI default are reset to the device values",
			settings: deviceFactorySettings(map[string]any{
				"dataIsid":                 1900,
				"onboardingIsid":           100,
				"waitInterval":             50,
				"dot1xMultihost.macMax":    8,
				"isis.l1Metric":            100,
				"isis.l1MetricAutoEnabled": false,
				"fabricAttach.camera.isid": 111,
				"voice.isid":               1800,
			}),
			wantPatch: map[string]any{
				"dataIsid":       float64(0),
				"onboardingIsid": float64(15999999),
				"waitInterval":   float64(35),
				"dot1xMultihost": map[string]any{"macMax": float64(4)},
				// Only the flag: the device refuses l1Metric while turning auto on
				// and sets the metric itself (Device_check_results.md F-19).
				"isis":         map[string]any{"l1MetricAutoEnabled": true},
				"fabricAttach": map[string]any{"camera": map[string]any{"isid": float64(0)}},
				"voice":        map[string]any{"isid": float64(0)},
			},
		},
		{
			// The 7520 / 9.4.2 factory value is true; the OpenAPI default wins.
			name:      "auto MLT is reset to the OpenAPI default",
			settings:  deviceFactorySettings(map[string]any{"autoMltEnabled": true}),
			wantPatch: map[string]any{"autoMltEnabled": false},
		},
		{
			name: "nonzero CVIDs and their I-SIDs are reset to 0",
			settings: deviceFactorySettings(map[string]any{
				"voice.cvid":                      10,
				"voice.isid":                      1800,
				"fabricAttach.proxy.mgmtCvid":     20,
				"fabricAttach.proxy.mgmtIsid":     2000,
				"fabricAttach.proxy.ringMgmtCvid": 30,
				"fabricAttach.proxy.ringMgmtIsid": 3000,
			}),
			wantPatch: map[string]any{
				"voice": map[string]any{"cvid": float64(0), "isid": float64(0)},
				"fabricAttach": map[string]any{"proxy": map[string]any{
					"mgmtCvid": float64(0), "mgmtIsid": float64(0), "ringMgmtCvid": float64(0), "ringMgmtIsid": float64(0),
				}},
			},
		},
		{
			// Every field the device returns differs, so the reset must send every
			// field back: a setting missing from the reset table fails here.
			name:      "every setting is reset when every setting differs",
			settings:  deviceFactorySettings(everyFactoryValueChanged()),
			wantPatch: withoutL1Metric(jsonRoundTrip(deviceFactoryMap())),
		},
		{
			// The metric is on auto, so the device owns it: a metric other than
			// the reset value is left alone, and nothing else differs.
			name: "a metric on auto is never sent",
			settings: deviceFactorySettings(map[string]any{
				"isis.l1Metric": 20,
			}),
		},
		{
			name:     "matching defaults skip patch",
			settings: deviceFactorySettings(nil),
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			requestCount := 0
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				requestCount++
				if request.URL.Path != autosenseBasePath || request.URL.RawQuery != "" {
					t.Errorf("unexpected request path: %s?%s", request.URL.Path, request.URL.RawQuery)
				}
				switch request.Method {
				case http.MethodGet:
					if requestCount != 1 {
						t.Errorf("GET was request %d, want first request", requestCount)
					}
					response.Header().Set("Content-Type", "application/json")
					_, _ = response.Write([]byte(test.settings))
				case http.MethodPatch:
					if test.wantPatch == nil {
						t.Error("unexpected PATCH for settings already at defaults")
					}
					var body map[string]any
					if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
						t.Errorf("decode reset body: %s", err)
					}
					if !reflect.DeepEqual(body, test.wantPatch) {
						t.Errorf("reset body = %#v, want %#v", body, test.wantPatch)
					}
					response.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("unexpected method: %s", request.Method)
				}
			}))
			defer server.Close()

			ctx := context.Background()
			resourceSchema := gen_rs_autosense.AutosenseResourceSchema(ctx)
			state := tfsdk.State{Schema: resourceSchema}
			model := nullAutosenseResourceModel()
			if diagnostics := state.Set(ctx, model); diagnostics.HasError() {
				t.Fatalf("initialize state: %v", diagnostics.Errors())
			}

			var response resource.DeleteResponse
			(&autosenseResource{client: client.New(server.URL, "", "", false)}).Delete(
				ctx,
				resource.DeleteRequest{State: state},
				&response,
			)
			if response.Diagnostics.HasError() {
				t.Fatalf("delete failed: %v", response.Diagnostics.Errors())
			}
			wantRequests := 1
			if test.wantPatch != nil {
				wantRequests = 2
			}
			if requestCount != wantRequests {
				t.Fatalf("got %d requests, want %d", requestCount, wantRequests)
			}
		})
	}
}

// nullAutosenseResourceModel returns a fully typed null model for test setup.
func nullAutosenseResourceModel() *autosenseResourceModel {
	return emptyAutosenseResourceModel()
}

func TestAutosenseResourceOpenapiVersion(t *testing.T) {
	// The proxy fields and auto MLT need OpenAPI 0.1.12.1.
	for _, test := range []struct {
		version          string
		proxySupported   bool
		autoMltSupported bool
	}{
		{"0.1.9.9", false, false},
		{"0.1.11.10", false, false},
		{"0.1.12.0", false, false},
		{"0.1.12.1", true, true},
		{"0.1.12.3", true, true},
		{"0.1.12.4", true, true},
		{"0.1.13.20", true, true},
		{"0.1.14.7", true, true},
		{"0.1.15.9", true, true},
		{"0.1.100.0", true, true},
	} {
		for _, operation := range []string{"create", "update", "create-omitted", "read", "delete"} {
			t.Run(test.version+"/"+operation, func(t *testing.T) {
				ctx := context.Background()
				settings := map[string]any{
					"autoMltEnabled": false,
					"fabricAttach": map[string]any{
						"proxy": map[string]any{
							"authForceEnabled": false, "ringMgmtCvid": int64(0), "ringMgmtIsid": int64(0), "mgmtCvid": int64(100),
						},
					},
				}
				var patchBody map[string]any
				server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
					if request.URL.Path == "/v0/operation/auth-token/:generate" {
						fmt.Fprint(response, `{"token":"autosense-token"}`)
						return
					}
					if request.Header.Get("X-Auth-Token") != "autosense-token" {
						t.Error("request missing login token")
					}
					if request.URL.Path == "/v0/state/openapi" {
						fmt.Fprintf(response, `{"application":%q}`, test.version)
						return
					}
					if request.URL.Path == "/v0/state/system" {
						fmt.Fprint(response, `{"sysName":"7520-48YE-8CE-FabricEngine"}`)
						return
					}
					if request.URL.Path != autosenseBasePath {
						t.Errorf("unexpected path: %s", request.URL.Path)
					}
					if request.Method == http.MethodPatch {
						if err := json.NewDecoder(request.Body).Decode(&patchBody); err != nil {
							t.Error(err)
						}
						response.WriteHeader(http.StatusNoContent)
						return
					}
					if operation == "create" || operation == "update" || operation == "create-omitted" || operation == "delete" {
						fmt.Fprint(response, `{}`)
						return
					}
					if err := json.NewEncoder(response).Encode(settings); err != nil {
						t.Error(err)
					}
				}))
				defer server.Close()
				resourceSchema := gen_rs_autosense.AutosenseResourceSchema(ctx)
				state := tfsdk.State{Schema: resourceSchema}
				initializer := &autosenseResource{client: client.New(server.URL, "", "", false)}
				planSettings := settings
				if operation == "create-omitted" {
					planSettings = map[string]any{"accessDiffservEnabled": true}
				}
				diagnostics := initializer.setState(ctx, &state, planSettings, nullAutosenseResourceModel())
				if diagnostics.HasError() {
					t.Fatalf("initialize state: %v", diagnostics)
				}
				instance := &autosenseResource{client: client.New(server.URL, "user", "password", false)}
				plan := tfsdk.Plan{Schema: resourceSchema, Raw: state.Raw}
				switch operation {
				case "create", "create-omitted":
					response := resource.CreateResponse{State: tfsdk.State{Schema: resourceSchema}}
					instance.Create(ctx, resource.CreateRequest{Plan: plan}, &response)
					diagnostics = response.Diagnostics
				case "update":
					response := resource.UpdateResponse{State: state}
					instance.Update(ctx, resource.UpdateRequest{Config: tfsdk.Config(plan), Plan: plan, State: tfsdk.State(plan)}, &response)
					diagnostics = response.Diagnostics
				case "read":
					response := resource.ReadResponse{State: state}
					instance.Read(ctx, resource.ReadRequest{State: state}, &response)
					diagnostics = response.Diagnostics
					var model autosenseResourceModel
					if stateDiagnostics := response.State.Get(ctx, &model); stateDiagnostics.HasError() {
						t.Fatal(stateDiagnostics)
					}
					proxy := model.FabricAttach.Proxy.Attributes()
					for _, value := range []attr.Value{proxy["auth_force_enabled"], proxy["ring_mgmt_cvid"], proxy["ring_mgmt_isid"]} {
						if value == nil || value.IsUnknown() || value.IsNull() == test.proxySupported {
							t.Fatalf("unexpected versioned proxy state value: %v", value)
						}
					}
					if model.AutoMltEnabled.IsUnknown() || model.AutoMltEnabled.IsNull() == test.autoMltSupported {
						t.Fatalf("unexpected versioned auto_mlt_enabled state: %v", model.AutoMltEnabled)
					}
					if !proxy["mgmt_cvid"].Equal(types.Int64Value(100)) {
						t.Fatal("supported proxy field was changed")
					}
				case "delete":
					var response resource.DeleteResponse
					instance.Delete(ctx, resource.DeleteRequest{State: state}, &response)
					diagnostics = response.Diagnostics
				}
				wantErrors := 0
				if operation == "create" || operation == "update" {
					if !test.proxySupported {
						wantErrors += 3
					}
					if !test.autoMltSupported {
						wantErrors++
					}
				}
				if len(diagnostics.Errors()) != wantErrors || len(diagnostics) != wantErrors {
					t.Fatalf("diagnostics = %v, want %d errors", diagnostics, wantErrors)
				}
				if wantErrors > 0 && patchBody != nil {
					t.Fatalf("PATCH sent despite errors: %v", patchBody)
				}
				for _, diagnostic := range diagnostics.Errors() {
					want := []string{"OpenAPI version 0.1.12.1 or later", test.version}
					for _, text := range want {
						if !strings.Contains(diagnostic.Detail(), text) {
							t.Fatalf("diagnostic %q missing %q", diagnostic.Detail(), text)
						}
					}
				}
				if operation == "create" || operation == "update" || operation == "delete" {
					// A reset sends a field only if it differs, and the fake
					// device answers {}, so delete sends every supported one.
					if wantErrors == 0 || operation == "delete" {
						if _, present := patchBody["autoMltEnabled"]; present != test.autoMltSupported {
							t.Fatalf("autoMltEnabled in PATCH = %t, want %t", present, test.autoMltSupported)
						}
						fabricAttach, _ := patchBody["fabricAttach"].(map[string]any)
						proxy, _ := fabricAttach["proxy"].(map[string]any)
						for _, field := range []string{"authForceEnabled", "ringMgmtCvid", "ringMgmtIsid"} {
							if _, present := proxy[field]; present != test.proxySupported {
								t.Fatalf("proxy field %s in PATCH = %t, want %t", field, present, test.proxySupported)
							}
						}
					}
				}
			})
		}
	}
}

// schemaAttribute follows a dotted Terraform attribute path through nested
// attributes and returns the attribute it ends at.
func schemaAttribute(attributes map[string]schema.Attribute, attributePath string) (schema.Attribute, bool) {
	names := strings.Split(attributePath, ".")
	for i, name := range names {
		attribute, ok := attributes[name]
		if !ok {
			return nil, false
		}
		if i == len(names)-1 {
			return attribute, true
		}
		nested, ok := attribute.(schema.SingleNestedAttribute)
		if !ok {
			return nil, false
		}
		attributes = nested.Attributes
	}
	return nil, false
}

// TestDefaultsMatchSchema checks every reset value names a real attribute of
// the right type, so a typo or a wrong API name cannot slip into the reset.
func TestDefaultsMatchSchema(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		resource resource.Resource
		defaults []autosenseDefault
	}{
		"fe_autosense":      {NewAutosenseResource(), autosenseDefaults},
		"fe_autosense_port": {NewAutosensePortResource(), autosensePortDefaults},
	} {
		var response resource.SchemaResponse
		tc.resource.Schema(ctx, resource.SchemaRequest{}, &response)
		for _, d := range tc.defaults {
			attribute, ok := schemaAttribute(response.Schema.Attributes, d.attribute)
			if !ok {
				t.Errorf("%s: %q is not an attribute", name, d.attribute)
				continue
			}
			switch d.value.(type) {
			case bool:
				_, ok = attribute.(schema.BoolAttribute)
			case int64:
				_, ok = attribute.(schema.Int64Attribute)
			case string:
				_, ok = attribute.(schema.StringAttribute)
			default:
				ok = false
			}
			if !ok {
				t.Errorf("%s: %q has value %#v, which does not match its type %T", name, d.attribute, d.value, attribute)
			}
			if !strings.Contains(response.Schema.MarkdownDescription, "`"+d.attribute+"`") {
				t.Errorf("%s: the documentation does not list %q", name, d.attribute)
			}
			if d.source != sourceOpenAPI && d.source != sourceDevice {
				t.Errorf("%s: %q has unknown source %q", name, d.attribute, d.source)
			}
		}
	}
}

// TestAPISettingsNames checks the API names of the reset body, including the
// irregular l1Metric names.
func TestAPISettingsNames(t *testing.T) {
	settings := apiSettings(autosenseDefaults)
	isis, _ := settings["isis"].(map[string]any)
	fabricAttach, _ := settings["fabricAttach"].(map[string]any)
	wapType1, _ := fabricAttach["wapType1"].(map[string]any)
	if isis["l1Metric"] != int64(10) || isis["l1MetricAutoEnabled"] != true || settings["onboardingIsid"] != int64(15999999) ||
		settings["autoMltEnabled"] != false || wapType1["status"] != "AUTO" {
		t.Fatalf("unexpected reset body: %#v", settings)
	}
}

// withoutL1Metric removes isis.l1Metric from an expected reset body: the reset
// turns the metric back to auto, so it never sends the metric.
func withoutL1Metric(body map[string]any) map[string]any {
	if isis, ok := body["isis"].(map[string]any); ok {
		delete(isis, "l1Metric")
	}
	return body
}

func TestAutosenseResourceDeleteAutoMetric(t *testing.T) {
	for name, test := range map[string]struct {
		changes, want map[string]any
	}{
		"turns auto on":                        {map[string]any{"isis.l1Metric": 100, "isis.l1MetricAutoEnabled": false}, map[string]any{"isis": map[string]any{"l1MetricAutoEnabled": true}}},
		"auto stays on":                        {map[string]any{"waitInterval": 50, "isis.l1Metric": 100}, map[string]any{"waitInterval": 35}},
		"only metric differs while auto is on": {map[string]any{"isis.l1Metric": 100}, nil},
		"already reset":                        {nil, nil},
		"no metric change":                     {map[string]any{"isis.l1MetricAutoEnabled": false}, map[string]any{"isis": map[string]any{"l1MetricAutoEnabled": true}}},
		"no isis change":                       {map[string]any{"waitInterval": 50}, map[string]any{"waitInterval": 35}},
	} {
		t.Run(name, func(t *testing.T) {
			var patched map[string]any
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				if request.Method == http.MethodPatch {
					if err := json.NewDecoder(request.Body).Decode(&patched); err != nil {
						t.Errorf("decode PATCH: %v", err)
					}
					response.WriteHeader(http.StatusNoContent)
					return
				}
				response.Header().Set("Content-Type", "application/json")
				_, _ = response.Write([]byte(deviceFactorySettings(test.changes)))
			}))
			defer server.Close()
			var response resource.DeleteResponse
			(&autosenseResource{client: client.New(server.URL, "", "", false)}).Delete(context.Background(), resource.DeleteRequest{}, &response)
			if response.Diagnostics.HasError() {
				t.Fatal(response.Diagnostics)
			}
			if want := jsonRoundTrip(test.want); !reflect.DeepEqual(patched, want) {
				t.Errorf("PATCH body = %#v, want %#v", patched, want)
			}
		})
	}
}

func TestAutosenseResourceModifyPlanEffectiveValues(t *testing.T) {
	for _, create := range []bool{true, false} {
		for _, test := range []struct {
			name       string
			configured map[string]attr.Value
			device     map[string]any
			wantError  string
		}{
			{"metric conflicts with device auto", map[string]attr.Value{"isis.l1metric": types.Int64Value(20)}, nil, "l1metric with l1metric_auto_enabled"},
			{"metric with device manual", map[string]attr.Value{"isis.l1metric": types.Int64Value(20)}, map[string]any{"isis.l1MetricAutoEnabled": false}, ""},
			{"disable auto with metric", map[string]attr.Value{"isis.l1metric": types.Int64Value(20), "isis.l1metric_auto_enabled": types.BoolValue(false)}, nil, ""},
			{"enable auto without metric", map[string]attr.Value{"isis.l1metric_auto_enabled": types.BoolValue(true)}, map[string]any{"isis.l1MetricAutoEnabled": false}, ""},
			{"unknown auto defers", map[string]attr.Value{"isis.l1metric": types.Int64Value(20), "isis.l1metric_auto_enabled": types.BoolUnknown()}, nil, ""},
			{"unknown metric defers", map[string]attr.Value{"isis.l1metric": types.Int64Unknown()}, nil, ""},
			{"voice conflicts with device cvid", map[string]attr.Value{"voice.isid": types.Int64Value(100)}, nil, "I-SID with C-VID 0"},
			{"voice uses device cvid", map[string]attr.Value{"voice.isid": types.Int64Value(100)}, map[string]any{"voice.cvid": 7}, ""},
			{"voice overrides device cvid", map[string]attr.Value{"voice.isid": types.Int64Value(100), "voice.cvid": types.Int64Value(7)}, nil, ""},
			{"zero cvid conflicts with device isid", map[string]attr.Value{"voice.cvid": types.Int64Value(0)}, map[string]any{"voice.isid": 100, "voice.cvid": 7}, "I-SID with C-VID 0"},
			{"zero isid allowed", map[string]attr.Value{"voice.isid": types.Int64Value(0)}, nil, ""},
			{"unknown cvid defers", map[string]attr.Value{"voice.isid": types.Int64Value(100), "voice.cvid": types.Int64Unknown()}, nil, ""},
			{"unknown isid defers", map[string]attr.Value{"voice.isid": types.Int64Unknown()}, nil, ""},
			{"management conflicts with device cvid", map[string]attr.Value{"fabric_attach.proxy.mgmt_isid": types.Int64Value(100)}, nil, "I-SID with C-VID 0"},
			{"ring management conflicts with device cvid", map[string]attr.Value{"fabric_attach.proxy.ring_mgmt_isid": types.Int64Value(100)}, nil, "I-SID with C-VID 0"},
			{"unrelated change ignores observed conflicts", map[string]attr.Value{"wait_interval": types.Int64Value(40)}, map[string]any{"voice.isid": 100}, ""},
		} {
			t.Run(fmt.Sprintf("create=%t/%s", create, test.name), func(t *testing.T) {
				ctx := context.Background()
				resourceSchema := gen_rs_autosense.AutosenseResourceSchema(ctx)
				configured := tfsdk.State{Schema: resourceSchema}
				if diagnostics := configured.Set(ctx, emptyAutosenseResourceModel()); diagnostics.HasError() {
					t.Fatal(diagnostics)
				}
				for name, value := range test.configured {
					parts := strings.Split(name, ".")
					attributePath := path.Root(parts[0])
					for _, part := range parts[1:] {
						attributePath = attributePath.AtName(part)
					}
					if diagnostics := configured.SetAttribute(ctx, attributePath, value); diagnostics.HasError() {
						t.Fatal(diagnostics)
					}
				}
				gets := 0
				server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
					if request.Method != http.MethodGet || request.URL.Path != autosenseBasePath {
						t.Errorf("unexpected request: %s %s", request.Method, request.URL.Path)
						response.WriteHeader(http.StatusBadRequest)
						return
					}
					gets++
					response.Header().Set("Content-Type", "application/json")
					_, _ = response.Write([]byte(deviceFactorySettings(test.device)))
				}))
				defer server.Close()
				instance := &autosenseResource{client: client.New(server.URL, "", "", false)}
				state := tfsdk.State{Schema: resourceSchema, Raw: tftypes.NewValue(configured.Raw.Type(), nil)}
				if !create {
					var settings map[string]any
					if err := json.Unmarshal([]byte(deviceFactorySettings(test.device)), &settings); err != nil {
						t.Fatal(err)
					}
					if diagnostics := instance.setState(ctx, &state, settings, emptyAutosenseResourceModel()); diagnostics.HasError() {
						t.Fatal(diagnostics)
					}
				}
				request := resource.ModifyPlanRequest{
					Config: tfsdk.Config{Schema: resourceSchema, Raw: configured.Raw},
					Plan:   tfsdk.Plan{Schema: resourceSchema, Raw: configured.Raw},
					State:  state,
				}
				response := resource.ModifyPlanResponse{Plan: request.Plan}
				instance.ModifyPlan(ctx, request, &response)
				if test.wantError == "" {
					if response.Diagnostics.HasError() {
						t.Fatal(response.Diagnostics)
					}
				} else if !response.Diagnostics.HasError() || !strings.Contains(fmt.Sprint(response.Diagnostics), test.wantError) {
					t.Fatalf("expected %q, got %v", test.wantError, response.Diagnostics)
				}
				wantGets := 0
				if create {
					wantGets = 1
					if !response.Plan.Raw.Equal(request.Plan.Raw) {
						t.Fatal("device lookup must not populate the create plan")
					}
				}
				if gets != wantGets {
					t.Fatalf("GET count = %d, want %d", gets, wantGets)
				}
			})
		}
	}
}

func TestAutosenseResourceModifyPlanReadFailureAndDestroy(t *testing.T) {
	for _, destroy := range []bool{false, true} {
		t.Run(fmt.Sprintf("destroy=%t", destroy), func(t *testing.T) {
			gets := 0
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				gets++
				response.WriteHeader(http.StatusForbidden)
			}))
			defer server.Close()
			ctx := context.Background()
			resourceSchema := gen_rs_autosense.AutosenseResourceSchema(ctx)
			configured := tfsdk.State{Schema: resourceSchema}
			if diagnostics := configured.Set(ctx, emptyAutosenseResourceModel()); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			request := resource.ModifyPlanRequest{
				Config: tfsdk.Config{Schema: resourceSchema, Raw: configured.Raw},
				Plan:   tfsdk.Plan{Schema: resourceSchema, Raw: configured.Raw},
				State:  tfsdk.State{Schema: resourceSchema, Raw: tftypes.NewValue(configured.Raw.Type(), nil)},
			}
			if destroy {
				request.Plan.Raw = tftypes.NewValue(configured.Raw.Type(), nil)
			}
			response := resource.ModifyPlanResponse{Plan: request.Plan}
			(&autosenseResource{client: client.New(server.URL, "", "", false)}).ModifyPlan(ctx, request, &response)
			if destroy {
				if gets != 0 || response.Diagnostics.HasError() {
					t.Fatalf("destroy performed a lookup: GETs=%d, diagnostics=%v", gets, response.Diagnostics)
				}
			} else if gets != 1 || !response.Diagnostics.HasError() {
				t.Fatalf("lookup failure was not reported: GETs=%d, diagnostics=%v", gets, response.Diagnostics)
			}
		})
	}
}

func TestAutosenseResourceModifyPlanMatchingConfig(t *testing.T) {
	inner := tftypes.Object{AttributeTypes: map[string]tftypes.Type{"key": tftypes.String, "id": tftypes.Number}}
	outer := tftypes.Object{AttributeTypes: map[string]tftypes.Type{"metric": tftypes.Number, "auth": inner}}
	value := func(metric any, auth any) tftypes.Value {
		return tftypes.NewValue(outer, map[string]tftypes.Value{"metric": tftypes.NewValue(tftypes.Number, metric), "auth": tftypes.NewValue(inner, auth)})
	}
	stored := map[string]tftypes.Value{"key": tftypes.NewValue(tftypes.String, ""), "id": tftypes.NewValue(tftypes.Number, 0)}
	state := value(100, stored)
	for name, test := range map[string]struct {
		config, state tftypes.Value
		want          bool
	}{
		"same value, object left out":         {value(100, nil), state, true},
		"nothing configured":                  {tftypes.NewValue(outer, nil), state, true},
		"same object":                         {value(100, stored), state, true},
		"other value":                         {value(200, nil), state, false},
		"other object":                        {value(100, map[string]tftypes.Value{"key": tftypes.NewValue(tftypes.String, "x"), "id": tftypes.NewValue(tftypes.Number, 0)}), state, false},
		"unknown value":                       {value(tftypes.UnknownValue, nil), state, false},
		"object null in config and state":     {value(100, nil), value(100, nil), true},
		"object configured but null in state": {value(100, stored), value(100, nil), false},
	} {
		t.Run(name, func(t *testing.T) {
			request := resource.ModifyPlanRequest{
				Plan:   tfsdk.Plan{Raw: tftypes.NewValue(outer, tftypes.UnknownValue)},
				Config: tfsdk.Config{Raw: test.config},
				State:  tfsdk.State{Raw: test.state},
			}
			response := resource.ModifyPlanResponse{Plan: request.Plan}
			(&autosenseResource{}).ModifyPlan(context.Background(), request, &response)
			if response.Diagnostics.HasError() {
				t.Fatal(response.Diagnostics)
			}
			if got := response.Plan.Raw.Equal(test.state); got != test.want {
				t.Errorf("plan matches state = %v, want %v", got, test.want)
			}
		})
	}
}

func TestAutosenseResourceModifyPlan(t *testing.T) {
	isisType := tftypes.Object{AttributeTypes: map[string]tftypes.Type{"l1metric": tftypes.Number, "l1metric_auto_enabled": tftypes.Bool}}
	voiceType := tftypes.Object{AttributeTypes: map[string]tftypes.Type{"cvid": tftypes.Number}}
	rootType := tftypes.Object{AttributeTypes: map[string]tftypes.Type{"wait_interval": tftypes.Number, "isis": isisType, "voice": voiceType}}
	isis := func(metric, auto any) tftypes.Value {
		return tftypes.NewValue(isisType, map[string]tftypes.Value{
			"l1metric": tftypes.NewValue(tftypes.Number, metric), "l1metric_auto_enabled": tftypes.NewValue(tftypes.Bool, auto),
		})
	}
	voice := tftypes.NewValue(voiceType, map[string]tftypes.Value{"cvid": tftypes.NewValue(tftypes.Number, 7)})
	root := func(wait any, isis, voice tftypes.Value) tftypes.Value {
		return tftypes.NewValue(rootType, map[string]tftypes.Value{"wait_interval": tftypes.NewValue(tftypes.Number, wait), "isis": isis, "voice": voice})
	}
	unknownVoice := tftypes.NewValue(voiceType, tftypes.UnknownValue)
	nullVoice := tftypes.NewValue(voiceType, nil)
	state := root(35, isis(100, false), voice)
	for name, test := range map[string]struct {
		plan, config, want tftypes.Value
	}{
		"unconfigured settings take the state value": {
			plan:   root(40, tftypes.NewValue(isisType, tftypes.UnknownValue), unknownVoice),
			config: root(40, tftypes.NewValue(isisType, nil), nullVoice),
			want:   root(40, isis(100, false), voice),
		},
		"a configured value not yet known stays unknown": {
			plan:   root(tftypes.UnknownValue, isis(100, false), unknownVoice),
			config: root(tftypes.UnknownValue, isis(100, false), nullVoice),
			want:   root(tftypes.UnknownValue, isis(100, false), voice),
		},
		"the metric stays unknown while auto turns on": {
			plan:   root(tftypes.UnknownValue, isis(tftypes.UnknownValue, true), unknownVoice),
			config: root(nil, isis(nil, true), nullVoice),
			want:   root(35, isis(tftypes.UnknownValue, true), voice),
		},
		"the metric keeps its value when auto is configured unchanged": {
			plan:   root(40, isis(tftypes.UnknownValue, false), unknownVoice),
			config: root(40, isis(nil, false), nullVoice),
			want:   root(40, isis(100, false), voice),
		},
	} {
		t.Run(name, func(t *testing.T) {
			request := resource.ModifyPlanRequest{
				Plan:   tfsdk.Plan{Raw: test.plan},
				Config: tfsdk.Config{Raw: test.config},
				State:  tfsdk.State{Raw: state},
			}
			response := resource.ModifyPlanResponse{Plan: request.Plan}
			(&autosenseResource{}).ModifyPlan(context.Background(), request, &response)
			if response.Diagnostics.HasError() {
				t.Fatal(response.Diagnostics)
			}
			got := response.Plan.Raw
			if !got.Equal(test.want) {
				t.Errorf("plan = %v, want %v", got, test.want)
			}
		})
	}
}

// TestAutosenseResourceUpdateSendsOnlyConfigured checks that Update sends only
// configured settings: the plan also holds the state values of the others
// (ModifyPlan), and those must not overwrite the device.
func TestAutosenseResourceUpdateSendsOnlyConfigured(t *testing.T) {
	var patched map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Method == http.MethodPatch {
			if err := json.NewDecoder(request.Body).Decode(&patched); err != nil {
				t.Errorf("decode PATCH: %v", err)
			}
			response.WriteHeader(http.StatusNoContent)
			return
		}
		response.Header().Set("Content-Type", "application/json")
		_, _ = response.Write([]byte(`{"accessDiffservEnabled": false, "waitInterval": 50}`))
	}))
	defer server.Close()

	ctx := context.Background()
	resourceSchema := gen_rs_autosense.AutosenseResourceSchema(ctx)
	configured := nullAutosenseResourceModel()
	configured.AccessDiffservEnabled = types.BoolValue(true)
	planned := nullAutosenseResourceModel()
	planned.AccessDiffservEnabled = types.BoolValue(true)
	planned.WaitInterval = types.Int64Value(35) // from state; the device now has 50
	configPlan := tfsdk.Plan{Schema: resourceSchema}
	plan := tfsdk.Plan{Schema: resourceSchema}
	for target, model := range map[*tfsdk.Plan]*autosenseResourceModel{&configPlan: configured, &plan: planned} {
		if diagnostics := target.Set(ctx, model); diagnostics.HasError() {
			t.Fatalf("initialize: %v", diagnostics.Errors())
		}
	}
	config, state := tfsdk.Config(configPlan), tfsdk.State(plan)

	response := resource.UpdateResponse{State: tfsdk.State{Schema: resourceSchema}}
	(&autosenseResource{client: client.New(server.URL, "", "", false)}).Update(
		ctx, resource.UpdateRequest{Config: config, Plan: plan, State: state}, &response)
	if response.Diagnostics.HasError() {
		t.Fatalf("update failed: %v", response.Diagnostics.Errors())
	}
	if want := map[string]any{"accessDiffservEnabled": true}; !reflect.DeepEqual(patched, want) {
		t.Errorf("PATCH body = %v, want %v", patched, want)
	}
}

func TestAutosenseResourceUpdateFiltersNestedSettings(t *testing.T) {
	var patched map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Method == http.MethodPatch {
			if err := json.NewDecoder(request.Body).Decode(&patched); err != nil {
				t.Errorf("decode PATCH: %v", err)
			}
			response.WriteHeader(http.StatusNoContent)
			return
		}
		response.Header().Set("Content-Type", "application/json")
		_, _ = response.Write([]byte(`{"waitInterval":35,"isis":{"l1Metric":100,"l1MetricAutoEnabled":true}}`))
	}))
	defer server.Close()
	ctx := context.Background()
	resourceSchema := gen_rs_autosense.AutosenseResourceSchema(ctx)
	planned := nullAutosenseResourceModel()
	planned.WaitInterval = types.Int64Value(40)
	planned.OnboardingIsid = types.Int64Value(15999999)
	planned.Isis = gen_rs_autosense.NewIsisValueMust(gen_rs_autosense.IsisValue{}.AttributeTypes(ctx), map[string]attr.Value{
		"hello_auth": types.ObjectNull(gen_rs_autosense.HelloAuthValue{}.AttributeTypes(ctx)),
		"l1metric":   types.Int64Value(100), "l1metric_auto_enabled": types.BoolValue(false),
	})
	planned.Voice = gen_rs_autosense.NewVoiceValueMust(gen_rs_autosense.VoiceValue{}.AttributeTypes(ctx), map[string]attr.Value{
		"cvid": types.Int64Value(0), "isid": types.Int64Null(), "dot1x_lldp_auth_enabled": types.BoolNull(),
	})
	configured := nullAutosenseResourceModel()
	configured.WaitInterval = types.Int64Value(45)
	configured.DataIsid = types.Int64Value(5)
	configured.Isis = gen_rs_autosense.NewIsisValueMust(gen_rs_autosense.IsisValue{}.AttributeTypes(ctx), map[string]attr.Value{
		"hello_auth": types.ObjectNull(gen_rs_autosense.HelloAuthValue{}.AttributeTypes(ctx)),
		"l1metric":   types.Int64Null(), "l1metric_auto_enabled": types.BoolValue(false),
	})
	plan := tfsdk.Plan{Schema: resourceSchema}
	configPlan := tfsdk.Plan{Schema: resourceSchema}
	for target, model := range map[*tfsdk.Plan]*autosenseResourceModel{&plan: planned, &configPlan: configured} {
		if diagnostics := target.Set(ctx, model); diagnostics.HasError() {
			t.Fatal(diagnostics)
		}
	}
	response := resource.UpdateResponse{State: tfsdk.State{Schema: resourceSchema}}
	(&autosenseResource{client: client.New(server.URL, "", "", false)}).Update(ctx, resource.UpdateRequest{
		Plan: plan, Config: tfsdk.Config(configPlan), State: tfsdk.State(plan),
	}, &response)
	if response.Diagnostics.HasError() {
		t.Fatal(response.Diagnostics)
	}
	want := jsonRoundTrip(map[string]any{"waitInterval": 40, "isis": map[string]any{"l1MetricAutoEnabled": false}})
	if !reflect.DeepEqual(patched, want) {
		t.Errorf("PATCH body = %#v, want %#v", patched, want)
	}
}

func TestAutosenseKeyValues(t *testing.T) {
	body := map[string]any{
		"fabricAttach": map[string]any{"authKey": map[string]any{"isEncrypted": false, "value": "clear-1"}},
		"isis": map[string]any{
			"helloAuth": map[string]any{"key": map[string]any{"isEncrypted": false, "value": "clear-2"}, "keyId": 1},
		},
		"waitInterval": 35,
	}
	if got := autosenseKeyValues(body); !slices.Equal(got, []string{"clear-1", "clear-2"}) {
		t.Fatalf("autosenseKeyValues = %q", got)
	}
	for _, body := range []map[string]any{
		nil,
		{"waitInterval": 35},
		{"fabricAttach": "not an object"},
		{"fabricAttach": map[string]any{"authKey": map[string]any{"value": ""}}},
		{"isis": map[string]any{"helloAuth": map[string]any{"key": nil}}},
	} {
		if got := autosenseKeyValues(body); len(got) != 0 {
			t.Fatalf("autosenseKeyValues(%v) = %q, want none", body, got)
		}
	}
}

// TestAutosenseResourceRejectedKeyIsNotShown checks that a device answer
// echoing a rejected key does not reach the diagnostic: Sensitive hides the
// key in plan output, not in diagnostic text.
func TestAutosenseResourceRejectedKeyIsNotShown(t *testing.T) {
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		switch {
		case request.URL.Path == "/v0/state/openapi":
			fmt.Fprint(response, `{"application":"0.1.15.9"}`)
		case request.Method == http.MethodGet && request.URL.Path == autosenseBasePath:
			fmt.Fprint(response, `{"waitInterval": 35}`)
		case request.Method == http.MethodPatch && request.URL.Path == autosenseBasePath:
			response.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(response, `{"errorMessage":"invalid authKey value clear-1 (too long)"}`)
		default:
			http.Error(response, "unexpected request", http.StatusTeapot)
		}
	}))
	defer server.Close()
	instance := &autosenseResource{client: client.New(server.URL, "", "", false)}
	resourceSchema := gen_rs_autosense.AutosenseResourceSchema(ctx)

	state := tfsdk.State{Schema: resourceSchema}
	settings := map[string]any{
		"waitInterval": json.Number("40"),
		"fabricAttach": map[string]any{"authKey": map[string]any{"isEncrypted": false, "value": "clear-1"}},
	}
	if diagnostics := instance.setState(ctx, &state, settings, nullAutosenseResourceModel()); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	var model autosenseResourceModel
	if diagnostics := state.Get(ctx, &model); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	plan := tfsdk.Plan{Schema: resourceSchema}
	if diagnostics := plan.Set(ctx, model); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}

	response := resource.CreateResponse{State: tfsdk.State{Schema: resourceSchema}}
	instance.Create(ctx, resource.CreateRequest{Plan: plan}, &response)
	if !response.Diagnostics.HasError() {
		t.Fatal("expected the rejected PATCH to fail")
	}
	for _, diagnostic := range response.Diagnostics {
		if text := diagnostic.Summary() + " " + diagnostic.Detail(); strings.Contains(text, "clear-1") {
			t.Fatalf("diagnostic shows the key: %s", text)
		} else if !strings.Contains(text, "HTTP 400") {
			t.Fatalf("diagnostic lost the status: %s", text)
		}
	}
}
