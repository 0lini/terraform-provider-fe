// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package spbm

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	datasourceschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"terraform-provider-fe/internal/provider/client"
	gen "terraform-provider-fe/internal/provider/spbm/generated/resource_isis_port"
)

func TestIsisPortResourceSchema(t *testing.T) {
	ctx := context.Background()
	var response resource.SchemaResponse
	NewIsisPortResource().Schema(ctx, resource.SchemaRequest{}, &response)
	if diagnostics := response.Schema.ValidateImplementation(ctx); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	var check func(parent string, attributes map[string]resourceschema.Attribute)
	check = func(parent string, attributes map[string]resourceschema.Attribute) {
		for name, attribute := range attributes {
			if attribute.GetMarkdownDescription() == "" {
				t.Errorf("%s%s has no description", parent, name)
			}
			if nested, ok := attribute.(resourceschema.SingleNestedAttribute); ok {
				check(name+".", nested.Attributes)
			}
		}
	}
	check("", response.Schema.Attributes)
	for _, name := range []string{"port", "enabled", "spbm"} {
		if !response.Schema.Attributes[name].IsRequired() {
			t.Errorf("%s must be required", name)
		}
	}
	key, ok := response.Schema.Attributes["auth_key"].(resourceschema.SingleNestedAttribute)
	if !ok || key.Computed || !key.Attributes["value"].IsSensitive() {
		t.Error("auth_key must not be computed, and its value must be sensitive")
	}
	spbm, ok := response.Schema.Attributes["spbm"].(resourceschema.SingleNestedAttribute)
	if !ok {
		t.Fatal("spbm must be a single nested attribute")
	}
	if id, ok := spbm.Attributes["id"].(resourceschema.Int64Attribute); !ok || len(id.PlanModifiers) != 1 {
		t.Error("spbm.id must force a replacement")
	}
}

// TestIsisPortDataSourceSchemas finds attributes without a description or an
// API name.
func TestIsisPortDataSourceSchemas(t *testing.T) {
	ctx := context.Background()
	for _, factory := range []func() datasource.DataSource{NewIsisPortDataSource, NewIsisPortsDataSource, NewIsisPortsStateDataSource} {
		var metadata datasource.MetadataResponse
		factory().Metadata(ctx, datasource.MetadataRequest{}, &metadata)
		var response datasource.SchemaResponse
		factory().Schema(ctx, datasource.SchemaRequest{}, &response)
		list, ok := response.Schema.Attributes[metadata.TypeName[1:]].(datasourceschema.SetNestedAttribute)
		if !ok {
			t.Fatalf("%s has no list of the same name", metadata.TypeName)
		}
		var check func(attributes map[string]datasourceschema.Attribute)
		check = func(attributes map[string]datasourceschema.Attribute) {
			for name, attribute := range attributes {
				if attribute.GetMarkdownDescription() == "" || isisPortNames[name] == "" {
					t.Errorf("%s: %s has no description or API name", metadata.TypeName, name)
				}
				if nested, ok := attribute.(datasourceschema.SingleNestedAttribute); ok {
					check(nested.Attributes)
				}
			}
		}
		check(list.NestedObject.Attributes)
	}
}

func TestIsisPortImportID(t *testing.T) {
	ctx := context.Background()
	var schema resource.SchemaResponse
	NewIsisPortResource().Schema(ctx, resource.SchemaRequest{}, &schema)
	for id, valid := range map[string]bool{"1:5": true, "1:5:2": true, "": false, "1/5": false, "mgmt": false, "1:5\n": false, "1:5/areas/HOME": false} {
		response := resource.ImportStateResponse{State: tfsdk.State{Schema: schema.Schema, Raw: tftypes.NewValue(schema.Schema.Type().TerraformType(ctx), nil)}}
		(&isisPortResource{}).ImportState(ctx, resource.ImportStateRequest{ID: id}, &response)
		if response.Diagnostics.HasError() == valid {
			t.Errorf("import ID %q: valid = %t, want %t", id, !valid, valid)
		}
	}
}

// TestIsisPortKeyRefused covers a new key the switch refuses after the old one
// had to be removed: the state must show that there is no authentication.
func TestIsisPortKeyRefused(t *testing.T) {
	ctx := context.Background()
	authType := "HMAC_MD5"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasPrefix(request.URL.Path, "/v0/state/"): // version and model, read once by the client
			fmt.Fprint(w, `{"application":"0.1.13.12","sysName":"5520-24T-FabricEngine"}`)
		case request.Method == http.MethodGet:
			fmt.Fprintf(w, `[{"areaType":"HOME","enabled":true,"authKeyType":%q,"authKeyId":0,"spbm":{"id":1,"l1Metric":10,"l1MetricAuto":false}}]`, authType)
		case request.Method == http.MethodPatch:
			if body, _ := io.ReadAll(request.Body); string(body) != `{"authKeyType":"NONE"}` {
				w.WriteHeader(http.StatusUnprocessableEntity)
				fmt.Fprint(w, `{"errorCode":422,"errorMessage":"refused by the switch"}`)
				return
			}
			authType = "NONE"
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer server.Close()
	r := &isisPortResource{client: client.NewWithConfig(client.Config{Host: server.URL, Token: "token", Timeout: 5 * time.Second, MaxConcurrentRequests: 1})}
	var schema resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schema)
	model := func(key string) gen.IsisPortModel {
		id, enabled, metric, auto := int64(1), true, int64(10), false
		authID := int64(0)
		return isisPortModel(ctx, types.StringValue("1:5"), &isisPortSettings{
			Enabled: &enabled, AuthKeyType: &[]string{"HMAC_MD5"}[0], AuthKeyID: &authID,
			Spbm: &isisPortSpbmData{ID: &id, L1Metric: &metric, L1MetricAuto: &auto},
		}, gen.NewAuthKeyValueMust(gen.AuthKeyValue{}.AttributeTypes(ctx), map[string]attr.Value{"value": types.StringValue(key)}))
	}
	state := tfsdk.State{Schema: schema.Schema, Raw: tftypes.NewValue(schema.Schema.Type().TerraformType(ctx), nil)}
	plan := tfsdk.Plan(state)
	if diagnostics := state.Set(ctx, model("old")); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	if diagnostics := plan.Set(ctx, model("new")); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	response := resource.UpdateResponse{State: state}
	r.Update(ctx, resource.UpdateRequest{Plan: plan, State: state}, &response)
	errors := response.Diagnostics.Errors()
	if len(errors) != 1 || !strings.Contains(errors[0].Detail(), "refused by the switch") || !strings.Contains(errors[0].Detail(), "runs without authentication") {
		t.Fatalf("unexpected errors: %v", errors)
	}
	var result gen.IsisPortModel
	if diagnostics := response.State.Get(ctx, &result); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	if result.AuthKeyType.ValueString() != "NONE" || !result.AuthKey.IsNull() {
		t.Fatalf("state has type %s and key null = %t, want NONE without a key", result.AuthKeyType, result.AuthKey.IsNull())
	}
}
